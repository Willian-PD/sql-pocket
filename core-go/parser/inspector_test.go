package parser

import (
	"encoding/binary"
	"runtime"
	"strings"
	"testing"
	"time"

	"golang.org/x/text/encoding/charmap"
)

func TestInspectFile_TxtContainingValidOracleSQL(t *testing.T) {
	script := `
SET DEFINE OFF
PROMPT Atualizando pedidos pendentes
-- Comentário com ponto e vírgula; não deve quebrar
UPDATE pedidos
   SET status = 'APROVADO;OK'
 WHERE id = 1;

BEGIN
  UPDATE pedidos SET valor = valor + 10 WHERE id = 2;
  INSERT INTO pedidos (cliente, status, valor) VALUES ('Cliente PL/SQL', 'NOVO', 99.90);
END;
/

SELECT id, cliente, status FROM pedidos ORDER BY id;
`
	report := InspectFile([]byte(script), "correcao_madrugada.txt")

	if !report.IsSQL {
		t.Fatalf("expected IsSQL=true for .txt with SQL, got false (reason: %s)", report.Reason)
	}
	if len(report.SkippedDirectives) != 2 {
		t.Fatalf("expected 2 skipped SQL*Plus directives, got %d: %v", len(report.SkippedDirectives), report.SkippedDirectives)
	}
	if len(report.Statements) != 3 {
		t.Fatalf("expected 3 statements (UPDATE, PL/SQL block, SELECT), got %d", len(report.Statements))
	}
	if report.Statements[0].Kind != KindDML || report.Statements[0].Risk != RiskMedium {
		t.Errorf("stmt 0: expected DML/MEDIUM, got %s/%s", report.Statements[0].Kind, report.Statements[0].Risk)
	}
	if !report.Statements[1].IsPLSQL || report.Statements[1].Kind != KindPLSQL {
		t.Errorf("stmt 1: expected PL/SQL block, got isPlsql=%v kind=%s", report.Statements[1].IsPLSQL, report.Statements[1].Kind)
	}
	if report.Statements[2].Kind != KindRead || report.Statements[2].Risk != RiskLow {
		t.Errorf("stmt 2: expected READ/LOW, got %s/%s", report.Statements[2].Kind, report.Statements[2].Risk)
	}
}

func TestInspectFile_Windows1252Encoding(t *testing.T) {
	utf8SQL := "SELECT 'Ação concluída com êxito' AS msg FROM dual;"
	win1252Bytes, err := charmap.Windows1252.NewEncoder().Bytes([]byte(utf8SQL))
	if err != nil {
		t.Fatalf("encode windows-1252: %v", err)
	}

	report := InspectFile(win1252Bytes, "relatorio.txt")
	if !report.IsSQL {
		t.Fatalf("expected IsSQL=true, got false")
	}
	if report.Encoding != "windows-1252" {
		t.Errorf("expected encoding windows-1252, got %s", report.Encoding)
	}
	if len(report.Statements) != 1 || report.Statements[0].SQL != "SELECT 'Ação concluída com êxito' AS msg FROM dual" {
		t.Errorf("unexpected decoded SQL: %+v", report.Statements)
	}
}

func TestInspectFile_RejectsPlainTextAndBinary(t *testing.T) {
	plain := "Oi pessoal, segue o resumo da reunião de hoje.\nPrecisamos revisar o deploy amanhã cedo."
	r1 := InspectFile([]byte(plain), "notas.txt")
	if r1.IsSQL {
		t.Errorf("expected plain text .txt to be rejected as non-SQL")
	}

	bin := []byte{0x89, 0x50, 0x4E, 0x47, 0x00, 0x01, 0x02}
	r2 := InspectFile(bin, "imagem.txt")
	if !r2.IsBinary || r2.IsSQL {
		t.Errorf("expected binary file to be flagged as binary and not SQL")
	}
}

