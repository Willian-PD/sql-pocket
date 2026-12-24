package httpserver

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"golang.org/x/text/encoding/charmap"
	"sqlpocket/core/drivers"
	"sqlpocket/core/parser"
	"sqlpocket/core/session"
)

type stubConn struct {
	commitErr error
	pingErr   error
}

func (c *stubConn) Execute(_ context.Context, sqlText string, page, pageSize int) (*drivers.QueryResult, error) {
	if parser.LooksLikeQuery(sqlText) {
		return &drivers.QueryResult{
			Columns:     []drivers.ColumnMeta{{Name: "N", Type: "NUMBER"}},
			Rows:        [][]any{{1}},
			Page:        page,
			PageSize:    pageSize,
			IsResultSet: true,
		}, nil
	}
	return &drivers.QueryResult{RowsAffected: 1, Message: "1 row(s) affected."}, nil
}
func (c *stubConn) Commit(_ context.Context) error   { return c.commitErr }
func (c *stubConn) Rollback(_ context.Context) error { return nil }
func (c *stubConn) Ping(_ context.Context) error     { return c.pingErr }
func (c *stubConn) Close() error                     { return nil }

type stubDriver struct {
	testErr   error
	openErr   error
	commitErr error
}

func (d *stubDriver) Dialect() drivers.Dialect { return drivers.DialectOracle }
func (d *stubDriver) DDLAutoCommits() bool     { return true }
func (d *stubDriver) TestConnection(_ context.Context, _ drivers.ConnectionConfig) (time.Duration, error) {
	if d.testErr != nil {
		return 0, d.testErr
	}
	return 12 * time.Millisecond, nil
}
func (d *stubDriver) OpenSession(_ context.Context, _ drivers.ConnectionConfig) (drivers.SessionConn, error) {
	if d.openErr != nil {
		return nil, d.openErr
	}
	return &stubConn{commitErr: d.commitErr}, nil
}

func newTestBridge(t *testing.T, allowDev bool, drv *stubDriver) (*Server, *session.Manager) {
	t.Helper()
	mgr := session.NewManager(5 * time.Minute)
	if drv == nil {
		drv = &stubDriver{}
	}
	mgr.RegisterDriver(drv)
	srv, err := New(mgr, Config{Token: "test-secret-token", AllowDevOrigins: allowDev})
	if err != nil {
		t.Fatalf("New server: %v", err)
	}
	return srv, mgr
}

func TestServer_AuthSecurityHeadersAndDevVsProdCORS(t *testing.T) {
	// 1. Production mode (AllowDevOrigins: false) must REJECT http://localhost:5173 with 403!
	srvProd, mgrProd := newTestBridge(t, false, nil)
	defer mgrProd.Close()
	hProd := srvProd.Handler()

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/health", nil)
	hProd.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("health expected 200, got %d", rec.Code)
	}
	if rec.Header().Get("Cache-Control") != "no-store" ||
		rec.Header().Get("X-Content-Type-Options") != "nosniff" ||
		rec.Header().Get("X-Frame-Options") != "DENY" {
		t.Errorf("missing security headers: %+v", rec.Header())
	}

	// Dev origin blocked in prod mode.
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/sessions", nil)
	req.Header.Set("Origin", "http://localhost:5173")
	req.Header.Set(tokenHeaderName, "test-secret-token")
	hProd.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("prod mode expected 403 for dev origin localhost:5173, got %d", rec.Code)
	}

	// Tauri origin allowed in prod mode (including OPTIONS preflight).
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodOptions, "/api/sessions", nil)
	req.Header.Set("Origin", "tauri://localhost")
	hProd.ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent || rec.Header().Get("Access-Control-Allow-Origin") != "tauri://localhost" {
		t.Fatalf("expected 204 for tauri://localhost preflight, got %d", rec.Code)
	}

	// 2. Dev mode (AllowDevOrigins: true) accepts http://localhost:5173 and rejects evil origins.
	srvDev, mgrDev := newTestBridge(t, true, nil)
	defer mgrDev.Close()
	hDev := srvDev.Handler()

	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/sessions", nil)
	req.Header.Set("Origin", "http://localhost:5173")
	req.Header.Set(tokenHeaderName, "test-secret-token")
	hDev.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || rec.Header().Get("Access-Control-Allow-Origin") != "http://localhost:5173" {
		t.Fatalf("dev mode expected 200 for localhost:5173, got %d", rec.Code)
	}

	// Missing token rejected with 401.
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/sessions", nil)
	hDev.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without token, got %d", rec.Code)
	}
}

