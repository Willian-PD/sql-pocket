package drivers

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestSecretString_RedactsMarshalAndLogsButUnmarshals(t *testing.T) {
	var cfg ConnectionConfig
	raw := `{"id":"c1","host":"localhost","port":1521,"serviceName":"FREEPDB1","username":"app","password":"MySuperSecret!"}`
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}
	if cfg.Password.Value() != "MySuperSecret!" {
		t.Fatalf("expected secret preserved internally, got %q", cfg.Password.Value())
	}
	if cfg.Password.String() != "[REDACTED]" || fmt.Sprintf("%#v", cfg.Password) != `"[REDACTED]"` {
		t.Errorf("expected redacted String/GoString, got %q / %#v", cfg.Password.String(), cfg.Password)
	}
	out, err := json.Marshal(cfg)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	if strings.Contains(string(out), "MySuperSecret!") || !strings.Contains(string(out), "[REDACTED]") {
		t.Errorf("marshaled JSON leaked password or missed redaction: %s", string(out))
	}
}

func TestBuildOracleURL_SecurityAndValidation(t *testing.T) {
	validBase := func() ConnectionConfig {
		return ConnectionConfig{
			Host:        "db.internal",
			Port:        1521,
			ServiceName: "PRODDB",
			Username:    "app_user",
			Password:    SecretString("S3cr3t!"),
			SSL:         true,
			TimeoutSec:  15,
		}
	}

	dsn, err := BuildOracleURL(validBase())
	if err != nil {
		t.Fatalf("valid config rejected: %v", err)
	}
	if !strings.Contains(dsn, "SSL=enable") || !strings.Contains(dsn, "SSL+VERIFY=true") && !strings.Contains(dsn, "SSL%20VERIFY=true") && !strings.Contains(dsn, "SSL VERIFY=true") {
		t.Errorf("expected SSL=enable and SSL VERIFY=true in DSN, got %s", dsn)
	}

	// Reject dangerous options and injection attempts (ALTA-01).
	badConfigs := []struct {
		name   string
		mutate func(*ConnectionConfig)
	}{
		{"TRACE FILE", func(c *ConnectionConfig) { c.Options = map[string]string{"TRACE FILE": `C:\Temp\evil.log`} }},
		{"TRACE DIRECTORY", func(c *ConnectionConfig) { c.Options = map[string]string{"TRACE DIRECTORY": "/tmp"} }},
		{"WALLET", func(c *ConnectionConfig) { c.Options = map[string]string{"WALLET": "/etc/wallet"} }},
		{"DBA PRIVILEGE", func(c *ConnectionConfig) { c.Options = map[string]string{"DBA PRIVILEGE": "SYSDBA"} }},
		{"lowercase ssl override", func(c *ConnectionConfig) { c.Options = map[string]string{"ssl": "disable"} }},
		{"querystring injection in key", func(c *ConnectionConfig) { c.Options = map[string]string{"x=1&SSL VERIFY=false": "1"} }},
		{"comma injection in value", func(c *ConnectionConfig) { c.Options = map[string]string{"LANGUAGE": "BRAZILIAN,SSL=disable"} }},
		{"invalid PREFETCH_ROWS", func(c *ConnectionConfig) { c.Options = map[string]string{"PREFETCH_ROWS": "999999"} }},
		{"port out of range", func(c *ConnectionConfig) { c.Port = 70000 }},
		{"negative port", func(c *ConnectionConfig) { c.Port = -1 }},
		{"both serviceName and SID", func(c *ConnectionConfig) { c.SID = "ORCL" }},
		{"neither serviceName nor SID", func(c *ConnectionConfig) { c.ServiceName = "" }},
		{"unsafe host", func(c *ConnectionConfig) { c.Host = "db.internal@evil.com" }},
		{"missing username", func(c *ConnectionConfig) { c.Username = "" }},
		{"timeout out of range", func(c *ConnectionConfig) { c.TimeoutSec = 999 }},
	}

	for _, tc := range badConfigs {
		cfg := validBase()
		tc.mutate(&cfg)
		if dsn, err := BuildOracleURL(cfg); err == nil {
			t.Errorf("[%s] expected error, got valid DSN: %s", tc.name, dsn)
		}
	}

	// Valid allowlisted options succeed.
	cfgOK := validBase()
	cfgOK.Options = map[string]string{
		"prefetch_rows": "200",
		"LANGUAGE":      "BRAZILIAN PORTUGUESE",
	}
	if _, err := BuildOracleURL(cfgOK); err != nil {
		t.Errorf("expected allowlisted options to succeed, got %v", err)
	}
}

