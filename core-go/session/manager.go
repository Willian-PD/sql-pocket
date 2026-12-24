package session

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"sqlpocket/core/drivers"
	"sqlpocket/core/parser"
)

const (
	DefaultIdleTimeout    = 10 * time.Minute
	DefaultMaxSessions    = 20
	maxReapInterval       = 30 * time.Second
	minReapInterval       = 50 * time.Millisecond
	closeBusyWaitTimeout  = 3 * time.Second
)

var (
	ErrSessionNotFound              = errors.New("session not found")
	ErrSessionClosed                = errors.New("session closed")
	ErrManagerClosed                = errors.New("session manager closed")
	ErrMaxSessionsReached           = errors.New("maximum number of open sessions reached")
	ErrUnsupportedDialect           = errors.New("unsupported database dialect")
	ErrQueryAlreadyRunning          = errors.New("an operation is already running in this session")
	ErrMultipleStatementsNotAllowed = errors.New("multiple SQL statements are not allowed in a single Execute call")
	ErrNonExecutableStatement       = errors.New("statement is not directly executable")
	ErrOnlySkippedDirectives        = errors.New("diretiva SQL*Plus ignorada — nenhum comando SQL executável encontrado")
	ErrHighRiskConfirmationRequired = errors.New("high-risk statement requires explicit confirmation in PROD")
)

// HighRiskConfirmationError is returned when a HIGH-risk or unrecognized statement is blocked in PROD.
type HighRiskConfirmationError struct {
	Kind     parser.StatementKind `json:"kind"`
	Risk     parser.RiskLevel     `json:"risk"`
	Warnings []string             `json:"warnings,omitempty"`
}

func (e *HighRiskConfirmationError) Error() string {
	if len(e.Warnings) > 0 {
		return fmt.Sprintf("%s (%s/%s): %s", ErrHighRiskConfirmationRequired.Error(), e.Kind, e.Risk, strings.Join(e.Warnings, "; "))
	}
	return fmt.Sprintf("%s (%s/%s)", ErrHighRiskConfirmationRequired.Error(), e.Kind, e.Risk)
}

func (e *HighRiskConfirmationError) Unwrap() error {
	return ErrHighRiskConfirmationRequired
}

// ExecuteOptions controls pagination and safety overrides for Manager.Execute.
type ExecuteOptions struct {
	Page          int  `json:"page"`
	PageSize      int  `json:"pageSize"`
	AllowHighRisk bool `json:"allowHighRisk"`
}

// SessionInfo is the safe, serializable snapshot of an active session (never exposes passwords).
type SessionInfo struct {
	SessionID             string              `json:"sessionId"`
	ConnectionID          string              `json:"connectionId"`
	ConnectionName        string              `json:"connectionName"`
	Dialect               drivers.Dialect     `json:"dialect"`
	Environment           drivers.Environment `json:"environment"`
	HasUncommittedChanges bool                `json:"hasUncommittedChanges"`
	PendingDMLCount       int                 `json:"pendingDmlCount"`
	Busy                  bool                `json:"busy"`
	CreatedAt             time.Time           `json:"createdAt"`
	LastActivity          time.Time           `json:"lastActivity"`
}

// ExecutionResponse wraps QueryResult with updated transaction state for the UI bar.
type ExecutionResponse struct {
	Result                *drivers.QueryResult `json:"result"`
	HasUncommittedChanges bool                 `json:"hasUncommittedChanges"`
	PendingDMLCount       int                  `json:"pendingDmlCount"`
}

type managedSession struct {
	mu                    sync.Mutex
	id                    string
	cfg                   drivers.ConnectionConfig
	ddlAutoCommits        bool
	conn                  drivers.SessionConn
	hasUncommittedChanges bool
	pendingDMLCount       int
	createdAt             time.Time
	lastActivity          time.Time
	busy                  bool
	closed                bool
	cancelRunning         context.CancelFunc
	opDone                chan struct{}
}

// Manager maintains active stateful database sessions with automatic idle rollback.
type Manager struct {
	mu          sync.RWMutex
	drivers     map[drivers.Dialect]drivers.Driver
	sessions    map[string]*managedSession
	idleTimeout time.Duration
	maxSessions int
	closed      bool
	stopCh      chan struct{}
	stopOnce    sync.Once
}

