package httpserver

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"sqlpocket/core/drivers"
	"sqlpocket/core/parser"
	"sqlpocket/core/session"
)

const (
	maxJSONBodyBytes    = 2 * 1024 * 1024 // 2 MiB for standard JSON API calls
	maxInspectBodyBytes = parser.DefaultMaxInspectBytes + 64*1024
	tokenHeaderName     = "X-SQLPocket-Token"
)

var defaultProdOrigins = map[string]bool{
	"tauri://localhost":       true,
	"http://tauri.localhost":  true,
	"https://tauri.localhost": true,
}

var devOrigins = map[string]bool{
	"http://localhost:5173": true,
	"http://127.0.0.1:5173": true,
	"http://localhost:4173": true,
	"http://127.0.0.1:4173": true,
}

// Config configures the local IPC HTTP bridge.
type Config struct {
	Token           string
	AllowDevOrigins bool
	AllowedOrigins  []string
}

// Server wraps a session.Manager behind a local-only authenticated JSON HTTP API.
type Server struct {
	mgr            *session.Manager
	token          string
	allowedOrigins map[string]bool
	mux            *http.ServeMux
}

// GenerateToken creates a cryptographically random 256-bit hex token.
func GenerateToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("generate token: %w", err)
	}
	return hex.EncodeToString(b), nil
}

// New creates a configured local HTTP bridge server.
func New(mgr *session.Manager, cfg Config) (*Server, error) {
	if mgr == nil {
		return nil, errors.New("session manager is required")
	}
	tok := strings.TrimSpace(cfg.Token)
	if tok == "" {
		var err error
		tok, err = GenerateToken()
		if err != nil {
			return nil, err
		}
	}
	origins := make(map[string]bool, len(defaultProdOrigins)+len(devOrigins)+len(cfg.AllowedOrigins))
	for k, v := range defaultProdOrigins {
		origins[k] = v
	}
	if cfg.AllowDevOrigins {
		for k, v := range devOrigins {
			origins[k] = v
		}
	}
	for _, o := range cfg.AllowedOrigins {
		if trimmed := strings.TrimSpace(o); trimmed != "" {
			origins[trimmed] = true
		}
	}

	s := &Server{
		mgr:            mgr,
		token:          tok,
		allowedOrigins: origins,
		mux:            http.NewServeMux(),
	}
	s.registerRoutes()
	return s, nil
}

// Token returns the active authentication token required in X-SQLPocket-Token.
func (s *Server) Token() string {
	return s.token
}

// Handler returns the root http.Handler with security headers, strict CORS, and auth middleware.
func (s *Server) Handler() http.Handler {
	return s.securityHeadersMiddleware(s.corsMiddleware(s.authMiddleware(s.mux)))
}

func (s *Server) registerRoutes() {
	s.mux.HandleFunc("GET /api/health", s.handleHealth)
	s.mux.HandleFunc("POST /api/connections/test", s.handleTestConnection)
	s.mux.HandleFunc("POST /api/files/inspect", s.handleInspectFile)
	s.mux.HandleFunc("GET /api/sessions", s.handleListSessions)
	s.mux.HandleFunc("POST /api/sessions", s.handleOpenSession)
	s.mux.HandleFunc("DELETE /api/sessions/{id}", s.handleCloseSession)
	s.mux.HandleFunc("POST /api/sessions/{id}/ping", s.handlePingSession)
	s.mux.HandleFunc("POST /api/sessions/{id}/execute", s.handleExecute)
	s.mux.HandleFunc("POST /api/sessions/{id}/commit", s.handleCommit)
	s.mux.HandleFunc("POST /api/sessions/{id}/rollback", s.handleRollback)
	s.mux.HandleFunc("POST /api/sessions/{id}/cancel", s.handleCancel)
}

func (s *Server) securityHeadersMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Pragma", "no-cache")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		next.ServeHTTP(w, r)
	})
}

func (s *Server) corsMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := r.Header.Get("Origin")
		if origin != "" {
			if !s.allowedOrigins[origin] {
				writeError(w, http.StatusForbidden, "ORIGIN_NOT_ALLOWED", "origin not allowed", nil)
				return
			}
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Set("Vary", "Origin")
			w.Header().Set("Access-Control-Allow-Headers", "Content-Type, "+tokenHeaderName)
			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, DELETE, OPTIONS")
		}
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) authMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/health" && r.Method == http.MethodGet {
			next.ServeHTTP(w, r)
			return
		}
		provided := r.Header.Get(tokenHeaderName)
		if subtle.ConstantTimeCompare([]byte(provided), []byte(s.token)) != 1 {
			writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "invalid or missing auth token", nil)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) handleHealth(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"status":   "ok",
		"dialects": []drivers.Dialect{drivers.DialectOracle},
		"time":     time.Now().UTC().Format(time.RFC3339),
	})
}