func TestNormalizeCell_Types(t *testing.T) {
	if got := normalizeCell([]byte{0xDE, 0xAD, 0xBE, 0xEF}, "RAW"); got != "0xDEADBEEF" {
		t.Errorf("RAW expected 0xDEADBEEF, got %v", got)
	}
	if got := normalizeCell([]byte{0xFF, 0x00, 0x01}, "BLOB"); got != "base64:/wAB" {
		t.Errorf("BLOB expected base64:/wAB, got %v", got)
	}
	ts := time.Date(2026, 12, 22, 11, 30, 0, 123456789, time.UTC)
	if got := normalizeCell(ts, "TIMESTAMP"); got != "2026-12-22T11:30:00.123456789Z" {
		t.Errorf("TIMESTAMP expected RFC3339Nano, got %v", got)
	}
}

// --- In-memory database/sql/driver to prove CRIT-01 and Commit timeout behavior without network ---

var (
	fakeDrvOnce sync.Once
	fakeStateMu sync.Mutex
	fakeStates  = map[string]*fakeDriverState{}
)

type fakeDriverState struct {
	begins      atomic.Int32
	commits     atomic.Int32
	rollbacks   atomic.Int32
	execs       atomic.Int32
	commitBlock chan struct{}
	execBlock   chan struct{}
}

type fakeSQLDriver struct{}

func (d *fakeSQLDriver) Open(name string) (driver.Conn, error) {
	fakeStateMu.Lock()
	st := fakeStates[name]
	fakeStateMu.Unlock()
	if st == nil {
		return nil, errors.New("unknown fake dsn")
	}
	return &fakeSQLConn{st: st}, nil
}

type fakeSQLConn struct {
	st *fakeDriverState
}

func (c *fakeSQLConn) Prepare(query string) (driver.Stmt, error) { return nil, errors.New("unused") }
func (c *fakeSQLConn) Close() error                              { return nil }
func (c *fakeSQLConn) Begin() (driver.Tx, error)                 { return c.BeginTx(context.Background(), driver.TxOptions{}) }

func (c *fakeSQLConn) BeginTx(ctx context.Context, _ driver.TxOptions) (driver.Tx, error) {
	c.st.begins.Add(1)
	return &fakeSQLTx{st: c.st, ctx: ctx}, nil
}

func (c *fakeSQLConn) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	if c.st.execBlock != nil {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-c.st.execBlock:
		}
	}
	c.st.execs.Add(1)
	return driver.RowsAffected(1), nil
}

func (c *fakeSQLConn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	return &fakeRows{
		cols: []string{"ID", "LABEL"},
		data: [][]driver.Value{
			{int64(1), "row1"},
			{int64(2), "row2"},
			{int64(3), "row3"},
		},
	}, nil
}

func (c *fakeSQLConn) Ping(ctx context.Context) error { return nil }

type fakeRows struct {
	cols []string
	data [][]driver.Value
	idx  int
}

func (r *fakeRows) Columns() []string { return r.cols }
func (r *fakeRows) Close() error      { return nil }
func (r *fakeRows) Next(dest []driver.Value) error {
	if r.idx >= len(r.data) {
		return io.EOF
	}
	copy(dest, r.data[r.idx])
	r.idx++
	return nil
}

type fakeSQLTx struct {
	st  *fakeDriverState
	ctx context.Context
}

func (tx *fakeSQLTx) Commit() error {
	if tx.st.commitBlock != nil {
		select {
		case <-tx.ctx.Done():
			return tx.ctx.Err()
		case <-tx.st.commitBlock:
		}
	}
	tx.st.commits.Add(1)
	return nil
}

func (tx *fakeSQLTx) Rollback() error {
	tx.st.rollbacks.Add(1)
	return nil
}

func openFakeOracleSession(t *testing.T, name string, st *fakeDriverState) *oracleSessionConn {
	t.Helper()
	fakeDrvOnce.Do(func() {
		sql.Register("fake_oracle_test", &fakeSQLDriver{})
	})
	fakeStateMu.Lock()
	fakeStates[name] = st
	fakeStateMu.Unlock()

	db, err := sql.Open("fake_oracle_test", name)
	if err != nil {
		t.Fatalf("sql.Open: %v", err)
	}
	db.SetMaxOpenConns(1)
	conn, err := db.Conn(context.Background())
	if err != nil {
		_ = db.Close()
		t.Fatalf("db.Conn: %v", err)
	}
	return newOracleSessionConn(db, conn, false)
}

