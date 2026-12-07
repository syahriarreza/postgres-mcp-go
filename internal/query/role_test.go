package query

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/syahriarreza/postgres-mcp-go/internal/database"
	"github.com/syahriarreza/postgres-mcp-go/internal/testutil"
)

// TestReadOnlyRole checks the least-privileged role the README recommends,
// as set up for the demo: it is an independent layer that holds even outside
// the Runner's transaction.
func TestReadOnlyRole(t *testing.T) {
	testutil.RequireDatabase(t)
	dsn, err := testutil.ReaderDatabaseURL()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	pool, err := database.Connect(ctx, dsn)
	if err != nil {
		t.Fatalf("connect as %s (re-seed the demo database with `docker compose down && docker compose up -d --wait`): %v",
			testutil.ReaderUser, err)
	}
	defer pool.Close()

	// Plain statements on the pool, without the Runner's guardrails.
	for sql, wantCode := range map[string]string{
		"INSERT INTO customers (email, full_name, country) VALUES ('r@x.io', 'R', 'XX')": "25006", // read-only session
		"SELECT * FROM internal.employee_salaries":                                       "42501", // permission denied
	} {
		_, err := pool.Exec(ctx, sql)
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.Code != wantCode {
			t.Errorf("%s: error = %v, want SQLSTATE %s", sql, err, wantCode)
		}
	}

	// Through the Runner: public data is readable, the hidden schema is not.
	r := NewRunner(pool, 100, 5*time.Second)
	res, err := r.Run(ctx, "SELECT count(*) FROM customers")
	if err != nil || res.RowCount != 1 {
		t.Fatalf("read public table as %s: %v", testutil.ReaderUser, err)
	}
	if _, err := r.Run(ctx, "SELECT * FROM internal.employee_salaries"); err == nil ||
		!strings.Contains(err.Error(), "permission denied") {
		t.Errorf("read hidden schema as %s: error = %v, want permission denied", testutil.ReaderUser, err)
	}
}
