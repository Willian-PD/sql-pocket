package session

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"sqlpocket/core/drivers"
)

type mockConn struct {
	mu           sync.Mutex
	commits      atomic.Int32
	rollbacks    atomic.Int32
	pings        atomic.Int32
	closed       atomic.Bool
	blockExec    chan struct{}
	commitErr    error
	rowsAffected int64
}

func (c *mockConn) Execute(ctx context.Context, sqlText string, page, pageSize int) (*drivers.QueryResult, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.blockExec != nil {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-c.blockExec:
		}
	}
	aff := c.rowsAffected
	if aff == 0 {
		aff = 1
	}
	return &drivers.QueryResult{
		RowsAffected: aff,
		IsResultSet:  false,
		Message:      "1 row(s) affected.",
	}, nil
}

func (c *mockConn) Commit(_ context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.commitErr != nil {
		return c.commitErr
	}
	c.commits.Add(1)
	return nil
}

func (c *mockConn) Rollback(_ context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.rollbacks.Add(1)
	return nil
}

func (c *mockConn) Ping(_ context.Context) error {
	c.pings.Add(1)
	return nil
}

func (c *mockConn) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.rollbacks.Add(1)
	c.closed.Store(true)
	return nil
}

type mockDriver struct {
	dialect        drivers.Dialect
	ddlAutoCommits bool
	lastConn       *mockConn
	block          bool
	commitErr      error
}

func (d *mockDriver) Dialect() drivers.Dialect {
	if d.dialect == "" {
		return drivers.DialectOracle
	}
	return d.dialect
}
func (d *mockDriver) DDLAutoCommits() bool { return d.ddlAutoCommits }
func (d *mockDriver) TestConnection(_ context.Context, _ drivers.ConnectionConfig) (time.Duration, error) {
	return 5 * time.Millisecond, nil
}
func (d *mockDriver) OpenSession(_ context.Context, _ drivers.ConnectionConfig) (drivers.SessionConn, error) {
	mc := &mockConn{commitErr: d.commitErr}
	if d.block {
		mc.blockExec = make(chan struct{})
	}
	d.lastConn = mc
	return mc, nil
}

func TestManager_TransactionLifecycleAndSavepoint(t *testing.T) {
	mgr := NewManager(5 * time.Minute)
	defer mgr.Close()

	md := &mockDriver{ddlAutoCommits: true}
	mgr.RegisterDriver(md)

	info, err := mgr.OpenSession(context.Background(), drivers.ConnectionConfig{
		ID:          "conn-1",
		Name:        "Oracle DEV",
		Dialect:     drivers.DialectOracle,
		Environment: drivers.EnvDev,
	})
	if err != nil {
		t.Fatalf("OpenSession: %v", err)
	}

	resp, err := mgr.Execute(context.Background(), info.SessionID, "UPDATE pedidos SET status = 'OK' WHERE id = 1", ExecuteOptions{Page: 1, PageSize: 50})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if !resp.HasUncommittedChanges || resp.PendingDMLCount != 1 {
		t.Fatalf("expected uncommitted=true count=1, got %v/%d", resp.HasUncommittedChanges, resp.PendingDMLCount)
	}

	// Regression CRIT-08: SAVEPOINT and ROLLBACK TO SAVEPOINT must preserve uncommitted changes!
	respSP, err := mgr.Execute(context.Background(), info.SessionID, "SAVEPOINT sp1", ExecuteOptions{})
	if err != nil {
		t.Fatalf("SAVEPOINT: %v", err)
	}
	if !respSP.HasUncommittedChanges || respSP.PendingDMLCount != 1 {
		t.Fatalf("CRIT-08 regression: SAVEPOINT cleared uncommitted state: %+v", respSP)
	}

	respRTS, err := mgr.Execute(context.Background(), info.SessionID, "ROLLBACK TO SAVEPOINT sp1", ExecuteOptions{})
	if err != nil {
		t.Fatalf("ROLLBACK TO SAVEPOINT: %v", err)
	}
	if !respRTS.HasUncommittedChanges || respRTS.PendingDMLCount != 1 {
		t.Fatalf("CRIT-08 regression: ROLLBACK TO SAVEPOINT cleared uncommitted state: %+v", respRTS)
	}

	if err := mgr.Commit(context.Background(), info.SessionID); err != nil {
		t.Fatalf("Commit: %v", err)
	}
	if md.lastConn.commits.Load() != 1 {
		t.Errorf("expected 1 commit call, got %d", md.lastConn.commits.Load())
	}

	sessions := mgr.ListSessions()
	if len(sessions) != 1 || sessions[0].HasUncommittedChanges {
		t.Errorf("expected uncommitted=false after commit, got %+v", sessions)
	}

	if err := mgr.Ping(context.Background(), info.SessionID); err != nil {
		t.Errorf("Ping failed: %v", err)
	}
}