// Regression ALTA-04: plain English prose starting with SQL keywords must NOT be flagged as SQL.
func TestInspectFile_RejectsEnglishProseFalsePositives(t *testing.T) {
	cases := []string{
		"Select a good restaurant for tonight.",
		"Update: daily standup moved to 10am.",
		"Begin by checking the Grafana dashboards.",
		"Create a new Jira ticket for the QA team.",
		"Drop me an email when you finish.",
		"Delete this file right now.",
		"Commit to the new release schedule.",
	}
	for _, prose := range cases {
		r := InspectFile([]byte(prose), "notes.txt")
		if r.IsSQL {
			t.Errorf("prose %q falsely accepted as SQL (stmts=%+v)", prose, r.Statements)
		}
	}
}

// Regression ALTA-04: valid SELECT forms including parenthesized UNION must remain accepted.
func TestInspectFile_ValidSelectFormsAccepted(t *testing.T) {
	cases := []string{
		"SELECT 1 FROM dual;",
		"SELECT sysdate FROM dual;",
		"(SELECT 1 FROM dual) UNION (SELECT 2 FROM dual);",
		"SELECT 1;",
		"SELECT * FROM pedidos FOR UPDATE;",
	}
	for _, sqlText := range cases {
		r := InspectFile([]byte(sqlText), "q.sql")
		if !r.IsSQL || len(r.Statements) != 1 || r.Statements[0].Kind != KindRead {
			t.Errorf("expected valid READ for %q, got isSQL=%v stmts=%+v", sqlText, r.IsSQL, r.Statements)
		}
	}
	rForUpd := InspectFile([]byte("SELECT * FROM pedidos FOR UPDATE;"), "lock.sql")
	if !rForUpd.Statements[0].HasForUpdate || rForUpd.Statements[0].Risk != RiskMedium {
		t.Errorf("expected HasForUpdate=true and MEDIUM risk, got %+v", rForUpd.Statements[0])
	}
}

// Regression CRIT-03: block comments between keywords must NOT bypass risk guardrails.
func TestInspectFile_BlockCommentGuardrailBypass(t *testing.T) {
	cases := []struct {
		name string
		sql  string
		kind StatementKind
	}{
		{"DROP with inline comment", "SELECT 1 FROM dual; DROP/**/TABLE pedidos;", KindDDL},
		{"TRUNCATE with inline comment", "SELECT 1 FROM dual; TRUNCATE/**/TABLE pedidos;", KindDDL},
		{"DELETE without WHERE + comment", "SELECT 1 FROM dual; DELETE/**/FROM pedidos;", KindDML},
		{"UPDATE without WHERE + comment", "SELECT 1 FROM dual; UPDATE/**/pedidos SET status='X';", KindDML},
	}
	for _, tc := range cases {
		r := InspectFile([]byte(tc.sql), "test.sql")
		if !r.IsSQL || len(r.Statements) != 2 {
			t.Fatalf("[%s] expected 2 statements, got isSQL=%v len=%d", tc.name, r.IsSQL, len(r.Statements))
		}
		st := r.Statements[1]
		if st.Kind != tc.kind || st.Risk != RiskHigh || r.HighestRisk != RiskHigh {
			t.Errorf("[%s] expected %s/HIGH, got %s/%s (highest=%s)", tc.name, tc.kind, st.Kind, st.Risk, r.HighestRisk)
		}
	}

	// PL/SQL EXECUTE IMMEDIATE across newlines and block comments
	plsqlCases := []string{
		"BEGIN\n  EXECUTE\n  IMMEDIATE 'DROP TABLE x';\nEND;\n/",
		"BEGIN\n  EXECUTE/**/IMMEDIATE 'DROP TABLE x';\nEND;\n/",
	}
	for _, p := range plsqlCases {
		r := InspectFile([]byte(p), "dyn.sql")
		if !r.IsSQL || len(r.Statements) != 1 || r.Statements[0].Risk != RiskHigh {
			t.Errorf("expected HIGH risk for dynamic SQL %q, got %+v", p, r)
		}
	}
}

