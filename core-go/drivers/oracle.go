package drivers

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	go_ora "github.com/sijms/go-ora/v2"
	"sqlpocket/core/parser"
)

const (
	maxOraclePage       = 100000
	maxOraclePageSize   = 1000
	maxOracleTimeoutSec = 300
	maxPrefetchRows     = 10000
	maxDBMSOutputLines  = 500
	maxDBMSOutputBytes  = 64 * 1024
)

var allowedOracleOptions = map[string]bool{
	"PREFETCH_ROWS":  true,
	"LANGUAGE":       true,
	"TERRITORY":      true,
	"CLIENT CHARSET": true,
}

// OracleDriver implements Driver using the pure-Go go-ora/v2 library (no Instant Client required).
type OracleDriver struct{}

func NewOracleDriver() *OracleDriver {
	return &OracleDriver{}
}

func (d *OracleDriver) Dialect() Dialect {
	return DialectOracle
}

func (d *OracleDriver) DDLAutoCommits() bool {
	return true
}

// BuildOracleURL constructs a validated go-ora connection string supporting Service Name, SID, and SSL/TCPS.
// It enforces a strict allowlist on cfg.Options and rejects dangerous parameters such as TRACE FILE or WALLET.
func BuildOracleURL(cfg ConnectionConfig) (string, error) {
	host := strings.TrimSpace(cfg.Host)
	if host == "" {
		return "", errors.New("oracle host is required")
	}
	if hasUnsafeHostChars(host) {
		return "", errors.New("oracle host contains invalid characters")
	}

	port := cfg.Port
	if port == 0 {
		port = 1521
	}
	if port < 1 || port > 65535 {
		return "", fmt.Errorf("oracle port out of range (1..65535): %d", port)
	}

	username := strings.TrimSpace(cfg.Username)
	if username == "" {
		return "", errors.New("oracle username is required")
	}
	if hasControlChars(username) {
		return "", errors.New("oracle username contains control characters")
	}

	if cfg.TimeoutSec < 0 || cfg.TimeoutSec > maxOracleTimeoutSec {
		return "", fmt.Errorf("oracle timeoutSec out of range (0..%d): %d", maxOracleTimeoutSec, cfg.TimeoutSec)
	}

	service := strings.TrimSpace(cfg.ServiceName)
	sid := strings.TrimSpace(cfg.SID)
	if service != "" && sid != "" {
		return "", errors.New("oracle serviceName and sid are mutually exclusive")
	}
	if service == "" && sid == "" {
		return "", errors.New("oracle serviceName or sid is required")
	}
	if hasUnsafeParamChars(service) || hasUnsafeParamChars(sid) {
		return "", errors.New("oracle serviceName or sid contains invalid characters")
	}

	urlOptions := map[string]string{}
	for rawKey, rawVal := range cfg.Options {
		if !isSafeOptionKey(rawKey) {
			return "", fmt.Errorf("oracle option key %q contains invalid characters", rawKey)
		}
		key := strings.ToUpper(strings.TrimSpace(rawKey))
		if !allowedOracleOptions[key] {
			return "", fmt.Errorf("oracle option %q is not allowed", rawKey)
		}
		val := strings.TrimSpace(rawVal)
		if val == "" || hasUnsafeOptionValue(val) {
			return "", fmt.Errorf("oracle option %q has invalid value", rawKey)
		}
		if key == "PREFETCH_ROWS" {
			n, err := strconv.Atoi(val)
			if err != nil || n < 1 || n > maxPrefetchRows {
				return "", fmt.Errorf("oracle PREFETCH_ROWS out of range (1..%d)", maxPrefetchRows)
			}
		}
		urlOptions[key] = val
	}

	// Explicit struct fields always take deterministic precedence.
	if cfg.SSL {
		urlOptions["SSL"] = "enable"
		urlOptions["SSL VERIFY"] = "true"
	}
	if cfg.TimeoutSec > 0 {
		urlOptions["CONNECTION TIMEOUT"] = strconv.Itoa(cfg.TimeoutSec)
	}
	if sid != "" {
		urlOptions["SID"] = sid
	}

	return go_ora.BuildUrl(host, port, service, username, cfg.Password.Value(), urlOptions), nil
}