// NewManager creates a Session Manager with the given idle timeout (default 10 minutes)
// and DefaultMaxSessions (20).
func NewManager(idleTimeout time.Duration) *Manager {
	if idleTimeout <= 0 {
		idleTimeout = DefaultIdleTimeout
	}
	m := &Manager{
		drivers:     make(map[drivers.Dialect]drivers.Driver),
		sessions:    make(map[string]*managedSession),
		idleTimeout: idleTimeout,
		maxSessions: DefaultMaxSessions,
		stopCh:      make(chan struct{}),
	}
	interval := idleTimeout / 4
	if interval > maxReapInterval {
		interval = maxReapInterval
	}
	if interval < minReapInterval {
		interval = minReapInterval
	}
	go m.reapLoop(interval)
	return m
}

// SetMaxSessions updates the maximum number of concurrent open sessions.
func (m *Manager) SetMaxSessions(limit int) {
	if limit <= 0 {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.maxSessions = limit
}

// RegisterDriver registers a database dialect adapter (Oracle, Postgres, etc.).
func (m *Manager) RegisterDriver(d drivers.Driver) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.drivers[d.Dialect()] = d
}

func (m *Manager) getDriver(dialect drivers.Dialect) (drivers.Driver, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.closed {
		return nil, ErrManagerClosed
	}
	d, ok := m.drivers[dialect]
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrUnsupportedDialect, dialect)
	}
	return d, nil
}

// TestConnection verifies reachability without keeping a session open.
func (m *Manager) TestConnection(ctx context.Context, cfg drivers.ConnectionConfig) (time.Duration, error) {
	d, err := m.getDriver(cfg.Dialect)
	if err != nil {
		return 0, err
	}
	return d.TestConnection(ctx, cfg)
}

// OpenSession creates a new stateful database session with autoCommit = false.
func (m *Manager) OpenSession(ctx context.Context, cfg drivers.ConnectionConfig) (SessionInfo, error) {
	m.mu.RLock()
	if m.closed {
		m.mu.RUnlock()
		return SessionInfo{}, ErrManagerClosed
	}
	if len(m.sessions) >= m.maxSessions {
		m.mu.RUnlock()
		return SessionInfo{}, ErrMaxSessionsReached
	}
	d, ok := m.drivers[cfg.Dialect]
	m.mu.RUnlock()
	if !ok {
		return SessionInfo{}, fmt.Errorf("%w: %s", ErrUnsupportedDialect, cfg.Dialect)
	}

	conn, err := d.OpenSession(ctx, cfg)
	if err != nil {
		return SessionInfo{}, err
	}

	now := time.Now()
	s := &managedSession{
		cfg:            cfg,
		ddlAutoCommits: d.DDLAutoCommits(),
		conn:           conn,
		createdAt:      now,
		lastActivity:   now,
	}

	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		_ = conn.Close()
		return SessionInfo{}, ErrManagerClosed
	}
	if len(m.sessions) >= m.maxSessions {
		m.mu.Unlock()
		_ = conn.Close()
		return SessionInfo{}, ErrMaxSessionsReached
	}
	id, err := m.allocateUniqueSessionIDLocked()
	if err != nil {
		m.mu.Unlock()
		_ = conn.Close()
		return SessionInfo{}, err
	}
	s.id = id
	m.sessions[id] = s
	info := s.info()
	m.mu.Unlock()

	return info, nil
}