// Regression CRIT-04: WHERE inside string, identifier, subquery, PL/SQL body, ALTER DROP, DELETE without FROM.
func TestInspectFile_UpdateDeleteWhereAndPLSQLGuardrails(t *testing.T) {
	highRiskCases := []struct {
		name string
		sql  string
	}{
		{"WHERE in string literal", "UPDATE pedidos SET obs = 'Where is my order?';"},
		{"WHERE in subquery", "UPDATE pedidos SET valor = (SELECT max(valor) FROM pedidos WHERE id = 1);"},
		{"WHERE in double-quoted table", `UPDATE "WHERE" SET status = 'X';`},
		{"Oracle DELETE without FROM and without WHERE", "DELETE pedidos;"},
		{"DELETE without WHERE inside PL/SQL + COMMIT", "BEGIN\n  DELETE FROM pedidos;\n  COMMIT;\nEND;\n/"},
		{"ALTER TABLE DROP COLUMN", "ALTER TABLE pedidos DROP COLUMN obs;"},
		{"PURGE RECYCLEBIN", "PURGE RECYCLEBIN;"},
	}
	for _, tc := range highRiskCases {
		r := InspectFile([]byte(tc.sql), "risk.sql")
		if !r.IsSQL || len(r.Statements) != 1 {
			t.Fatalf("[%s] expected 1 valid SQL statement, got isSQL=%v len=%d (%s)", tc.name, r.IsSQL, len(r.Statements), r.Reason)
		}
		if r.Statements[0].Risk != RiskHigh || len(r.Statements[0].Warnings) == 0 {
			t.Errorf("[%s] expected HIGH risk with warnings, got risk=%s warnings=%v", tc.name, r.Statements[0].Risk, r.Statements[0].Warnings)
		}
	}

	// Valid WHERE CURRENT OF inside PL/SQL must NOT trigger "DELETE/UPDATE sem WHERE".
	curSQL := `BEGIN
  FOR r IN c LOOP
    UPDATE pedidos SET status = 'OK' WHERE CURRENT OF c;
  END LOOP;
END;
/`
	rCur := InspectFile([]byte(curSQL), "cur.sql")
	if !rCur.IsSQL || len(rCur.Statements) != 1 || rCur.Statements[0].Risk != RiskMedium {
		t.Errorf("expected MEDIUM risk for safe WHERE CURRENT OF PL/SQL, got %+v", rCur)
	}
}

// Regression CRIT-05: SplitStatements must run in linear O(N) time (< 20ms, < 5MB for 100KB).
func TestSplitStatements_LinearPerformance100KB(t *testing.T) {
	var sb strings.Builder
	sb.WriteString("SELECT * FROM pedidos WHERE id IN (")
	for i := 0; i < 16000; i++ {
		if i > 0 {
			sb.WriteByte(',')
		}
		sb.WriteString("12345")
	}
	sb.WriteString(");")
	script := sb.String()
	if len(script) < 95000 {
		t.Fatalf("expected ~100KB script, got %d bytes", len(script))
	}

	var mBefore, mAfter runtime.MemStats
	runtime.ReadMemStats(&mBefore)
	start := time.Now()
	res := SplitStatements(script)
	elapsed := time.Since(start)
	runtime.ReadMemStats(&mAfter)

	allocBytes := mAfter.TotalAlloc - mBefore.TotalAlloc
	if len(res.Statements) != 1 {
		t.Fatalf("expected 1 statement, got %d", len(res.Statements))
	}
	if elapsed > 20*time.Millisecond {
		t.Errorf("SplitStatements too slow for 100KB: %s (expected < 20ms)", elapsed)
	}
	if allocBytes > 5*1024*1024 {
		t.Errorf("SplitStatements allocated too much memory for 100KB: %d bytes (expected < 5MB)", allocBytes)
	}
	t.Logf("100KB SplitStatements: elapsed=%s alloc=%d KB", elapsed, allocBytes/1024)
}

// Regression CRIT-06: leading comment before SQL*Plus directives must not corrupt script.
func TestSplitStatements_LeadingCommentBeforeDirectives(t *testing.T) {
	script := `-- Script de correcao ticket #1234
/* Bloco de cabeçalho */
SET DEFINE OFF
PROMPT Atualizando tabela
UPDATE pedidos SET status = 'OK' WHERE id = 1;
`
	r := InspectFile([]byte(script), "ticket.sql")
	if !r.IsSQL {
		t.Fatalf("expected IsSQL=true, got false (reason=%s)", r.Reason)
	}
	if len(r.SkippedDirectives) != 2 {
		t.Fatalf("expected 2 skipped directives, got %v", r.SkippedDirectives)
	}
	if len(r.Statements) != 1 || r.Statements[0].Kind != KindDML {
		t.Fatalf("expected 1 DML statement, got %+v", r.Statements)
	}
}

