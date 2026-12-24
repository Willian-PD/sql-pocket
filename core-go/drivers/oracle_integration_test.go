package drivers

import (
	"context"
	"os"
	"testing"
	"time"
)

// TestOracleIntegration runs against the local Docker Oracle Free instance.
// Start it with: docker compose up -d
// Run with:      $env:ORACLE_TEST_HOST="localhost"; go test -v ./drivers -run TestOracleIntegration
func TestOracleIntegration(t *testing.T) {
	host := os.Getenv("ORACLE_TEST_HOST")
	if host == "" {
		t.Skip("ORACLE_TEST_HOST not set; skipping Oracle Docker integration test")
	}

	cfg := ConnectionConfig{
		ID:          "docker-oracle",
		Name:        "Oracle Free Docker",
		Dialect:     DialectOracle,
		Environment: EnvDev,
		Host:        host,
		Port:        1521,
		ServiceName: "FREEPDB1",
		Username:    "app_user",
		Password:    "AppPassword123",
		TimeoutSec:  10,
	}

	drv := NewOracleDriver()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	latency, err := drv.TestConnection(ctx, cfg)
	if err != nil {
		t.Fatalf("TestConnection failed: %v", err)
	}
	t.Logf("Connected to Oracle Free in %s", latency)

	sess, err := drv.OpenSession(ctx, cfg)
	if err != nil {
		t.Fatalf("OpenSession failed: %v", err)
	}
	defer sess.Close()

	// 1. SELECT seeded rows
	res, err := sess.Execute(ctx, "SELECT id, cliente, status, valor FROM pedidos ORDER BY id", 1, 50)
	if err != nil {
		t.Fatalf("SELECT failed: %v", err)
	}
	if !res.IsResultSet || len(res.Rows) == 0 {
		t.Fatalf("expected seeded rows in pedidos, got %+v", res)
	}
	t.Logf("Fetched %d seeded row(s)", len(res.Rows))

	// 2. UPDATE inside transaction, then ROLLBACK (should leave data untouched)
	upd, err := sess.Execute(ctx, "UPDATE pedidos SET status = 'TESTE_TX' WHERE id = 1", 1, 50)
	if err != nil {
		t.Fatalf("UPDATE failed: %v", err)
	}
	if upd.RowsAffected != 1 {
		t.Fatalf("expected 1 row affected, got %d", upd.RowsAffected)
	}
	if err := sess.Rollback(ctx); err != nil {
		t.Fatalf("Rollback failed: %v", err)
	}

	check, err := sess.Execute(ctx, "SELECT status FROM pedidos WHERE id = 1", 1, 50)
	if err != nil {
		t.Fatalf("verify SELECT failed: %v", err)
	}
	if len(check.Rows) != 1 || check.Rows[0][0] == "TESTE_TX" {
		t.Fatalf("expected rollback to revert status, got %+v", check.Rows)
	}
}