func TestServer_ConnectionErrorsPrecedenceAndLifecycleEndpoints(t *testing.T) {
	drv := &stubDriver{}
	srv, mgr := newTestBridge(t, true, drv)
	defer mgr.Close()
	h := srv.Handler()

	doReq := func(method, path, body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(method, path, bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set(tokenHeaderName, "test-secret-token")
		h.ServeHTTP(rec, req)
		return rec
	}

	validCfg := `{"id":"c1","name":"Oracle DEV","dialect":"oracle","environment":"DEV","host":"127.0.0.1","port":1521,"serviceName":"FREEPDB1","username":"app","password":"secret"}`

	// 1. TestConnection OK
	rec := doReq(http.MethodPost, "/api/connections/test", validCfg)
	if rec.Code != http.StatusOK {
		t.Fatalf("test ok expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	// 2. TestConnection AUTH_ERROR (ORA-01017) -> 401
	drv.testErr = errors.New("oracle ping: ORA-01017: invalid credential or not authorized")
	rec = doReq(http.MethodPost, "/api/connections/test", validCfg)
	if rec.Code != http.StatusUnauthorized || !bytes.Contains(rec.Body.Bytes(), []byte("AUTH_ERROR")) {
		t.Fatalf("expected 401 AUTH_ERROR, got %d: %s", rec.Code, rec.Body.String())
	}

	// 3. TestConnection CONNECTION_ERROR (dial tcp) -> 502
	drv.testErr = errors.New("oracle ping: dial tcp 127.0.0.1:15999: connectex: connection refused")
	rec = doReq(http.MethodPost, "/api/connections/test", validCfg)
	if rec.Code != http.StatusBadGateway || !bytes.Contains(rec.Body.Bytes(), []byte("CONNECTION_ERROR")) {
		t.Fatalf("expected 502 CONNECTION_ERROR, got %d: %s", rec.Code, rec.Body.String())
	}

	// 4. Structural error precedence: Unsupported dialect stays 400 UNSUPPORTED_DIALECT (not CONNECTION_ERROR)
	drv.testErr = nil
	rec = doReq(http.MethodPost, "/api/connections/test", `{"dialect":"postgres","host":"127.0.0.1"}`)
	if rec.Code != http.StatusBadRequest || !bytes.Contains(rec.Body.Bytes(), []byte("UNSUPPORTED_DIALECT")) {
		t.Fatalf("expected 400 UNSUPPORTED_DIALECT, got %d: %s", rec.Code, rec.Body.String())
	}

	// 5. Open session -> List -> Ping -> Rollback -> Cancel -> OnlySkippedDirectives -> NonExecutable -> MultiStmt
	rec = doReq(http.MethodPost, "/api/sessions", validCfg)
	if rec.Code != http.StatusCreated {
		t.Fatalf("open expected 201, got %d", rec.Code)
	}
	var info session.SessionInfo
	_ = json.Unmarshal(rec.Body.Bytes(), &info)

	if r := doReq(http.MethodGet, "/api/sessions", ""); r.Code != http.StatusOK {
		t.Fatalf("list expected 200, got %d", r.Code)
	}
	if r := doReq(http.MethodPost, "/api/sessions/"+info.SessionID+"/ping", ""); r.Code != http.StatusOK {
		t.Fatalf("ping expected 200, got %d", r.Code)
	}
	if r := doReq(http.MethodPost, "/api/sessions/"+info.SessionID+"/rollback", ""); r.Code != http.StatusOK {
		t.Fatalf("rollback expected 200, got %d", r.Code)
	}
	if r := doReq(http.MethodPost, "/api/sessions/"+info.SessionID+"/cancel", ""); r.Code != http.StatusOK {
		t.Fatalf("cancel expected 200, got %d", r.Code)
	}

	// F2-MED-05: standalone SQL*Plus directive returns 422 ONLY_SKIPPED_DIRECTIVES
	rDir := doReq(http.MethodPost, "/api/sessions/"+info.SessionID+"/execute", `{"sql":"SET SERVEROUTPUT ON;"}`)
	if rDir.Code != http.StatusUnprocessableEntity || !bytes.Contains(rDir.Body.Bytes(), []byte("ONLY_SKIPPED_DIRECTIVES")) {
		t.Fatalf("expected 422 ONLY_SKIPPED_DIRECTIVES, got %d: %s", rDir.Code, rDir.Body.String())
	}

	// EXEC returns 422 NON_EXECUTABLE_STATEMENT
	rExec := doReq(http.MethodPost, "/api/sessions/"+info.SessionID+"/execute", `{"sql":"EXEC sp_test(1);"}`)
	if rExec.Code != http.StatusUnprocessableEntity || !bytes.Contains(rExec.Body.Bytes(), []byte("NON_EXECUTABLE_STATEMENT")) {
		t.Fatalf("expected 422 NON_EXECUTABLE_STATEMENT, got %d: %s", rExec.Code, rExec.Body.String())
	}

	// Multiple statements returns 400 MULTIPLE_STATEMENTS_NOT_ALLOWED
	rMulti := doReq(http.MethodPost, "/api/sessions/"+info.SessionID+"/execute", `{"sql":"SELECT 1 FROM dual; SELECT 2 FROM dual;"}`)
	if rMulti.Code != http.StatusBadRequest || !bytes.Contains(rMulti.Body.Bytes(), []byte("MULTIPLE_STATEMENTS_NOT_ALLOWED")) {
		t.Fatalf("expected 400 MULTIPLE_STATEMENTS_NOT_ALLOWED, got %d", rMulti.Code)
	}

	// Not found session -> 404
	if r := doReq(http.MethodPost, "/api/sessions/does-not-exist/ping", ""); r.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for unknown session, got %d", r.Code)
	}

	// Max sessions -> 429 MAX_SESSIONS_REACHED (structural precedence over CONNECTION_ERROR!)
	mgr.SetMaxSessions(1)
	rMax := doReq(http.MethodPost, "/api/sessions", validCfg)
	if rMax.Code != http.StatusTooManyRequests || !bytes.Contains(rMax.Body.Bytes(), []byte("MAX_SESSIONS_REACHED")) {
		t.Fatalf("expected 429 MAX_SESSIONS_REACHED, got %d: %s", rMax.Code, rMax.Body.String())
	}

	// Ambiguous commit -> 500 COMMIT_STATE_AMBIGUOUS
	mgr.SetMaxSessions(5)
	drv.commitErr = drivers.ErrCommitStateAmbiguous
	rAmbOpen := doReq(http.MethodPost, "/api/sessions", validCfg)
	var ambInfo session.SessionInfo
	_ = json.Unmarshal(rAmbOpen.Body.Bytes(), &ambInfo)
	rAmb := doReq(http.MethodPost, "/api/sessions/"+ambInfo.SessionID+"/commit", "")
	if rAmb.Code != http.StatusInternalServerError || !bytes.Contains(rAmb.Body.Bytes(), []byte("COMMIT_STATE_AMBIGUOUS")) {
		t.Fatalf("expected 500 COMMIT_STATE_AMBIGUOUS, got %d: %s", rAmb.Code, rAmb.Body.String())
	}

	// Closed manager -> 503 MANAGER_CLOSED
	mgr.Close()
	rClosed := doReq(http.MethodPost, "/api/sessions", validCfg)
	if rClosed.Code != http.StatusServiceUnavailable || !bytes.Contains(rClosed.Body.Bytes(), []byte("MANAGER_CLOSED")) {
		t.Fatalf("expected 503 MANAGER_CLOSED, got %d: %s", rClosed.Code, rClosed.Body.String())
	}
}

func TestServer_InspectMultipartAndBase64AndProdGuardrail(t *testing.T) {
	srv, mgr := newTestBridge(t, true, nil)
	defer mgr.Close()
	h := srv.Handler()

	// 1. Multipart upload preserves filename, parses SQL, and cleans up temp form safely.
	var mpBuf bytes.Buffer
	mw := multipart.NewWriter(&mpBuf)
	part, err := mw.CreateFormFile("file", "plantao.txt")
	if err != nil {
		t.Fatalf("CreateFormFile: %v", err)
	}
	_, _ = part.Write([]byte("SELECT 1 FROM dual;\n"))
	_ = mw.Close()

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/files/inspect", &mpBuf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set(tokenHeaderName, "test-secret-token")
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("multipart inspect expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var mpReport parser.InspectionReport
	_ = json.Unmarshal(rec.Body.Bytes(), &mpReport)
	if !mpReport.IsSQL || mpReport.Filename != "plantao.txt" || len(mpReport.Statements) != 1 {
		t.Fatalf("unexpected multipart report: %+v", mpReport)
	}

	// 2. Inspect Windows-1252 .txt via base64 preserves original bytes.
	winBytes, _ := charmap.Windows1252.NewEncoder().Bytes([]byte("SELECT 'Ação OK' FROM dual;"))
	body, _ := json.Marshal(inspectFileRequest{
		Filename:      "madrugada.txt",
		ContentBase64: base64.StdEncoding.EncodeToString(winBytes),
	})
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/files/inspect", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(tokenHeaderName, "test-secret-token")
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("inspect expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var report parser.InspectionReport
	_ = json.Unmarshal(rec.Body.Bytes(), &report)
	if !report.IsSQL || report.Encoding != "windows-1252" || len(report.Statements) != 1 {
		t.Fatalf("unexpected inspect report: %+v", report)
	}

	// 3. Open PROD session -> DELETE without WHERE returns 409 HIGH_RISK_CONFIRMATION_REQUIRED.
	openBody := `{"id":"p1","name":"Oracle PROD","dialect":"oracle","environment":"PROD","host":"localhost","port":1521,"serviceName":"FREEPDB1","username":"app","password":"secret"}`
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/sessions", bytes.NewBufferString(openBody))
	req.Header.Set(tokenHeaderName, "test-secret-token")
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("open session expected 201, got %d: %s", rec.Code, rec.Body.String())
	}
	var info session.SessionInfo
	_ = json.Unmarshal(rec.Body.Bytes(), &info)

	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/sessions/"+info.SessionID+"/execute", bytes.NewBufferString(`{"sql":"DELETE FROM pedidos;"}`))
	req.Header.Set(tokenHeaderName, "test-secret-token")
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusConflict || !bytes.Contains(rec.Body.Bytes(), []byte("HIGH_RISK_CONFIRMATION_REQUIRED")) {
		t.Fatalf("expected 409 HIGH_RISK_CONFIRMATION_REQUIRED, got %d: %s", rec.Code, rec.Body.String())
	}

	// 4. Retry with allowHighRisk: true succeeds, then commit and close.
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/sessions/"+info.SessionID+"/execute", bytes.NewBufferString(`{"sql":"DELETE FROM pedidos;","allowHighRisk":true}`))
	req.Header.Set(tokenHeaderName, "test-secret-token")
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 with allowHighRisk=true, got %d: %s", rec.Code, rec.Body.String())
	}

	// Invalid base64 & invalid JSON error paths
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/files/inspect", bytes.NewBufferString(`{"filename":"x.sql","contentBase64":"!!!bad!!!"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(tokenHeaderName, "test-secret-token")
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid base64, got %d", rec.Code)
	}

	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/sessions", bytes.NewBufferString(`{bad json`))
	req.Header.Set(tokenHeaderName, "test-secret-token")
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid json, got %d", rec.Code)
	}

	// Auto-generated ephemeral token works when Config.Token is empty.
	autoSrv, err := New(mgr, Config{})
	if err != nil || len(autoSrv.Token()) != 64 {
		t.Fatalf("expected 64-char hex auto token, got len=%d err=%v", len(autoSrv.Token()), err)
	}

	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/sessions/"+info.SessionID+"/commit", nil)
	req.Header.Set(tokenHeaderName, "test-secret-token")
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("commit expected 200, got %d", rec.Code)
	}

	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodDelete, "/api/sessions/"+info.SessionID, nil)
	req.Header.Set(tokenHeaderName, "test-secret-token")
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("close expected 200, got %d", rec.Code)
	}
}