// Regression CRIT-07: Oracle alternative quoting q'[...]' (including multiline with '/' and boundary check).
func TestSplitStatements_OracleQQuotes(t *testing.T) {
	script := "SELECT q'[It's a test; with a semicolon\n/\nand slash]' FROM dual;\n" +
		"UPDATE pedidos SET cliente = q'{O'Brien; DROP TABLE pedidos}' WHERE id = 1;\n" +
		"SELECT seq'abc' FROM dual;\n"

	res := SplitStatements(script)
	if len(res.Statements) != 3 {
		t.Fatalf("expected 3 statements, got %d: %+v", len(res.Statements), res.Statements)
	}
	if !strings.Contains(res.Statements[0].SQL, "and slash]'") {
		t.Errorf("stmt 0 cut prematurely: %q", res.Statements[0].SQL)
	}
	if !strings.Contains(res.Statements[1].SQL, "WHERE id = 1") {
		t.Errorf("stmt 1 cut prematurely: %q", res.Statements[1].SQL)
	}
	// Unclosed q-quote at EOF must not infinite loop.
	resEOF := SplitStatements("SELECT q'[unclosed literal")
	if len(resEOF.Statements) != 1 {
		t.Fatalf("expected 1 statement for unclosed q-quote at EOF, got %d", len(resEOF.Statements))
	}
}

// Regression ALTA-05: WITH FUNCTION (Oracle 12c+), CREATE TYPE AS TABLE OF, and EXEC handling.
func TestSplitStatements_WithFunctionCreateTypeAndExec(t *testing.T) {
	withFn := `WITH
  FUNCTION f(x NUMBER) RETURN NUMBER IS
  BEGIN
    IF x > 0 THEN
      RETURN CASE WHEN x = 1 THEN 10 ELSE x + 1 END;
    END IF;
    RETURN 0;
  END f;
SELECT f(1) FROM dual;
SELECT 2 FROM dual;`

	res := SplitStatements(withFn)
	if len(res.Statements) != 2 {
		t.Fatalf("expected 2 statements for WITH FUNCTION + SELECT, got %d: %+v", len(res.Statements), res.Statements)
	}

	createType := `CREATE TYPE t_num_list AS TABLE OF NUMBER;
SELECT 1 FROM dual;
UPDATE pedidos SET status = 'OK' WHERE id = 1;`
	resType := SplitStatements(createType)
	if len(resType.Statements) != 3 {
		t.Fatalf("expected 3 statements for CREATE TYPE + SELECT + UPDATE, got %d: %+v", len(resType.Statements), resType.Statements)
	}
	if resType.Statements[0].IsPLSQL {
		t.Errorf("CREATE TYPE AS TABLE OF should not be marked IsPLSQL")
	}

	// EXEC must NOT be skipped and must be marked Executable=false with explicit guidance.
	rExec := InspectFile([]byte("EXEC sp_atualiza(1);"), "run.sql")
	if len(rExec.SkippedDirectives) != 0 {
		t.Errorf("EXEC should not be placed in SkippedDirectives, got %v", rExec.SkippedDirectives)
	}
	if len(rExec.Statements) != 1 || rExec.Statements[0].Kind != KindSQLPlusExec || rExec.Statements[0].Executable {
		t.Errorf("expected KindSQLPlusExec with Executable=false, got %+v", rExec.Statements)
	}
}