// Regression CRIT-08: DDL auto-commit depends on driver dialect (Postgres keeps tx open!).
func TestManager_DDLAutoCommitPerDialectAndForUpdate(t *testing.T) {
	mgr := NewManager(5 * time.Minute)
	defer mgr.Close()

	pg := &mockDriver{dialect: drivers.DialectPostgres, ddlAutoCommits: false}
	mgr.RegisterDriver(pg)

	info, err := mgr.OpenSession(context.Background(), drivers.ConnectionConfig{
		ID:          "pg-1",
		Dialect:     drivers.DialectPostgres,
		Environment: drivers.EnvDev,
	})
	if err != nil {
		t.Fatalf("OpenSession: %v", err)
	}

	resp, err := mgr.Execute(context.Background(), info.SessionID, "CREATE TABLE tmp_x (id INT)", ExecuteOptions{})
	if err != nil {
		t.Fatalf("DDL: %v", err)
	}
	if !resp.HasUncommittedChanges {
		t.Errorf("expected Postgres DDL to keep HasUncommittedChanges=true")
	}

	_ = mgr.Rollback(context.Background(), info.SessionID)

	respFU, err := mgr.Execute(context.Background(), info.SessionID, "SELECT * FROM pedidos FOR UPDATE", ExecuteOptions{})
	if err != nil {
		t.Fatalf("SELECT FOR UPDATE: %v", err)
	}
	if !respFU.HasUncommittedChanges {
		t.Errorf("expected SELECT ... FOR UPDATE to set HasUncommittedChanges=true")
	}
}

// Regression CRIT-02: concurrent Commit while Execute is running must NOT deadlock Cancel, ListSessions, or Close!
func TestManager_CRIT02_NoDeadlockOnConcurrentCommit(t *testing.T) {
	mgr := NewManager(5 * time.Minute)

	md := &mockDriver{block: true}
	mgr.RegisterDriver(md)

	info, err := mgr.OpenSession(context.Background(), drivers.ConnectionConfig{
		ID:      "conn-deadlock",
		Dialect: drivers.DialectOracle,
	})
	if err != nil {
		t.Fatalf("OpenSession: %v", err)
	}

	execErrCh := make(chan error, 1)
	go func() {
		_, err := mgr.Execute(context.Background(), info.SessionID, "SELECT * FROM pedidos", ExecuteOptions{})
		execErrCh <- err
	}()

	time.Sleep(30 * time.Millisecond)

	// Concurrent Commit must return ErrQueryAlreadyRunning immediately (never block!).
	if err := mgr.Commit(context.Background(), info.SessionID); !errors.Is(err, ErrQueryAlreadyRunning) {
		t.Fatalf("expected ErrQueryAlreadyRunning on concurrent Commit, got %v", err)
	}

	// ListSessions must not block.
	doneList := make(chan []SessionInfo, 1)
	go func() { doneList <- mgr.ListSessions() }()
	select {
	case list := <-doneList:
		if len(list) != 1 || !list[0].Busy {
			t.Errorf("expected 1 busy session, got %+v", list)
		}
	case <-time.After(300 * time.Millisecond):
		t.Fatal("DEADLOCK: ListSessions blocked!")
	}

	// Cancel must not block and must cancel the in-flight Execute.
	if err := mgr.Cancel(info.SessionID); err != nil {
		t.Fatalf("Cancel: %v", err)
	}
	select {
	case err := <-execErrCh:
		if err == nil {
			t.Fatalf("expected canceled error from Execute")
		}
	case <-time.After(1 * time.Second):
		t.Fatal("DEADLOCK: Execute did not abort after Cancel!")
	}

	// Manager.Close must return promptly.
	closedCh := make(chan struct{})
	go func() {
		mgr.Close()
		close(closedCh)
	}()
	select {
	case <-closedCh:
	case <-time.After(1 * time.Second):
		t.Fatal("DEADLOCK: Manager.Close blocked!")
	}
}