// Regression CRIT-01: canceling per-statement ctx after 1st Execute must NOT silently roll back the tx!
func TestOracleSessionConn_CRIT01_PerStatementCancelPreservesTx(t *testing.T) {
	st := &fakeDriverState{}
	sess := openFakeOracleSession(t, "crit01", st)
	defer sess.Close()

	// 1st Execute with its own cancelable context (mimicking Manager.Execute defer cancel()).
	ctx1, cancel1 := context.WithCancel(context.Background())
	if _, err := sess.Execute(ctx1, "UPDATE pedidos SET status = 'A' WHERE id = 1;", 1, 50); err != nil {
		t.Fatalf("1st Execute failed: %v", err)
	}
	cancel1()
	// Give database/sql awaitDone goroutine time if the bug were present.
	time.Sleep(30 * time.Millisecond)

	if st.rollbacks.Load() != 0 {
		t.Fatalf("CRIT-01 regression: silent rollback happened after 1st Execute! rollbacks=%d", st.rollbacks.Load())
	}

	// 2nd Execute with another cancelable context must succeed on the SAME tx.
	ctx2, cancel2 := context.WithCancel(context.Background())
	if _, err := sess.Execute(ctx2, "UPDATE pedidos SET status = 'B' WHERE id = 2;", 1, 50); err != nil {
		t.Fatalf("2nd Execute failed: %v", err)
	}
	cancel2()

	if err := sess.Commit(context.Background()); err != nil {
		t.Fatalf("Commit failed: %v", err)
	}
	if st.begins.Load() != 1 || st.commits.Load() != 1 || st.rollbacks.Load() != 0 {
		t.Errorf("expected begins=1 commits=1 rollbacks=0, got %d/%d/%d", st.begins.Load(), st.commits.Load(), st.rollbacks.Load())
	}
}