// Regression MED-01: UTF-32 BOM, binary without NUL, and MaxInspectBytes before DecodeText.
func TestDecodeText_UTF32BinaryAndSizeLimit(t *testing.T) {
	// UTF-32 LE BOM + "SELECT 1 FROM dual"
	src := "SELECT 1 FROM dual"
	utf32le := make([]byte, 4+len(src)*4)
	utf32le[0], utf32le[1], utf32le[2], utf32le[3] = 0xFF, 0xFE, 0x00, 0x00
	for i, r := range src {
		binary.LittleEndian.PutUint32(utf32le[4+i*4:], uint32(r))
	}
	text, enc, isBin := DecodeText(utf32le)
	if isBin || enc != "utf-32le" || text != src || strings.ContainsRune(text, 0) {
		t.Fatalf("UTF-32 LE decode failed: enc=%s isBin=%v text=%q", enc, isBin, text)
	}

	// UTF-32 BE BOM
	utf32be := make([]byte, 4+len(src)*4)
	utf32be[0], utf32be[1], utf32be[2], utf32be[3] = 0x00, 0x00, 0xFE, 0xFF
	for i, r := range src {
		binary.BigEndian.PutUint32(utf32be[4+i*4:], uint32(r))
	}
	textBE, encBE, isBinBE := DecodeText(utf32be)
	if isBinBE || encBE != "utf-32be" || textBE != src {
		t.Fatalf("UTF-32 BE decode failed: enc=%s isBin=%v text=%q", encBE, isBinBE, textBE)
	}

	// Binary payload without NUL bytes (contains undefined CP1252 bytes & control chars).
	binNoNul := []byte{0x81, 0x8D, 0x02, 0x03, 0x04, 0x05, 0x06, 0x07, 0x1F, 0x7F, 0x90, 0x9D}
	_, _, isBin2 := DecodeText(binNoNul)
	if !isBin2 {
		t.Errorf("expected binary without NUL to be rejected as binary")
	}

	// Size limit enforced before DecodeText.
	rLimit := InspectFileWithLimit([]byte("SELECT 1 FROM dual;"), "big.sql", 5)
	if rLimit.IsSQL || rLimit.Encoding != "" {
		t.Errorf("expected rejection before DecodeText when exceeding maxBytes, got %+v", rLimit)
	}
}

// Regression MED-02: escaped double-quotes "" and accurate StartLine / EndLine (including leading /).
func TestSplitStatements_DoubleQuotesAndLineNumbers(t *testing.T) {
	script := `/
SELECT "col""name" FROM pedidos; -- inline comment
SELECT 2 FROM dual;`
	res := SplitStatements(script)
	if len(res.Statements) != 2 {
		t.Fatalf("expected 2 statements, got %d: %+v", len(res.Statements), res.Statements)
	}
	if res.Statements[0].StartLine != 2 || res.Statements[0].EndLine != 2 {
		t.Errorf("stmt 0 line range expected 2..2, got %d..%d", res.Statements[0].StartLine, res.Statements[0].EndLine)
	}
	if res.Statements[1].StartLine != 3 || res.Statements[1].EndLine != 3 {
		t.Errorf("stmt 1 line range expected 3..3, got %d..%d", res.Statements[1].StartLine, res.Statements[1].EndLine)
	}
}

// Regression R2-ALTA-02: CREATE PROCEDURE/TRIGGER, PACKAGE BODY subprograms, <<lbl>>, <<"LBL">>, and FORALL.
func TestInspectFile_R2_PLSQLHeadersLabelsAndForall(t *testing.T) {
	cases := []struct {
		name string
		sql  string
	}{
		{"CREATE PROCEDURE DELETE without WHERE as 1st stmt", "CREATE OR REPLACE PROCEDURE p AS BEGIN DELETE FROM pedidos; END;\n/"},
		{"CREATE PROCEDURE COMMIT as 1st stmt", "CREATE OR REPLACE PROCEDURE p AS BEGIN COMMIT; END;\n/"},
		{"CREATE TRIGGER UPDATE without WHERE as 1st stmt", "CREATE OR REPLACE TRIGGER tr AFTER INSERT ON pedidos BEGIN UPDATE pedidos SET status = 'X'; END;\n/"},
		{"PACKAGE BODY nested PROCEDURE DELETE without WHERE", "CREATE OR REPLACE PACKAGE BODY pkg AS PROCEDURE helper IS BEGIN DELETE FROM pedidos; END; END pkg;\n/"},
		{"Labeled DELETE without WHERE", "BEGIN <<lbl_del>> DELETE FROM pedidos; END;\n/"},
		{"Quoted label DELETE without WHERE", `BEGIN <<"LBL_DEL">> DELETE FROM pedidos; END;` + "\n/"},
		{"FORALL DELETE without WHERE", "BEGIN FORALL i IN 1..t.COUNT SAVE EXCEPTIONS DELETE FROM pedidos; END;\n/"},
		{"FORALL INDICES OF UPDATE without WHERE", "BEGIN FORALL i IN INDICES OF t UPDATE pedidos SET status = 'X'; END;\n/"},
	}
	for _, tc := range cases {
		r := InspectFile([]byte(tc.sql), "plsql.sql")
		if !r.IsSQL || len(r.Statements) != 1 {
			t.Fatalf("[%s] expected 1 valid PL/SQL stmt, got isSQL=%v len=%d", tc.name, r.IsSQL, len(r.Statements))
		}
		if r.Statements[0].Risk != RiskHigh {
			t.Errorf("[%s] expected HIGH risk, got %s (warnings=%v)", tc.name, r.Statements[0].Risk, r.Statements[0].Warnings)
		}
	}
}