// Regression ALTA-02 + Decisions #1 & #2: PROD guardrails, multi-statement rejection, EXEC rejection.
func TestManager_ProdGuardrailsMultiStatementAndExec(t *testing.T) {
	mgr := NewManager(5 * time.Minute)
	defer mgr.Close()

	md := &mockDriver{ddlAutoCommits: true}
	mgr.RegisterDriver(md)

	info, err := mgr.OpenSession(context.Background(), drivers.ConnectionConfig{
		ID:          "conn-prod",
		Name:        "Oracle PROD",
		Dialect:     drivers.DialectOracle,
		Environment: drivers.EnvProd,
	})
	if err != nil {
		t.Fatalf("OpenSession: %v", err)
	}

	// 1. Multi-statement must be rejected BEFORE executing!
	_, err = mgr.Execute(context.Background(), info.SessionID, "SELECT 1 FROM dual; DROP TABLE pedidos;", ExecuteOptions{})
	if !errors.Is(err, ErrMultipleStatementsNotAllowed) {
		t.Fatalf("expected ErrMultipleStatementsNotAllowed, got %v", err)
	}

	// 2. SQL*Plus EXEC must be rejected with ErrNonExecutableStatement.
	_, err = mgr.Execute(context.Background(), info.SessionID, "EXEC sp_atualiza(1);", ExecuteOptions{})
	if !errors.Is(err, ErrNonExecutableStatement) {
		t.Fatalf("expected ErrNonExecutableStatement, got %v", err)
	}

	// 3. HIGH risk in PROD without AllowHighRisk must be blocked.
	_, err = mgr.Execute(context.Background(), info.SessionID, "DELETE FROM pedidos;", ExecuteOptions{})
	var hrErr *HighRiskConfirmationError
	if !errors.Is(err, ErrHighRiskConfirmationRequired) || !errors.As(err, &hrErr) {
		t.Fatalf("expected HighRiskConfirmationError in PROD, got %v", err)
	}
	if len(hrErr.Warnings) == 0 {
		t.Errorf("expected warnings in HighRiskConfirmationError")
	}

	// 4. With AllowHighRisk=true, PROD execution is permitted.
	if _, err := mgr.Execute(context.Background(), info.SessionID, "DELETE FROM pedidos;", ExecuteOptions{AllowHighRisk: true}); err != nil {
		t.Fatalf("expected AllowHighRisk=true to succeed, got %v", err)
	}
}

// Regression ALTA-06: OpenSession after Close fails; MaxSessions enforced; ambiguous commit invalidates session.
func TestManager_LifecycleLimitsAndAmbiguousCommit(t *testing.T) {
	mgr := NewManager(5 * time.Minute)
	mgr.SetMaxSessions(1)

	md := &mockDriver{commitErr: drivers.ErrCommitStateAmbiguous}
	mgr.RegisterDriver(md)

	s1, err := mgr.OpenSession(context.Background(), drivers.ConnectionConfig{
		ID:      "c1",
		Dialect: drivers.DialectOracle,
	})
	if err != nil {
		t.Fatalf("OpenSession 1: %v", err)
	}

	if _, err := mgr.OpenSession(context.Background(), drivers.ConnectionConfig{
		ID:      "c2",
		Dialect: drivers.DialectOracle,
	}); !errors.Is(err, ErrMaxSessionsReached) {
		t.Fatalf("expected ErrMaxSessionsReached, got %v", err)
	}

	// Ambiguous commit must NOT clear state and must remove/invalidate the session.
	if err := mgr.Commit(context.Background(), s1.SessionID); !errors.Is(err, drivers.ErrCommitStateAmbiguous) {
		t.Fatalf("expected ErrCommitStateAmbiguous, got %v", err)
	}
	if len(mgr.ListSessions()) != 0 {
		t.Errorf("expected ambiguous-commit session to be removed, got %d", len(mgr.ListSessions()))
	}

	mgr.Close()

	// OpenSession after Manager.Close must fail (no leak!).
	if _, err := mgr.OpenSession(context.Background(), drivers.ConnectionConfig{
		ID:      "c3",
		Dialect: drivers.DialectOracle,
	}); !errors.Is(err, ErrManagerClosed) {
		t.Fatalf("expected ErrManagerClosed after Close, got %v", err)
	}
}

func TestManager_IdleTimeoutAutoRollback(t *testing.T) {
	mgr := NewManager(120 * time.Millisecond)
	defer mgr.Close()

	md := &mockDriver{}
	mgr.RegisterDriver(md)

	info, err := mgr.OpenSession(context.Background(), drivers.ConnectionConfig{
		ID:      "conn-2",
		Dialect: drivers.DialectOracle,
	})
	if err != nil {
		t.Fatalf("OpenSession: %v", err)
	}

	time.Sleep(260 * time.Millisecond)

	if !md.lastConn.closed.Load() {
		t.Fatalf("expected idle session to be closed automatically")
	}
	if md.lastConn.rollbacks.Load() == 0 {
		t.Fatalf("expected automatic rollback on idle timeout")
	}
	if _, err := mgr.Execute(context.Background(), info.SessionID, "SELECT 1 FROM dual", ExecuteOptions{}); err != ErrSessionNotFound {
		t.Fatalf("expected ErrSessionNotFound after reap, got %v", err)
	}
}