// Execute inspects and runs a single SQL statement inside the session's active transaction.
// It rejects multiple statements, non-executable SQL*Plus shortcuts (EXEC), and unconfirmed HIGH-risk/UNKNOWN statements in PROD.
func (m *Manager) Execute(ctx context.Context, sessionID, sqlText string, opts ExecuteOptions) (*ExecutionResponse, error) {
	s, err := m.getSession(sessionID)
	if err != nil {
		return nil, err
	}

	// Inspect BEFORE touching the database.
	report := parser.InspectFile([]byte(sqlText), "inline.sql")
	if len(report.Statements) == 0 {
		if len(report.SkippedDirectives) > 0 {
			return nil, fmt.Errorf("%w (%s)", ErrOnlySkippedDirectives, strings.Join(report.SkippedDirectives, "; "))
		}
		return nil, errors.New("empty SQL statement")
	}
	if len(report.Statements) > 1 {
		return nil, ErrMultipleStatementsNotAllowed
	}
	stmt := report.Statements[0]
	if !stmt.Executable {
		return nil, fmt.Errorf("%w: %s", ErrNonExecutableStatement, strings.Join(stmt.Warnings, "; "))
	}

	execCtx, release, err := s.beginOperation(ctx, func() error {
		if s.cfg.Environment == drivers.EnvProd && !opts.AllowHighRisk &&
			(stmt.Risk == parser.RiskHigh || stmt.Kind == parser.KindUnknown) {
			return &HighRiskConfirmationError{
				Kind:     stmt.Kind,
				Risk:     stmt.Risk,
				Warnings: stmt.Warnings,
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	defer release()

	res, err := s.conn.Execute(execCtx, stmt.SQL, opts.Page, opts.PageSize)
	if err != nil {
		if errors.Is(err, drivers.ErrCommitStateAmbiguous) {
			m.removeAndInvalidate(sessionID, s)
		}
		return nil, err
	}

	s.mu.Lock()
	if res.TxReset {
		s.hasUncommittedChanges = false
		s.pendingDMLCount = 0
	} else {
		switch stmt.Kind {
		case parser.KindDML, parser.KindPLSQL:
			s.hasUncommittedChanges = true
			s.pendingDMLCount++
		case parser.KindRead:
			if stmt.HasForUpdate {
				s.hasUncommittedChanges = true
			}
		case parser.KindTCL:
			if stmt.TCLAction == parser.TCLCommit || stmt.TCLAction == parser.TCLRollback {
				s.hasUncommittedChanges = false
				s.pendingDMLCount = 0
			}
			// SAVEPOINT and ROLLBACK TO SAVEPOINT intentionally preserve HasUncommittedChanges.
		case parser.KindDDL:
			if s.ddlAutoCommits {
				s.hasUncommittedChanges = false
				s.pendingDMLCount = 0
			} else {
				s.hasUncommittedChanges = true
				s.pendingDMLCount++
			}
		case parser.KindUnknown:
			if !res.IsResultSet && res.RowsAffected > 0 {
				s.hasUncommittedChanges = true
				s.pendingDMLCount++
			}
		}
	}
	resp := &ExecutionResponse{
		Result:                res,
		HasUncommittedChanges: s.hasUncommittedChanges,
		PendingDMLCount:       s.pendingDMLCount,
	}
	s.mu.Unlock()

	return resp, nil
}

// Commit explicitly commits the session's active transaction without holding s.mu during I/O.
func (m *Manager) Commit(ctx context.Context, sessionID string) error {
	s, err := m.getSession(sessionID)
	if err != nil {
		return err
	}
	opCtx, release, err := s.beginOperation(ctx, nil)
	if err != nil {
		return err
	}

	commitErr := s.conn.Commit(opCtx)
	if commitErr != nil {
		release()
		if errors.Is(commitErr, drivers.ErrCommitStateAmbiguous) {
			// Ambiguous commit: never clear HasUncommittedChanges; invalidate the session.
			m.removeAndInvalidate(sessionID, s)
		}
		return commitErr
	}

	s.mu.Lock()
	s.hasUncommittedChanges = false
	s.pendingDMLCount = 0
	s.mu.Unlock()
	release()
	return nil
}

// Rollback explicitly rolls back the session's active transaction without holding s.mu during I/O.
func (m *Manager) Rollback(ctx context.Context, sessionID string) error {
	s, err := m.getSession(sessionID)
	if err != nil {
		return err
	}
	opCtx, release, err := s.beginOperation(ctx, nil)
	if err != nil {
		return err
	}
	defer release()

	if err := s.conn.Rollback(opCtx); err != nil {
		return err
	}

	s.mu.Lock()
	s.hasUncommittedChanges = false
	s.pendingDMLCount = 0
	s.mu.Unlock()
	return nil
}

// Ping verifies that the underlying session connection is still alive (useful after VPN reconnects).
func (m *Manager) Ping(ctx context.Context, sessionID string) error {
	s, err := m.getSession(sessionID)
	if err != nil {
		return err
	}
	opCtx, release, err := s.beginOperation(ctx, nil)
	if err != nil {
		return err
	}
	defer release()

	return s.conn.Ping(opCtx)
}

// Cancel aborts a currently running operation in the session. Never blocks on I/O.
func (m *Manager) Cancel(sessionID string) error {
	s, err := m.getSession(sessionID)
	if err != nil {
		return err
	}
	s.mu.Lock()
	cancel := s.cancelRunning
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	return nil
}

// CloseSession safely cancels any running query, rolls back uncommitted changes, and closes the session.
func (m *Manager) CloseSession(sessionID string) error {
	m.mu.Lock()
	s, ok := m.sessions[sessionID]
	if ok {
		delete(m.sessions, sessionID)
	}
	m.mu.Unlock()
	if !ok {
		return ErrSessionNotFound
	}
	return s.safeClose()
}

// ListSessions returns snapshots of all open sessions. Never blocks on I/O.
func (m *Manager) ListSessions() []SessionInfo {
	m.mu.RLock()
	list := make([]*managedSession, 0, len(m.sessions))
	for _, s := range m.sessions {
		list = append(list, s)
	}
	m.mu.RUnlock()

	out := make([]SessionInfo, 0, len(list))
	for _, s := range list {
		s.mu.Lock()
		if !s.closed {
			out = append(out, s.info())
		}
		s.mu.Unlock()
	}
	return out
}

// Close shuts down the manager, preventing new sessions and rolling back/closing all active sessions.
func (m *Manager) Close() {
	m.stopOnce.Do(func() {
		close(m.stopCh)
	})
	m.mu.Lock()
	m.closed = true
	all := make([]*managedSession, 0, len(m.sessions))
	for id, s := range m.sessions {
		all = append(all, s)
		delete(m.sessions, id)
	}
	m.mu.Unlock()

	for _, s := range all {
		_ = s.safeClose()
	}
}

func (m *Manager) removeAndInvalidate(sessionID string, s *managedSession) {
	m.mu.Lock()
	if cur, ok := m.sessions[sessionID]; ok && cur == s {
		delete(m.sessions, sessionID)
	}
	m.mu.Unlock()
	_ = s.safeClose()
}

func (m *Manager) getSession(id string) (*managedSession, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.closed {
		return nil, ErrManagerClosed
	}
	s, ok := m.sessions[id]
	if !ok {
		return nil, ErrSessionNotFound
	}
	return s, nil
}

func (m *Manager) reapLoop(interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-m.stopCh:
			return
		case <-ticker.C:
			m.reapIdleSessions()
		}
	}
}

func (m *Manager) reapIdleSessions() {
	now := time.Now()
	var expired []*managedSession

	m.mu.Lock()
	for id, s := range m.sessions {
		s.mu.Lock()
		idle := now.Sub(s.lastActivity)
		canReap := !s.busy && !s.closed && idle >= m.idleTimeout
		if canReap {
			s.closed = true
			expired = append(expired, s)
			delete(m.sessions, id)
		}
		s.mu.Unlock()
	}
	m.mu.Unlock()

	for _, s := range expired {
		_ = s.conn.Close()
	}
}

// beginOperation acquires the non-blocking busy flag under s.mu (which is immediately released),
// ensuring s.mu is NEVER held during database I/O.
func (s *managedSession) beginOperation(ctx context.Context, preCheck func() error) (context.Context, func(), error) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil, nil, ErrSessionClosed
	}
	if s.busy {
		s.mu.Unlock()
		return nil, nil, ErrQueryAlreadyRunning
	}
	if preCheck != nil {
		if err := preCheck(); err != nil {
			s.mu.Unlock()
			return nil, nil, err
		}
	}

	opCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	s.busy = true
	s.cancelRunning = cancel
	s.opDone = done
	s.lastActivity = time.Now()
	s.mu.Unlock()

	var once sync.Once
	release := func() {
		once.Do(func() {
			cancel()
			s.mu.Lock()
			s.busy = false
			s.cancelRunning = nil
			s.opDone = nil
			s.lastActivity = time.Now()
			s.mu.Unlock()
			close(done)
		})
	}
	return opCtx, release, nil
}