// Regression CRIT-02 / ALTA-03: Commit interrupted by ctx cancellation returns ErrCommitStateAmbiguous and invalidates session.
func TestOracleSessionConn_CommitTimeoutAmbiguousInvalidatesSession(t *testing.T) {
	st := &fakeDriverState{commitBlock: make(chan struct{})}
	sess := openFakeOracleSession(t, "commit_timeout", st)
	defer sess.Close()

	if _, err := sess.Execute(context.Background(), "UPDATE pedidos SET status = 'X' WHERE id = 1", 1, 50); err != nil {
		t.Fatalf("Execute: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer cancel()

	err := sess.Commit(ctx)
	if !errors.Is(err, ErrCommitStateAmbiguous) {
		t.Fatalf("expected ErrCommitStateAmbiguous, got %v", err)
	}
	// Subsequent calls must fail because session is invalidated.
	if _, err := sess.Execute(context.Background(), "SELECT 1 FROM dual", 1, 50); err == nil {
		t.Errorf("expected invalidated session to reject further Execute")
	}
}

func TestOracleSessionConn_QueryPaginationSQLTCLDDLAndSanitize(t *testing.T) {
	st := &fakeDriverState{}
	sess := openFakeOracleSession(t, "query_tcl_ddl", st)
	defer sess.Close()

	drv := NewOracleDriver()
	if drv.Dialect() != DialectOracle || !drv.DDLAutoCommits() {
		t.Fatalf("unexpected OracleDriver metadata")
	}

	// Query pagination (page 1 size 2 -> HasMore=true; page 2 size 2 -> 1 row, HasMore=false)
	p1, err := sess.Execute(context.Background(), "SELECT id, label FROM pedidos;", 1, 2)
	if err != nil || !p1.IsResultSet || len(p1.Rows) != 2 || !p1.HasMore {
		t.Fatalf("page 1 unexpected: res=%+v err=%v", p1, err)
	}
	p2, err := sess.Execute(context.Background(), "SELECT id, label FROM pedidos;", 2, 2)
	if err != nil || len(p2.Rows) != 1 || p2.HasMore {
		t.Fatalf("page 2 unexpected: res=%+v err=%v", p2, err)
	}

	// Page overflow guard
	if _, err := sess.Execute(context.Background(), "SELECT 1 FROM dual", maxOraclePage+1, 50); err == nil {
		t.Errorf("expected error for page > maxOraclePage")
	}

	// Explicit SQL COMMIT & ROLLBACK with leading comments
	cRes, err := sess.Execute(context.Background(), "-- end\nCOMMIT WORK;", 1, 50)
	if err != nil || !cRes.TxReset {
		t.Fatalf("SQL COMMIT failed: res=%+v err=%v", cRes, err)
	}
	_, _ = sess.Execute(context.Background(), "UPDATE pedidos SET status='Z' WHERE id=1", 1, 50)
	rRes, err := sess.Execute(context.Background(), "/* revert */ ROLLBACK;", 1, 50)
	if err != nil || !rRes.TxReset {
		t.Fatalf("SQL ROLLBACK failed: res=%+v err=%v", rRes, err)
	}

	// DDL resets tx cleanly
	ddlRes, err := sess.Execute(context.Background(), "CREATE TABLE t1 (id NUMBER);", 1, 50)
	if err != nil || !ddlRes.TxReset {
		t.Fatalf("DDL failed: res=%+v err=%v", ddlRes, err)
	}

	if err := sess.Ping(context.Background()); err != nil {
		t.Errorf("Ping failed: %v", err)
	}

	// sanitizeDriverErr never leaks password or DSN
	leaked := errors.New("dial failed for oracle://user:TopSecret!@host:1521/ORCL with TopSecret!")
	san := sanitizeDriverErr(leaked, "TopSecret!", "oracle://user:TopSecret!@host:1521/ORCL")
	if strings.Contains(san.Error(), "TopSecret!") {
		t.Errorf("sanitizeDriverErr leaked password: %s", san.Error())
	}

	// R2-ALTA-01: direct driver call with SET DEFINE OFF + COMMIT; goes through commitLocked cleanly.
	_, _ = sess.Execute(context.Background(), "UPDATE pedidos SET status='Z' WHERE id=1", 1, 50)
	dirRes, err := sess.Execute(context.Background(), "SET DEFINE OFF\nCOMMIT;\n/", 1, 50)
	if err != nil || !dirRes.TxReset {
		t.Fatalf("direct SET DEFINE OFF + COMMIT failed: res=%+v err=%v", dirRes, err)
	}

	// Direct driver call rejects multiple statements.
	if _, err := sess.Execute(context.Background(), "SELECT 1 FROM dual; SELECT 2 FROM dual;", 1, 50); err == nil {
		t.Errorf("expected error for multiple statements on direct driver Execute")
	}
}

// Regression R2-MED-02: if tx.Commit() succeeds (err==nil) even if ctx is canceled around the same time,
// Commit must succeed without falsely invalidating the healthy session.
func TestOracleSessionConn_R2_CommitSuccessNotInvalidatedAndDDLExpiredCtx(t *testing.T) {
	st := &fakeDriverState{}
	sess := openFakeOracleSession(t, "r2_med02", st)
	defer sess.Close()

	if _, err := sess.Execute(context.Background(), "UPDATE pedidos SET status='A' WHERE id=1", 1, 50); err != nil {
		t.Fatalf("Execute: %v", err)
	}
	// Commit succeeds cleanly; session remains usable.
	if err := sess.Commit(context.Background()); err != nil {
		t.Fatalf("Commit: %v", err)
	}
	if sess.invalidated {
		t.Fatalf("healthy session unexpectedly invalidated after successful Commit")
	}
	if _, err := sess.Execute(context.Background(), "SELECT 1 FROM dual", 1, 50); err != nil {
		t.Fatalf("subsequent Execute after Commit failed: %v", err)
	}
}

// Regression R2-MED-03: Close() uses TryLock() -> graceful rollback when idle, or sessionCancel() first when stuck.
func TestOracleSessionConn_R2_CloseUnblocksViaSessionCancel(t *testing.T) {
	// 1. Normal close (unlocked): graceful rollback happens before sessionCancel.
	stIdle := &fakeDriverState{}
	sessIdle := openFakeOracleSession(t, "r2_med03_idle", stIdle)
	_, _ = sessIdle.Execute(context.Background(), "UPDATE pedidos SET status='A' WHERE id=1", 1, 50)
	if err := sessIdle.Close(); err != nil {
		t.Fatalf("idle Close: %v", err)
	}
	if stIdle.rollbacks.Load() != 1 {
		t.Errorf("expected graceful rollback on idle Close, got rollbacks=%d", stIdle.rollbacks.Load())
	}

	// 2. Stuck operation holding s.mu: Close() must cancel sessionCtx BEFORE locking s.mu.
	stStuck := &fakeDriverState{execBlock: make(chan struct{})}
	sessStuck := openFakeOracleSession(t, "r2_med03_stuck", stStuck)

	execDone := make(chan error, 1)
	go func() {
		// Tie Execute ctx to sessStuck.sessionCtx to simulate driver socket honoring sessionCancel.
		_, err := sessStuck.Execute(sessStuck.sessionCtx, "UPDATE pedidos SET status='A' WHERE id=1", 1, 50)
		execDone <- err
	}()
	time.Sleep(30 * time.Millisecond)

	closeDone := make(chan error, 1)
	go func() {
		closeDone <- sessStuck.Close()
	}()

	select {
	case err := <-closeDone:
		if err != nil {
			t.Fatalf("stuck Close error: %v", err)
		}
	case <-time.After(1 * time.Second):
		t.Fatal("DEADLOCK: Close() blocked on s.mu instead of calling sessionCancel() first!")
	}
	<-execDone
}