func (s *Server) handleTestConnection(w http.ResponseWriter, r *http.Request) {
	var cfg drivers.ConnectionConfig
	if err := decodeJSON(w, r, &cfg, maxJSONBodyBytes); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_JSON", err.Error(), nil)
		return
	}
	latency, err := s.mgr.TestConnection(r.Context(), cfg)
	if err != nil {
		writeConnectionError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":        true,
		"latencyMs": latency.Milliseconds(),
	})
}

func (s *Server) handleOpenSession(w http.ResponseWriter, r *http.Request) {
	var cfg drivers.ConnectionConfig
	if err := decodeJSON(w, r, &cfg, maxJSONBodyBytes); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_JSON", err.Error(), nil)
		return
	}
	info, err := s.mgr.OpenSession(r.Context(), cfg)
	if err != nil {
		writeConnectionError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, info)
}

func (s *Server) handleListSessions(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"sessions": s.mgr.ListSessions(),
	})
}

func (s *Server) handleCloseSession(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := s.mgr.CloseSession(id); err != nil {
		writeMappedError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handlePingSession(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := s.mgr.Ping(r.Context(), id); err != nil {
		writeMappedError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

type executeRequest struct {
	SQL           string `json:"sql"`
	Page          int    `json:"page"`
	PageSize      int    `json:"pageSize"`
	AllowHighRisk bool   `json:"allowHighRisk"`
}

func (s *Server) handleExecute(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req executeRequest
	if err := decodeJSON(w, r, &req, maxJSONBodyBytes); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_JSON", err.Error(), nil)
		return
	}
	resp, err := s.mgr.Execute(r.Context(), id, req.SQL, session.ExecuteOptions{
		Page:          req.Page,
		PageSize:      req.PageSize,
		AllowHighRisk: req.AllowHighRisk,
	})
	if err != nil {
		writeMappedError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleCommit(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := s.mgr.Commit(r.Context(), id); err != nil {
		writeMappedError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleRollback(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := s.mgr.Rollback(r.Context(), id); err != nil {
		writeMappedError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleCancel(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := s.mgr.Cancel(id); err != nil {
		writeMappedError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

type inspectFileRequest struct {
	Filename      string `json:"filename"`
	ContentBase64 string `json:"contentBase64,omitempty"`
	Text          string `json:"text,omitempty"`
}

func (s *Server) handleInspectFile(w http.ResponseWriter, r *http.Request) {
	ct := r.Header.Get("Content-Type")
	if strings.HasPrefix(ct, "multipart/form-data") {
		r.Body = http.MaxBytesReader(w, r.Body, maxInspectBodyBytes)
		parseErr := r.ParseMultipartForm(4 * 1024 * 1024)
		if r.MultipartForm != nil {
			defer r.MultipartForm.RemoveAll()
		}
		if parseErr != nil {
			writeError(w, http.StatusBadRequest, "INVALID_MULTIPART", parseErr.Error(), nil)
			return
		}
		file, header, err := r.FormFile("file")
		if err != nil {
			writeError(w, http.StatusBadRequest, "MISSING_FILE", "campo 'file' é obrigatório", nil)
			return
		}
		defer file.Close()
		raw, err := io.ReadAll(io.LimitReader(file, parser.DefaultMaxInspectBytes+1))
		if err != nil {
			writeError(w, http.StatusBadRequest, "READ_ERROR", err.Error(), nil)
			return
		}
		report := parser.InspectFile(raw, header.Filename)
		writeJSON(w, http.StatusOK, report)
		return
	}

	// JSON mode: supports exact raw bytes via contentBase64 (preserving Windows-1252 / UTF-16 / UTF-32)
	// or plain text via text.
	var req inspectFileRequest
	// Base64 expands 4/3x, so allow proportional envelope limit.
	maxJSONInspect := int64(parser.DefaultMaxInspectBytes*4/3 + 64*1024)
	if err := decodeJSON(w, r, &req, maxJSONInspect); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_JSON", err.Error(), nil)
		return
	}
	filename := strings.TrimSpace(req.Filename)
	if filename == "" {
		filename = "inline.sql"
	}
	var raw []byte
	if req.ContentBase64 != "" {
		var err error
		raw, err = base64.StdEncoding.DecodeString(req.ContentBase64)
		if err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_BASE64", "conteúdo base64 inválido", nil)
			return
		}
	} else {
		raw = []byte(req.Text)
	}
	report := parser.InspectFile(raw, filename)
	writeJSON(w, http.StatusOK, report)
}

func decodeJSON(w http.ResponseWriter, r *http.Request, dst any, maxBytes int64) error {
	r.Body = http.MaxBytesReader(w, r.Body, maxBytes)
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(dst); err != nil {
		return err
	}
	return nil
}

// writeConnectionError checks structural Manager errors FIRST before mapping
// database credential or network failures to AUTH_ERROR / CONNECTION_ERROR.
func writeConnectionError(w http.ResponseWriter, err error) {
	if writeStructuralError(w, err) {
		return
	}
	lower := strings.ToLower(err.Error())
	if strings.Contains(lower, "ora-01017") ||
		strings.Contains(lower, "ora-28000") ||
		strings.Contains(lower, "ora-28001") ||
		strings.Contains(lower, "invalid credential") ||
		strings.Contains(lower, "invalid username/password") ||
		strings.Contains(lower, "logon denied") {
		writeError(w, http.StatusUnauthorized, "AUTH_ERROR", err.Error(), nil)
		return
	}
	if strings.Contains(lower, "dial ") ||
		strings.Contains(lower, "timeout") ||
		strings.Contains(lower, "deadline exceeded") ||
		strings.Contains(lower, "connection refused") ||
		strings.Contains(lower, "no such host") ||
		strings.Contains(lower, "connectex") ||
		strings.Contains(lower, "ora-12514") ||
		strings.Contains(lower, "ora-12541") ||
		strings.Contains(lower, "network") {
		writeError(w, http.StatusBadGateway, "CONNECTION_ERROR", err.Error(), nil)
		return
	}
	writeError(w, http.StatusBadRequest, "CONNECTION_ERROR", err.Error(), nil)
}

func writeStructuralError(w http.ResponseWriter, err error) bool {
	var hrErr *session.HighRiskConfirmationError
	if errors.As(err, &hrErr) {
		writeError(w, http.StatusConflict, "HIGH_RISK_CONFIRMATION_REQUIRED", hrErr.Error(), map[string]any{
			"kind":     hrErr.Kind,
			"risk":     hrErr.Risk,
			"warnings": hrErr.Warnings,
		})
		return true
	}
	switch {
	case errors.Is(err, session.ErrSessionNotFound):
		writeError(w, http.StatusNotFound, "SESSION_NOT_FOUND", err.Error(), nil)
	case errors.Is(err, session.ErrSessionClosed):
		writeError(w, http.StatusGone, "SESSION_CLOSED", err.Error(), nil)
	case errors.Is(err, session.ErrManagerClosed):
		writeError(w, http.StatusServiceUnavailable, "MANAGER_CLOSED", err.Error(), nil)
	case errors.Is(err, session.ErrMaxSessionsReached):
		writeError(w, http.StatusTooManyRequests, "MAX_SESSIONS_REACHED", err.Error(), nil)
	case errors.Is(err, session.ErrQueryAlreadyRunning):
		writeError(w, http.StatusConflict, "OPERATION_IN_PROGRESS", err.Error(), nil)
	case errors.Is(err, session.ErrMultipleStatementsNotAllowed):
		writeError(w, http.StatusBadRequest, "MULTIPLE_STATEMENTS_NOT_ALLOWED", err.Error(), nil)
	case errors.Is(err, session.ErrNonExecutableStatement):
		writeError(w, http.StatusUnprocessableEntity, "NON_EXECUTABLE_STATEMENT", err.Error(), nil)
	case errors.Is(err, session.ErrOnlySkippedDirectives):
		writeError(w, http.StatusUnprocessableEntity, "ONLY_SKIPPED_DIRECTIVES", err.Error(), nil)
	case errors.Is(err, session.ErrUnsupportedDialect):
		writeError(w, http.StatusBadRequest, "UNSUPPORTED_DIALECT", err.Error(), nil)
	case errors.Is(err, drivers.ErrCommitStateAmbiguous):
		writeError(w, http.StatusInternalServerError, "COMMIT_STATE_AMBIGUOUS", err.Error(), nil)
	default:
		return false
	}
	return true
}

func writeMappedError(w http.ResponseWriter, err error) {
	if writeStructuralError(w, err) {
		return
	}
	writeError(w, http.StatusBadRequest, "EXECUTION_ERROR", err.Error(), nil)
}

func writeError(w http.ResponseWriter, status int, code, message string, details map[string]any) {
	payload := map[string]any{
		"code":    code,
		"message": message,
	}
	if len(details) > 0 {
		payload["details"] = details
	}
	writeJSON(w, status, payload)
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}