func (s *managedSession) safeClose() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	cancel := s.cancelRunning
	done := s.opDone
	s.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if done != nil {
		select {
		case <-done:
		case <-time.After(closeBusyWaitTimeout):
		}
	}
	return s.conn.Close()
}

func (s *managedSession) info() SessionInfo {
	return SessionInfo{
		SessionID:             s.id,
		ConnectionID:          s.cfg.ID,
		ConnectionName:        s.cfg.Name,
		Dialect:               s.cfg.Dialect,
		Environment:           s.cfg.Environment,
		HasUncommittedChanges: s.hasUncommittedChanges,
		PendingDMLCount:       s.pendingDMLCount,
		Busy:                  s.busy,
		CreatedAt:             s.createdAt,
		LastActivity:          s.lastActivity,
	}
}

func (m *Manager) allocateUniqueSessionIDLocked() (string, error) {
	for attempt := 0; attempt < 5; attempt++ {
		id, err := newSessionID()
		if err != nil {
			return "", err
		}
		if _, exists := m.sessions[id]; !exists {
			return id, nil
		}
	}
	return "", errors.New("failed to allocate unique session id")
}

func newSessionID() (string, error) {
	b := make([]byte, 12)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("generate session id: %w", err)
	}
	return hex.EncodeToString(b), nil
}
