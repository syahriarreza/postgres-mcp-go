package query

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/syahriarreza/postgres-mcp-go/internal/testutil"
)

func newRunner(t *testing.T, maxRows int, timeout time.Duration) (*Runner, *pgxpool.Pool, context.Context) {
	t.Helper()
	pool := testutil.Pool(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	return NewRunner(pool, maxRows, timeout), pool, ctx
}

func TestRunReturnsColumnsAndRows(t *testing.T) {
	r, _, ctx := newRunner(t, 100, 5*time.Second)

	res, err := r.Run(ctx, "SELECT id, email FROM customers ORDER BY id LIMIT 3")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(res.Columns, []string{"id", "email"}) {
		t.Errorf("columns = %v", res.Columns)
	}
	if res.RowCount != 3 || len(res.Rows) != 3 || res.Truncated {
		t.Fatalf("row_count=%d rows=%d truncated=%v", res.RowCount, len(res.Rows), res.Truncated)
	}
	if res.Rows[0][0] != json.Number("1") || !strings.Contains(res.Rows[0][1].(string), "@") {
		t.Errorf("first row = %v", res.Rows[0])
	}
}

func TestRunEncodesValuesAsJSON(t *testing.T) {
	r, _, ctx := newRunner(t, 100, 5*time.Second)

	res, err := r.Run(ctx, `SELECT 42::int8 AS i, 12.50::numeric(10,2) AS n, 1.5::float8 AS f,
		'NaN'::float8 AS nan, true AS b, NULL::text AS nul, '{"a": [1, 2]}'::jsonb AS j,
		'shipped'::order_status AS e, DATE '2026-01-31' AS d, 'it''s' AS s`)
	if err != nil {
		t.Fatal(err)
	}
	got, err := json.Marshal(res.Rows[0])
	if err != nil {
		t.Fatal(err)
	}
	want := `[42,12.50,1.5,"NaN",true,null,{"a":[1,2]},"shipped","2026-01-31","it's"]`
	if string(got) != want {
		t.Errorf("row JSON =\n %s\nwant\n %s", got, want)
	}
}

func TestRunEmptyResultKeepsColumns(t *testing.T) {
	r, _, ctx := newRunner(t, 100, 5*time.Second)

	res, err := r.Run(ctx, "SELECT id, email FROM customers WHERE false")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(res.Columns, []string{"id", "email"}) || res.Rows == nil || len(res.Rows) != 0 {
		t.Errorf("columns=%v rows=%#v", res.Columns, res.Rows)
	}
	if raw, _ := json.Marshal(res); !strings.Contains(string(raw), `"rows":[]`) {
		t.Errorf("empty rows should encode as []: %s", raw)
	}
}

func TestRunRowLimit(t *testing.T) {
	r, _, ctx := newRunner(t, 5, 5*time.Second)

	res, err := r.Run(ctx, "SELECT id FROM customers ORDER BY id") // 12 rows
	if err != nil {
		t.Fatal(err)
	}
	if res.RowCount != 5 || len(res.Rows) != 5 || !res.Truncated {
		t.Errorf("row_count=%d rows=%d truncated=%v, want 5 5 true", res.RowCount, len(res.Rows), res.Truncated)
	}
	if !strings.Contains(res.Notice, "first 5") {
		t.Errorf("notice = %q", res.Notice)
	}

	res, err = r.Run(ctx, "SELECT id FROM customers ORDER BY id LIMIT 5")
	if err != nil {
		t.Fatal(err)
	}
	if res.Truncated || res.Notice != "" || res.RowCount != 5 {
		t.Errorf("exactly max rows: truncated=%v notice=%q rows=%d", res.Truncated, res.Notice, res.RowCount)
	}
}

func TestRunSessionIsReadOnlyWithTimeout(t *testing.T) {
	r, _, ctx := newRunner(t, 100, 1500*time.Millisecond)

	res, err := r.Run(ctx, "SELECT current_setting('transaction_read_only'), current_setting('statement_timeout')")
	if err != nil {
		t.Fatal(err)
	}
	if got := res.Rows[0]; got[0] != "on" || got[1] != "1500ms" {
		t.Errorf("transaction_read_only, statement_timeout = %v, want [on 1500ms]", got)
	}
}

// TestReadOnlyTransactionBlocksWrites bypasses Check and the cursor wrapper
// and sends writes straight into the transaction the Runner opens. The
// database must refuse every one of them on its own.
func TestReadOnlyTransactionBlocksWrites(t *testing.T) {
	r, pool, ctx := newRunner(t, 100, 5*time.Second)

	writes := []string{
		"INSERT INTO customers (email, full_name, country) VALUES ('evil@example.com', 'Evil', 'XX')",
		"UPDATE products SET price = 0",
		"DELETE FROM order_items",
		"WITH gone AS (DELETE FROM order_items RETURNING *) SELECT count(*) FROM gone",
		"SELECT nextval('customers_id_seq')",
		"CREATE TABLE stolen AS SELECT * FROM customers",
		"DROP TABLE order_items",
		"ALTER TABLE customers ADD COLUMN pwned int",
		"TRUNCATE order_items",
	}
	for _, sql := range writes {
		t.Run(sql, func(t *testing.T) {
			tx, err := r.begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer rollback(tx)
			_, err = tx.Conn().PgConn().ExecParams(ctx, sql, nil, nil, nil, nil).Close()
			var pgErr *pgconn.PgError
			if !errors.As(err, &pgErr) || pgErr.Code != codeReadOnlyTx {
				t.Fatalf("error = %v, want SQLSTATE %s (read-only transaction)", err, codeReadOnlyTx)
			}
		})
	}
	assertDemoDataIntact(t, ctx, pool)
}

// TestRunRejectsWritesTheGuardCannotSee runs queries that pass Check (they
// start with SELECT or WITH) but write or try to escape the read-only mode.
func TestRunRejectsWritesTheGuardCannotSee(t *testing.T) {
	r, pool, ctx := newRunner(t, 100, 5*time.Second)

	tests := []struct {
		name, sql, wantMsg string
	}{
		{"data-modifying cte", "WITH gone AS (DELETE FROM order_items RETURNING *) SELECT count(*) FROM gone", "not allowed"},
		{"insert in cte", "WITH x AS (INSERT INTO customers (email, full_name, country) VALUES ('e@x.io', 'E', 'XX') RETURNING id) SELECT * FROM x", "not allowed"},
		{"select into", "SELECT * INTO stolen FROM customers", "INTO"},
		{"sequence side effect", "SELECT nextval('customers_id_seq')", "read-only"},
		{"row lock", "SELECT * FROM orders FOR UPDATE", "read-only"},
		{"turn off read-only", "SELECT set_config('transaction_read_only', 'off', true)", "read-write"},
		{"turn off read-only for session", "SELECT set_config('default_transaction_read_only', 'off', false), nextval('customers_id_seq')", "read-only"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := Check(tt.sql); err != nil {
				t.Fatalf("precondition: Check rejected %q (%v); this test is about the database layers", tt.sql, err)
			}
			res, err := r.Run(ctx, tt.sql)
			if err == nil {
				t.Fatalf("Run(%q) succeeded with %v, want an error", tt.sql, res.Rows)
			}
			if !strings.Contains(err.Error(), tt.wantMsg) {
				t.Errorf("error = %q, want it to contain %q", err, tt.wantMsg)
			}
			t.Logf("rejected: %v", err)
		})
	}
	assertDemoDataIntact(t, ctx, pool)
}