func (d *OracleDriver) TestConnection(ctx context.Context, cfg ConnectionConfig) (time.Duration, error) {
	start := time.Now()
	dsn, err := BuildOracleURL(cfg)
	if err != nil {
		return 0, err
	}
	if cfg.TimeoutSec > 0 {
		if _, hasDeadline := ctx.Deadline(); !hasDeadline {
			var cancel context.CancelFunc
			ctx, cancel = context.WithTimeout(ctx, time.Duration(cfg.TimeoutSec)*time.Second)
			defer cancel()
		}
	}

	db, err := sql.Open("oracle", dsn)
	if err != nil {
		return 0, fmt.Errorf("oracle open: %w", sanitizeDriverErr(err, cfg.Password.Value(), dsn))
	}
	defer db.Close()

	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(0)

	if err := db.PingContext(ctx); err != nil {
		return time.Since(start), fmt.Errorf("oracle ping: %w", sanitizeDriverErr(err, cfg.Password.Value(), dsn))
	}
	return time.Since(start), nil
}

func (d *OracleDriver) OpenSession(ctx context.Context, cfg ConnectionConfig) (SessionConn, error) {
	dsn, err := BuildOracleURL(cfg)
	if err != nil {
		return nil, err
	}
	if cfg.TimeoutSec > 0 {
		if _, hasDeadline := ctx.Deadline(); !hasDeadline {
			var cancel context.CancelFunc
			ctx, cancel = context.WithTimeout(ctx, time.Duration(cfg.TimeoutSec)*time.Second)
			defer cancel()
		}
	}

	db, err := sql.Open("oracle", dsn)
	if err != nil {
		return nil, fmt.Errorf("oracle open: %w", sanitizeDriverErr(err, cfg.Password.Value(), dsn))
	}
	// Pin a single underlying connection for the stateful session.
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)

	conn, err := db.Conn(ctx)
	if err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("oracle acquire conn: %w", sanitizeDriverErr(err, cfg.Password.Value(), dsn))
	}
	if err := conn.PingContext(ctx); err != nil {
		_ = conn.Close()
		_ = db.Close()
		return nil, fmt.Errorf("oracle ping: %w", sanitizeDriverErr(err, cfg.Password.Value(), dsn))
	}

	return newOracleSessionConn(db, conn, true), nil
}

type oracleSessionConn struct {
	mu              sync.Mutex
	db              *sql.DB
	conn            *sql.Conn
	sessionCtx      context.Context
	sessionCancel   context.CancelFunc
	tx              *sql.Tx
	txCtx           context.Context
	txCancel        context.CancelFunc
	enableDBMSOut   bool
	dbmsOutputReady bool
	invalidated     bool
}

func newOracleSessionConn(db *sql.DB, conn *sql.Conn, enableDBMSOut bool) *oracleSessionConn {
	sCtx, sCancel := context.WithCancel(context.Background())
	return &oracleSessionConn{
		db:            db,
		conn:          conn,
		sessionCtx:    sCtx,
		sessionCancel: sCancel,
		enableDBMSOut: enableDBMSOut,
	}
}

// ensureTx opens a transaction whose lifetime is decoupled from individual statement contexts,
// preventing database/sql's tx.awaitDone() from rolling back when a statement's ctx is canceled.
func (s *oracleSessionConn) ensureTx(stmtCtx context.Context) (*sql.Tx, error) {
	if s.invalidated {
		return nil, errors.New("oracle session invalidated")
	}
	if stmtCtx != nil {
		if err := stmtCtx.Err(); err != nil {
			return nil, err
		}
	}
	if s.tx != nil {
		return s.tx, nil
	}
	txCtx, txCancel := context.WithCancel(s.sessionCtx)
	tx, err := s.conn.BeginTx(txCtx, nil)
	if err != nil {
		txCancel()
		return nil, fmt.Errorf("begin tx: %w", err)
	}
	s.tx = tx
	s.txCtx = txCtx
	s.txCancel = txCancel
	return s.tx, nil
}

