package main

import (
	"context"
	"errors"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"sqlpocket/core/bridge/httpserver"
	"sqlpocket/core/drivers"
	"sqlpocket/core/session"
)

func main() {
	addr := strings.TrimSpace(os.Getenv("SQLPOCKET_ADDR"))
	if addr == "" {
		addr = "127.0.0.1:47123"
	}

	// Enforce loopback-only binding unless explicitly overridden for controlled LAN dev.
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		log.Fatalf("invalid SQLPOCKET_ADDR %q: %v", addr, err)
	}
	if host != "127.0.0.1" && host != "localhost" && host != "::1" && os.Getenv("SQLPOCKET_ALLOW_NON_LOOPBACK") != "1" {
		log.Fatalf("refusing to bind non-loopback address %q (set SQLPOCKET_ALLOW_NON_LOOPBACK=1 to override)", addr)
	}

	idleTimeout := session.DefaultIdleTimeout
	if raw := strings.TrimSpace(os.Getenv("SQLPOCKET_IDLE_TIMEOUT")); raw != "" {
		if parsed, err := time.ParseDuration(raw); err == nil && parsed > 0 {
			idleTimeout = parsed
		}
	}

	mgr := session.NewManager(idleTimeout)
	defer mgr.Close()
	mgr.RegisterDriver(drivers.NewOracleDriver())

	var extraOrigins []string
	if raw := strings.TrimSpace(os.Getenv("SQLPOCKET_ALLOWED_ORIGINS")); raw != "" {
		for _, o := range strings.Split(raw, ",") {
			if t := strings.TrimSpace(o); t != "" {
				extraOrigins = append(extraOrigins, t)
			}
		}
	}

	allowDevOrigins := strings.ToLower(strings.TrimSpace(os.Getenv("SQLPOCKET_ENV"))) != "production"
	srv, err := httpserver.New(mgr, httpserver.Config{
		Token:           os.Getenv("SQLPOCKET_TOKEN"),
		AllowDevOrigins: allowDevOrigins,
		AllowedOrigins:  extraOrigins,
	})
	if err != nil {
		log.Fatalf("failed to create http bridge: %v", err)
	}

	httpSrv := &http.Server{
		Addr:              addr,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	go func() {
		log.Printf("sqlpocketd listening on http://%s", addr)
		if os.Getenv("SQLPOCKET_TOKEN") == "" {
			log.Printf("auth token (X-SQLPocket-Token): %s", srv.Token())
		}
		if err := httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("http server error: %v", err)
		}
	}()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	<-sigCh

	log.Println("shutting down sqlpocketd (rolling back open sessions)...")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = httpSrv.Shutdown(ctx)
	mgr.Close()
}