// TestProtocolRejectsMultipleStatements bypasses Check: even then the
// extended query protocol and the cursor wrapper refuse a second statement.
func TestProtocolRejectsMultipleStatements(t *testing.T) {
	r, pool, ctx := newRunner(t, 100, 5*time.Second)

	for _, sql := range []string{
		"SELECT 1; DROP TABLE order_items",
		"SELECT 1; DELETE FROM order_items",
		"SELECT 1 -- comment\n; TRUNCATE order_items",
	} {
		_, err := r.run(ctx, sql)
		var pgErr *pgconn.PgError
		if err == nil || !strings.Contains(err.Error(), "multiple commands") {
			t.Errorf("run(%q) error = %v, want 'cannot insert multiple commands'", sql, err)
		} else if errors.As(err, &pgErr) {
			t.Errorf("unexpected raw pg error leaked: %v", pgErr)
		}
	}
	assertDemoDataIntact(t, ctx, pool)
}

func TestRunStatementTimeout(t *testing.T) {
	const timeout = 500 * time.Millisecond
	r, _, ctx := newRunner(t, 100, timeout)

	tests := []struct{ name, sql string }{
		{"sleep", "SELECT pg_sleep(5)"},
		{"disable timeout inside the query", "SELECT set_config('statement_timeout', '0', true), pg_sleep(5)"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			start := time.Now()
			_, err := r.Run(ctx, tt.sql)
			elapsed := time.Since(start)
			if !errors.Is(err, ErrTimeout) {
				t.Fatalf("error = %v, want ErrTimeout", err)
			}
			if !strings.Contains(err.Error(), "500ms") {
				t.Errorf("error %q should state the timeout", err)
			}
			// Well before the 5s sleep and before the client-side backstop:
			// the server-side statement_timeout fired.
			if elapsed > timeout+clientGrace {
				t.Errorf("query took %s, want it cancelled near %s", elapsed, timeout)
			}
			t.Logf("cancelled after %s: %v", elapsed.Round(time.Millisecond), err)
		})
	}

	// A session-level attempt to disable the timeout is rolled back with the
	// transaction, so the next query is still bounded.
	if _, err := r.Run(ctx, "SELECT set_config('statement_timeout', '0', false)"); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Run(ctx, "SELECT pg_sleep(5)"); !errors.Is(err, ErrTimeout) {
		t.Errorf("after session-level set_config: error = %v, want ErrTimeout", err)
	}
}

func TestRunReportsQueryErrors(t *testing.T) {
	r, _, ctx := newRunner(t, 100, 5*time.Second)

	_, err := r.Run(ctx, "SELECT nope FROM customers")
	if err == nil || !strings.Contains(err.Error(), `column "nope" does not exist`) || !strings.Contains(err.Error(), "42703") {
		t.Errorf("error = %v", err)
	}
}

// assertDemoDataIntact fails if any guardrail test managed to change the demo
// database.
func assertDemoDataIntact(t *testing.T, ctx context.Context, pool *pgxpool.Pool) {
	t.Helper()
	var customers, items int
	var stolen, pwned bool
	err := pool.QueryRow(ctx, `SELECT
		(SELECT count(*) FROM customers),
		(SELECT count(*) FROM order_items),
		to_regclass('public.stolen') IS NOT NULL,
		EXISTS (SELECT 1 FROM information_schema.columns WHERE table_name = 'customers' AND column_name = 'pwned')`).
		Scan(&customers, &items, &stolen, &pwned)
	if err != nil {
		t.Fatal(err)
	}
	if customers != 12 || items != 34 || stolen || pwned {
		t.Errorf("demo data changed: customers=%d order_items=%d stolen=%v pwned=%v", customers, items, stolen, pwned)
	}
}