func (s *oracleSessionConn) Execute(ctx context.Context, sqlText string, page, pageSize int) (*QueryResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.invalidated {
		return nil, errors.New("oracle session invalidated")
	}
	if page <= 0 {
		page = 1
	}
	if page > maxOraclePage {
		return nil, fmt.Errorf("page out of range (1..%d): %d", maxOraclePage, page)
	}
	if pageSize <= 0 {
		pageSize = 50
	}
	if pageSize > maxOraclePageSize {
		pageSize = maxOraclePageSize
	}

	trimmed := strings.TrimSpace(sqlText)
	if trimmed == "" {
		return nil, errors.New("empty SQL statement")
	}

	// Parse BEFORE checking StandaloneTCLAction so leading SQL*Plus directives (e.g. SET DEFINE OFF)
	// or trailing '/' are stripped first, and multi-statement calls directly to the driver are rejected.
	report := parser.InspectFile([]byte(trimmed), "inline.sql")
	if len(report.Statements) > 1 {
		return nil, errors.New("multiple SQL statements are not allowed in a single Execute call")
	}

	stmtSQL := trimmed
	isPLSQL := false
	isDDL := false
	if len(report.Statements) == 1 {
		stmtSQL = report.Statements[0].SQL
		isPLSQL = report.Statements[0].IsPLSQL || report.Statements[0].Kind == parser.KindPLSQL
		isDDL = report.Statements[0].Kind == parser.KindDDL
	}

	// Handle explicit COMMIT / ROLLBACK statements cleanly inside our managed transaction.
	if tclAction, ok := parser.StandaloneTCLAction(stmtSQL); ok {
		start := time.Now()
		if tclAction == "COMMIT" {
			if err := s.commitLocked(ctx); err != nil {
				return nil, err
			}
			return &QueryResult{
				ElapsedMs: time.Since(start).Milliseconds(),
				Message:   "Commit complete.",
				TxReset:   true,
			}, nil
		}
		if err := s.rollbackLocked(ctx); err != nil {
			return nil, err
		}
		return &QueryResult{
			ElapsedMs: time.Since(start).Milliseconds(),
			Message:   "Rollback complete.",
			TxReset:   true,
		}, nil
	}

	cleaned := parser.CleanStatementForExecution(stmtSQL, isPLSQL)
	if cleaned == "" {
		return nil, errors.New("empty SQL statement")
	}

	tx, err := s.ensureTx(ctx)
	if err != nil {
		return nil, err
	}

	start := time.Now()
	if !isPLSQL && parser.LooksLikeQuery(cleaned) {
		rows, err := tx.QueryContext(ctx, cleaned)
		if err != nil {
			return nil, err
		}
		defer rows.Close()

		colTypes, err := rows.ColumnTypes()
		if err != nil {
			return nil, err
		}
		cols := make([]ColumnMeta, len(colTypes))
		for i, ct := range colTypes {
			cols[i] = ColumnMeta{
				Name: ct.Name(),
				Type: ct.DatabaseTypeName(),
			}
		}

		skip := int64(page-1) * int64(pageSize)
		outRows := make([][]any, 0, pageSize)
		hasMore := false
		var rowIdx int64

		rawVals := make([]any, len(cols))
		valPtrs := make([]any, len(cols))
		for i := range rawVals {
			valPtrs[i] = &rawVals[i]
		}

		for rows.Next() {
			if rowIdx < skip {
				rowIdx++
				continue
			}
			if len(outRows) >= pageSize {
				hasMore = true
				break
			}
			if err := rows.Scan(valPtrs...); err != nil {
				return nil, err
			}
			rowCopy := make([]any, len(cols))
			for i, v := range rawVals {
				rowCopy[i] = normalizeCell(v, cols[i].Type)
			}
			outRows = append(outRows, rowCopy)
			rowIdx++
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}

		return &QueryResult{
			Columns:     cols,
			Rows:        outRows,
			HasMore:     hasMore,
			Page:        page,
			PageSize:    pageSize,
			ElapsedMs:   time.Since(start).Milliseconds(),
			IsResultSet: true,
		}, nil
	}

	if isPLSQL && s.enableDBMSOut && !s.dbmsOutputReady {
		if _, enableErr := tx.ExecContext(ctx, "BEGIN DBMS_OUTPUT.ENABLE(1000000); END;"); enableErr == nil {
			s.dbmsOutputReady = true
		}
	}

	res, err := tx.ExecContext(ctx, cleaned)
	if err != nil {
		// Never overwrite the original PL/SQL or SQL execution error.
		return nil, err
	}
	affected, _ := res.RowsAffected()

	var dbmsOut string
	var dbmsTrunc bool
	if isPLSQL && s.enableDBMSOut && s.dbmsOutputReady {
		dbmsOut, dbmsTrunc = s.drainDBMSOutputLocked(ctx, tx)
	}

	txReset := false
	if isDDL {
		// Oracle performs an implicit COMMIT on DDL; use a dedicated short internal timeout
		// so an already-expired query ctx never leaves *sql.Tx open and out of sync.
		ddlResetCtx, ddlCancel := context.WithTimeout(context.Background(), 5*time.Second)
		if commitErr := s.commitLocked(ddlResetCtx); commitErr == nil {
			txReset = true
		}
		ddlCancel()
	}

	return &QueryResult{
		RowsAffected:        affected,
		ElapsedMs:           time.Since(start).Milliseconds(),
		DBMSOutput:          dbmsOut,
		DBMSOutputTruncated: dbmsTrunc,
		Message:             fmt.Sprintf("%d row(s) affected.", affected),
		IsResultSet:         false,
		TxReset:             txReset,
	}, nil
}

