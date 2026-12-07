// Package testutil provides the integration-test harness shared by all
// packages that need a live PostgreSQL database.
//
// Integration tests run against the demo database started by
// `docker compose up -d --wait`. When that database is not reachable the tests
// are skipped with an explanatory message, so `go test ./...` stays green on a
// machine without Docker. Set PGMCP_TEST_REQUIRE_DB=1 (for example in CI) to
// turn the skip into a failure.
package testutil

import (
	"context"
	"net/url"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/syahriarreza/postgres-mcp-go/internal/database"
)

const (
	// EnvTestDatabaseURL overrides the DSN used by integration tests.
	EnvTestDatabaseURL = "PGMCP_TEST_DATABASE_URL"
	// EnvRequireDB makes integration tests fail instead of skip when the
	// database is unreachable.
	EnvRequireDB = "PGMCP_TEST_REQUIRE_DB"

	// DefaultTestDatabaseURL points at the demo database from docker-compose.yml.
	// The credentials are throwaway values for a local, seeded demo container.
	DefaultTestDatabaseURL = "postgres://pgmcp:pgmcp@localhost:55432/pgmcp_demo?sslmode=disable" //nolint:gosec // G101: documented throwaway demo credentials

	connectTimeout = 3 * time.Second
)

var (
	probeOnce sync.Once
	probeErr  error
)

// DatabaseURL returns the DSN integration tests connect to.
func DatabaseURL() string {
	if v := os.Getenv(EnvTestDatabaseURL); v != "" {
		return v
	}
	return DefaultTestDatabaseURL
}

// RequireDatabase skips (or fails, see EnvRequireDB) the test when the demo
// database is not reachable. The reachability probe runs once per test binary.
func RequireDatabase(t testing.TB) {
	t.Helper()
	probeOnce.Do(func() {
		ctx, cancel := context.WithTimeout(context.Background(), connectTimeout)
		defer cancel()
		pool, err := database.Connect(ctx, DatabaseURL())
		if err == nil {
			pool.Close()
		}
		probeErr = err
	})
	if probeErr == nil {
		return
	}
	msg := "integration test needs PostgreSQL at %s; start it with `docker compose up -d --wait` " +
		"or set %s (error: %v)"
	if os.Getenv(EnvRequireDB) == "1" {
		t.Fatalf(msg, redact(DatabaseURL()), EnvTestDatabaseURL, probeErr)
	}
	t.Skipf(msg, redact(DatabaseURL()), EnvTestDatabaseURL, probeErr)
}

// Pool returns a connection pool to the demo database that is closed when the
// test finishes. It calls RequireDatabase first.
func Pool(t testing.TB) *pgxpool.Pool {
	t.Helper()
	RequireDatabase(t)

	ctx, cancel := context.WithTimeout(context.Background(), connectTimeout)
	defer cancel()
	pool, err := database.Connect(ctx, DatabaseURL())
	if err != nil {
		t.Fatalf("connect to test database: %v", err)
	}
	t.Cleanup(pool.Close)
	return pool
}

// redact hides the password of a URL-form DSN so it can be logged.
func redact(dsn string) string {
	u, err := url.Parse(dsn)
	if err != nil || u.User == nil {
		return dsn
	}
	return u.Redacted()
}

// Demo read-only role created by demo/initdb/03-readonly-role.sql.
const (
	ReaderUser     = "mcp_reader"
	ReaderPassword = "mcp_reader"
)

// ReaderDatabaseURL returns DatabaseURL with the credentials of the demo
// read-only role.
func ReaderDatabaseURL() (string, error) {
	return DatabaseURLAs(ReaderUser, ReaderPassword)
}

// DatabaseURLAs returns DatabaseURL with the given credentials.
func DatabaseURLAs(user, password string) (string, error) {
	u, err := url.Parse(DatabaseURL())
	if err != nil {
		return "", err
	}
	u.User = url.UserPassword(user, password)
	return u.String(), nil
}