// Regression R2-MED-01: WITH FUNCTION with CASE ... END followed by ')', '+', ',', or nested END END.
func TestSplitStatements_R2_WithFunctionCaseEndDelimiters(t *testing.T) {
	cases := []struct {
		name string
		sql  string
	}{
		{
			"CASE END followed by )",
			`WITH FUNCTION f(x NUMBER) RETURN NUMBER IS
BEGIN
  RETURN (CASE WHEN x = 1 THEN 10 ELSE 20 END);
END f;
SELECT f(1) FROM dual;
UPDATE pedidos SET status = 'OK' WHERE id = 1;`,
		},
		{
			"CASE END followed by +",
			`WITH FUNCTION f(x NUMBER) RETURN NUMBER IS
BEGIN
  RETURN CASE WHEN x = 1 THEN 10 ELSE 20 END + 1;
END;
SELECT f(1) FROM dual;
DELETE FROM pedidos WHERE id = 99;`,
		},
		{
			"Nested CASE END followed by END",
			`WITH FUNCTION f(x NUMBER) RETURN NUMBER IS
BEGIN
  RETURN CASE WHEN x = 1 THEN CASE WHEN x > 0 THEN 1 ELSE 0 END END;
END;
SELECT f(1) FROM dual;
SELECT 2 FROM dual;`,
		},
	}
	for _, tc := range cases {
		res := SplitStatements(tc.sql)
		if len(res.Statements) != 2 {
			t.Errorf("[%s] expected 2 statements, got %d: %+v", tc.name, len(res.Statements), res.Statements)
		}
	}
}

// Regression R2-BAIXA-01: residual English prose rejected; valid CTE, alias UPDATE, tuple UPDATE, and \f accepted.
func TestInspectFile_R2_ResidualProseAndFormFeed(t *testing.T) {
	proseCases := []string{
		"With this change, please select a new date for the release.",
		"Update the server settings and set a reminder for tomorrow.",
	}
	for _, p := range proseCases {
		r := InspectFile([]byte(p), "notes.txt")
		if r.IsSQL {
			t.Errorf("prose %q falsely accepted as SQL: %+v", p, r.Statements)
		}
	}

	validCases := []struct {
		sql  string
		kind StatementKind
	}{
		{"WITH cte AS (SELECT 1 AS n FROM dual) SELECT * FROM cte;", KindRead},
		{"WITH cte(n) AS (SELECT 1 FROM dual) SELECT * FROM cte;", KindRead},
		{"UPDATE pedidos p SET p.status = 'OK' WHERE p.id = 1;", KindDML},
		{"UPDATE pedidos SET (status, valor) = (SELECT 'OK', 10 FROM dual) WHERE id = 1;", KindDML},
	}
	for _, tc := range validCases {
		r := InspectFile([]byte(tc.sql), "valid.sql")
		if !r.IsSQL || len(r.Statements) != 1 || r.Statements[0].Kind != tc.kind {
			t.Errorf("valid SQL %q failed: isSQL=%v stmts=%+v", tc.sql, r.IsSQL, r.Statements)
		}
	}

	// SQL*Plus spool form-feed (\f = 0x0C) must be accepted as text, not binary.
	spool := "SELECT 1 FROM dual;\n\fSELECT 2 FROM dual;\n"
	rSpool := InspectFile([]byte(spool), "spool.txt")
	if rSpool.IsBinary || !rSpool.IsSQL || len(rSpool.Statements) != 2 {
		t.Errorf("expected form-feed spool to be valid SQL with 2 statements, got %+v", rSpool)
	}
}