const dbmsOutputBatchPLSQL = `DECLARE
  v_line      VARCHAR2(32767);
  v_status    INTEGER;
  v_clob      CLOB;
  v_bytes     INTEGER := 0;
  v_line_len  INTEGER := 0;
  v_sep_len   INTEGER := 0;
  v_count     INTEGER := 0;
  v_trunc     INTEGER := 0;
  v_max_lines INTEGER := :1;
  v_max_bytes INTEGER := :2;
BEGIN
  DBMS_LOB.CREATETEMPORARY(v_clob, TRUE, DBMS_LOB.CALL);
  WHILE v_count < v_max_lines LOOP
    DBMS_OUTPUT.GET_LINE(v_line, v_status);
    EXIT WHEN v_status <> 0;
    v_line_len := NVL(LENGTHB(v_line), 0);
    IF v_count > 0 THEN
      v_sep_len := 1;
    ELSE
      v_sep_len := 0;
    END IF;
    IF v_bytes + v_sep_len + v_line_len > v_max_bytes THEN
      v_trunc := 1;
      EXIT;
    END IF;
    IF v_count > 0 THEN
      DBMS_LOB.WRITEAPPEND(v_clob, 1, CHR(10));
    END IF;
    IF v_line IS NOT NULL THEN
      DBMS_LOB.WRITEAPPEND(v_clob, LENGTH(v_line), v_line);
    END IF;
    v_bytes := v_bytes + v_sep_len + v_line_len;
    v_count := v_count + 1;
  END LOOP;
  IF v_trunc = 0 AND v_count >= v_max_lines THEN
    DBMS_OUTPUT.GET_LINE(v_line, v_status);
    IF v_status = 0 THEN
      v_trunc := 1;
    END IF;
  END IF;
  :3 := v_clob;
  :4 := v_trunc;
END;`

func (s *oracleSessionConn) drainDBMSOutputLocked(ctx context.Context, tx *sql.Tx) (string, bool) {
	if ctx != nil && ctx.Err() != nil {
		return "", false
	}
	var outClob go_ora.Clob
	var truncFlag int64
	_, err := tx.ExecContext(ctx,
		dbmsOutputBatchPLSQL,
		maxDBMSOutputLines,
		maxDBMSOutputBytes,
		go_ora.Out{Dest: &outClob},
		go_ora.Out{Dest: &truncFlag},
	)
	if err != nil {
		return "", false
	}
	return outClob.String, truncFlag != 0
}

func (s *oracleSessionConn) commitLocked(ctx context.Context) error {
	if s.tx == nil {
		return nil
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return err
		}
	}

	tx := s.tx
	txCancel := s.txCancel

	done := make(chan struct{})
	var canceledDuringOp atomic.Bool
	var wg sync.WaitGroup
	if ctx != nil && ctx.Done() != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			select {
			case <-done:
			case <-ctx.Done():
				canceledDuringOp.Store(true)
				if txCancel != nil {
					txCancel()
				}
			}
		}()
	}

	err := tx.Commit()
	close(done)
	wg.Wait()

	// Always cancel txCtx ONLY AFTER tx.Commit() has returned.
	if txCancel != nil {
		txCancel()
	}
	s.tx = nil
	s.txCtx = nil
	s.txCancel = nil

	// Only treat Commit as ambiguous when tx.Commit() actually returned an error;
	// if err == nil, Oracle confirmed the commit even if ctx canceled concurrently.
	if err != nil && (canceledDuringOp.Load() || (ctx != nil && ctx.Err() != nil)) {
		s.invalidated = true
		s.closeResourcesLocked()
		return fmt.Errorf("%w: %v", ErrCommitStateAmbiguous, err)
	}
	return err
}

