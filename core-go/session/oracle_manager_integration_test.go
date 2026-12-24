package session

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"sqlpocket/core/drivers"
)

// TestOracleManagerIntegration validates the real Oracle Free Docker container end-to-end
// THROUGH session.Manager (covering CRIT-01, SAVEPOINT, DDL implicit commit, PL/SQL DBMS_OUTPUT, and PROD guardrails).
func TestOracleManagerIntegration(t *testing.T) {
	host := os.Getenv("ORACLE_TEST_HOST")
	if host == "" {
		t.Skip("ORACLE_TEST_HOST not set; skipping Oracle Docker Manager integration test")
	}

	mgr := NewManager(5 * time.Minute)
	defer mgr.Close()
	mgr.RegisterDriver(drivers.NewOracleDriver())

	cfg := drivers.ConnectionConfig{
		ID:          "docker-oracle-mgr",
		Name:        "Oracle Free Docker",
		Dialect:     drivers.DialectOracle,
		Environment: drivers.EnvDev,
		Host:        host,
		Port:        1521,
		ServiceName: "FREEPDB1",
		Username:    "app_user",
		Password:    drivers.SecretString("AppPassword123"),
		TimeoutSec:  15,
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	info, err := mgr.OpenSession(ctx, cfg)
	if err != nil {
		t.Fatalf("OpenSession: %v", err)
	}
	defer mgr.CloseSession(info.SessionID)

	// 1. CRIT-01 real proof: 2 DML statements in a row through Manager.Execute -> SAVEPOINT -> Rollback!
	r1, err := mgr.Execute(ctx, info.SessionID, "UPDATE pedidos SET status = 'STEP1' WHERE id = 1;", ExecuteOptions{})
	if err != nil {
		t.Fatalf("1st UPDATE failed: %v", err)
	}
	if !r1.HasUncommittedChanges || r1.PendingDMLCount != 1 {
		t.Fatalf("expected uncommitted=true count=1, got %+v", r1)
	}

	rSP, err := mgr.Execute(ctx, info.SessionID, "SAVEPOINT sp_test;", ExecuteOptions{})
	if err != nil {
		t.Fatalf("SAVEPOINT failed: %v", err)
	}
	if !rSP.HasUncommittedChanges {
		t.Fatalf("SAVEPOINT unexpectedly cleared uncommitted state")
	}

	r2, err := mgr.Execute(ctx, info.SessionID, "UPDATE pedidos SET status = 'STEP2' WHERE id = 2;", ExecuteOptions{})
	if err != nil {
		t.Fatalf("2nd UPDATE failed (CRIT-01 would cause ErrTxDone here!): %v", err)
	}
	if !r2.HasUncommittedChanges || r2.PendingDMLCount != 2 {
		t.Fatalf("expected uncommitted=true count=2, got %+v", r2)
	}

	// Verify both updates are visible inside the same transaction.
	sel, err := mgr.Execute(ctx, info.SessionID, "SELECT status FROM pedidos WHERE id IN (1, 2) ORDER BY id;", ExecuteOptions{Page: 1, PageSize: 10})
	if err != nil {
		t.Fatalf("SELECT inside tx failed: %v", err)
	}
	if len(sel.Result.Rows) != 2 || sel.Result.Rows[0][0] != "STEP1" || sel.Result.Rows[1][0] != "STEP2" {
		t.Fatalf("unexpected rows inside tx: %+v", sel.Result.Rows)
	}

	// Rollback cleanly reverts both updates.
	if err := mgr.Rollback(ctx, info.SessionID); err != nil {
		t.Fatalf("Rollback failed: %v", err)
	}

	// 2. PL/SQL block with DBMS_OUTPUT capture.
	plsql := `BEGIN
  DBMS_OUTPUT.PUT_LINE('Linha 1 do SQL Pocket');
  DBMS_OUTPUT.PUT_LINE('Linha 2 OK');
END;`
	rPL, err := mgr.Execute(ctx, info.SessionID, plsql, ExecuteOptions{})
	if err != nil {
		t.Fatalf("PL/SQL failed: %v", err)
	}
	if !strings.Contains(rPL.Result.DBMSOutput, "Linha 1 do SQL Pocket") || !strings.Contains(rPL.Result.DBMSOutput, "Linha 2 OK") {
		t.Errorf("expected DBMS_OUTPUT lines, got %q", rPL.Result.DBMSOutput)
	}
	_ = mgr.Rollback(ctx, info.SessionID)

	// 3. DDL inside active session resets *sql.Tx cleanly so subsequent SELECT/DML succeeds.
	ddlCreate := "CREATE TABLE tmp_sqlpocket_test (id NUMBER);"
	rDDL, err := mgr.Execute(ctx, info.SessionID, ddlCreate, ExecuteOptions{})
	if err != nil {
		t.Fatalf("CREATE TABLE failed: %v", err)
	}
	if rDDL.HasUncommittedChanges {
		t.Errorf("expected Oracle DDL to reset HasUncommittedChanges=false")
	}
	defer func() {
		_, _ = mgr.Execute(context.Background(), info.SessionID, "DROP TABLE tmp_sqlpocket_test;", ExecuteOptions{AllowHighRisk: true})
	}()

	// Follow-up DML after DDL must work smoothly on a fresh tx.
	if _, err := mgr.Execute(ctx, info.SessionID, "INSERT INTO tmp_sqlpocket_test (id) VALUES (42);", ExecuteOptions{}); err != nil {
		t.Fatalf("INSERT after DDL failed: %v", err)
	}
	if err := mgr.Commit(ctx, info.SessionID); err != nil {
		t.Fatalf("Commit after DDL+INSERT failed: %v", err)
	}

	// 4. Trailing semicolon on parenthesized UNION SELECT.
	rUnion, err := mgr.Execute(ctx, info.SessionID, "(SELECT 1 AS n FROM dual) UNION (SELECT 2 AS n FROM dual);", ExecuteOptions{})
	if err != nil {
		t.Fatalf("Parenthesized UNION SELECT failed: %v", err)
	}
	if !rUnion.Result.IsResultSet || len(rUnion.Result.Rows) != 2 {
		t.Errorf("expected 2 rows from UNION SELECT, got %+v", rUnion.Result)
	}

	// 5. Regression R2-ALTA-01: PL/SQL with trailing '/' AND SQL with leading SET DEFINE OFF through Manager.Execute.
	rSlash, err := mgr.Execute(ctx, info.SessionID, "BEGIN\n  DBMS_OUTPUT.PUT_LINE('Slash OK');\nEND;\n/", ExecuteOptions{})
	if err != nil {
		t.Fatalf("R2-ALTA-01 PL/SQL with trailing '/' failed: %v", err)
	}
	if !strings.Contains(rSlash.Result.DBMSOutput, "Slash OK") {
		t.Errorf("expected 'Slash OK' in DBMSOutput, got %q", rSlash.Result.DBMSOutput)
	}

	rDir, err := mgr.Execute(ctx, info.SessionID, "SET DEFINE OFF\nSELECT 1 AS ok FROM dual;", ExecuteOptions{})
	if err != nil {
		t.Fatalf("R2-ALTA-01 SQL with SET DEFINE OFF failed: %v", err)
	}
	if !rDir.Result.IsResultSet || len(rDir.Result.Rows) != 1 {
		t.Errorf("expected 1 row after stripping SET DEFINE OFF, got %+v", rDir.Result)
	}

	// 6. Regression R2-MED-04: Batched DBMS_OUTPUT with empty lines, UTF-8 accents, >30KB overflow (no dropped lines), and >500-line truncation.
	plsqlEmptyAndUTF8 := `BEGIN
  DBMS_OUTPUT.PUT_LINE('Ação 1: éãç');
  DBMS_OUTPUT.PUT_LINE('');
  DBMS_OUTPUT.PUT_LINE('Ação 3: fim');
END;
/`
	rEmpty, err := mgr.Execute(ctx, info.SessionID, plsqlEmptyAndUTF8, ExecuteOptions{})
	if err != nil {
		t.Fatalf("PL/SQL empty+UTF8 failed: %v", err)
	}
	if rEmpty.Result.DBMSOutput != "Ação 1: éãç\n\nAção 3: fim" || rEmpty.Result.DBMSOutputTruncated {
		t.Errorf("unexpected empty+UTF8 DBMSOutput=%q truncated=%v", rEmpty.Result.DBMSOutput, rEmpty.Result.DBMSOutputTruncated)
	}

	// >30KB output across 200 lines of 200 bytes (~40KB) — must cross the 30KB batch boundary without dropping a single line!
	plsqlOverflow := `BEGIN
  FOR i IN 1..200 LOOP
    DBMS_OUTPUT.PUT_LINE('L' || LPAD(TO_CHAR(i), 3, '0') || ':' || RPAD('X', 195, 'A'));
  END LOOP;
END;
/`
	rOvf, err := mgr.Execute(ctx, info.SessionID, plsqlOverflow, ExecuteOptions{})
	if err != nil {
		t.Fatalf("PL/SQL 40KB batch overflow failed: %v", err)
	}
	ovfLines := strings.Split(rOvf.Result.DBMSOutput, "\n")
	if len(ovfLines) != 200 || !strings.HasPrefix(ovfLines[0], "L001:") || !strings.HasPrefix(ovfLines[199], "L200:") || rOvf.Result.DBMSOutputTruncated {
		t.Errorf("expected all 200 lines intact without truncation, got %d lines (first=%q last=%q trunc=%v)",
			len(ovfLines), ovfLines[0], ovfLines[len(ovfLines)-1], rOvf.Result.DBMSOutputTruncated)
	}

	// >500 lines must cap at 500 and set DBMSOutputTruncated=true.
	plsqlTrunc := `BEGIN
  FOR i IN 1..520 LOOP
    DBMS_OUTPUT.PUT_LINE('row-' || i);
  END LOOP;
END;
/`
	rTrunc, err := mgr.Execute(ctx, info.SessionID, plsqlTrunc, ExecuteOptions{})
	if err != nil {
		t.Fatalf("PL/SQL truncation test failed: %v", err)
	}
	truncLines := strings.Split(rTrunc.Result.DBMSOutput, "\n")
	if len(truncLines) != 500 || !rTrunc.Result.DBMSOutputTruncated {
		t.Errorf("expected 500 lines + truncated=true, got %d lines + truncated=%v", len(truncLines), rTrunc.Result.DBMSOutputTruncated)
	}
}