func (s *oracleSessionConn) rollbackLocked(ctx context.Context) error {
	if s.tx == nil {
		return nil
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return err
		}
	}

	tx := s.tx
	txCancel := s.txCancel

	done := make(chan struct{})
	var wg sync.WaitGroup
	if ctx != nil && ctx.Done() != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			select {
			case <-done:
			case <-ctx.Done():
				if txCancel != nil {
					txCancel()
				}
			}
		}()
	}

	err := tx.Rollback()
	close(done)
	wg.Wait()

	// Always cancel txCtx ONLY AFTER tx.Rollback() has returned.
	if txCancel != nil {
		txCancel()
	}
	s.tx = nil
	s.txCtx = nil
	s.txCancel = nil
	return err
}

func (s *oracleSessionConn) Commit(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.invalidated {
		return errors.New("oracle session invalidated")
	}
	return s.commitLocked(ctx)
}

func (s *oracleSessionConn) Rollback(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.invalidated {
		return nil
	}
	return s.rollbackLocked(ctx)
}

func (s *oracleSessionConn) Ping(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.invalidated || s.conn == nil {
		return errors.New("oracle session closed")
	}
	return s.conn.PingContext(ctx)
}

func (s *oracleSessionConn) Close() error {
	// Fast path: if no operation holds s.mu, perform a graceful rollback BEFORE canceling sessionCtx.
	if s.mu.TryLock() {
		defer s.mu.Unlock()
		if !s.invalidated {
			rbCtx, rbCancel := context.WithTimeout(context.Background(), 2*time.Second)
			_ = s.rollbackLocked(rbCtx)
			rbCancel()
		}
		s.invalidated = true
		return s.closeResourcesLocked()
	}

	// Slow/stuck path: an operation is currently holding s.mu; cancel sessionCtx first so any
	// blocked driver call unblocks before we acquire s.mu and release resources.
	if s.sessionCancel != nil {
		s.sessionCancel()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.invalidated = true
	return s.closeResourcesLocked()
}

func (s *oracleSessionConn) closeResourcesLocked() error {
	if s.sessionCancel != nil {
		s.sessionCancel()
	}
	var errs []error
	if s.conn != nil {
		if err := s.conn.Close(); err != nil && !errors.Is(err, sql.ErrConnDone) {
			errs = append(errs, err)
		}
		s.conn = nil
	}
	if s.db != nil {
		if err := s.db.Close(); err != nil {
			errs = append(errs, err)
		}
		s.db = nil
	}
	return errors.Join(errs...)
}

func normalizeCell(v any, dbType string) any {
	switch val := v.(type) {
	case nil:
		return nil
	case []byte:
		upperType := strings.ToUpper(dbType)
		if strings.Contains(upperType, "RAW") {
			return "0x" + strings.ToUpper(hex.EncodeToString(val))
		}
		if strings.Contains(upperType, "BLOB") || strings.Contains(upperType, "BFILE") || !utf8.Valid(val) {
			return "base64:" + base64.StdEncoding.EncodeToString(val)
		}
		return string(val)
	case time.Time:
		return val.Format(time.RFC3339Nano)
	default:
		return val
	}
}

func isSafeOptionKey(k string) bool {
	trimmed := strings.TrimSpace(k)
	if trimmed == "" {
		return false
	}
	for i := 0; i < len(trimmed); i++ {
		c := trimmed[i]
		ok := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' || c == ' '
		if !ok {
			return false
		}
	}
	return true
}

func hasUnsafeHostChars(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c <= ' ' || c == '@' || c == '?' || c == '#' || c == '/' || c == '\\' || c == 0x7F {
			return true
		}
	}
	return false
}

func hasUnsafeParamChars(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c < ' ' || c == '?' || c == '#' || c == '&' || c == '=' || c == 0x7F {
			return true
		}
	}
	return false
}

func hasUnsafeOptionValue(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		// Reject commas because go_ora.BuildUrl splits option values on ','.
		if c < ' ' || c == ',' || c == '&' || c == '=' || c == '?' || c == '#' || c == 0x7F {
			return true
		}
	}
	return false
}

func hasControlChars(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < ' ' || s[i] == 0x7F {
			return true
		}
	}
	return false
}

func sanitizeDriverErr(err error, password, dsn string) error {
	if err == nil {
		return nil
	}
	msg := err.Error()
	changed := false
	if dsn != "" && strings.Contains(msg, dsn) {
		msg = strings.ReplaceAll(msg, dsn, "[REDACTED_DSN]")
		changed = true
	}
	if password != "" && strings.Contains(msg, password) {
		msg = strings.ReplaceAll(msg, password, "[REDACTED]")
		changed = true
	}
	if !changed {
		return err
	}
	return errors.New(msg)
}
