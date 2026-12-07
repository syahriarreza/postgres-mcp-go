package server_test

import (
	"bufio"
	"bytes"
	"encoding/json"
	"log/slog"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/syahriarreza/postgres-mcp-go/internal/database"
	"github.com/syahriarreza/postgres-mcp-go/internal/query"
	"github.com/syahriarreza/postgres-mcp-go/internal/testutil"
)

// callError invokes a tool that is expected to fail and returns the error
// text. A failure must be a tool error (isError), not a protocol error, so the
// model can read it and correct itself.
func callError(t *testing.T, cs *mcp.ClientSession, tool string, args map[string]any) string {
	t.Helper()
	res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: tool, Arguments: args})
	if err != nil {
		t.Fatalf("%s(%v): protocol error %v, want a tool error", tool, args, err)
	}
	if !res.IsError {
		t.Fatalf("%s(%v) succeeded: %s", tool, args, text(res))
	}
	return text(res)
}

func TestQueryTool(t *testing.T) {
	cs, ctx := connect(t)

	out := call[query.Result](t, ctx, cs, "query", map[string]any{
		"sql": "SELECT status, count(*) AS orders FROM orders GROUP BY status ORDER BY status",
	})
	if !slices.Equal(out.Columns, []string{"status", "orders"}) {
		t.Errorf("columns = %v", out.Columns)
	}
	if out.RowCount == 0 || out.RowCount != len(out.Rows) || out.Truncated {
		t.Errorf("row_count=%d rows=%d truncated=%v", out.RowCount, len(out.Rows), out.Truncated)
	}
	var total float64
	for _, row := range out.Rows {
		n, ok := row[1].(float64) // count(*) arrives as a JSON number
		if !ok {
			t.Fatalf("count is %T, want a JSON number", row[1])
		}
		total += n
	}
	if total != 20 {
		t.Errorf("orders across statuses = %v, want 20", total)
	}
}

func TestQueryToolRejectsWrites(t *testing.T) {
	cs, ctx := connect(t)

	tests := []struct{ sql, want string }{
		{"INSERT INTO customers (email, full_name, country) VALUES ('x@y.z', 'X', 'XX')", "got INSERT"},
		{"UPDATE products SET price = 0", "got UPDATE"},
		{"DELETE FROM order_items", "got DELETE"},
		{"DROP TABLE order_items", "got DROP"},
		{"CREATE TABLE stolen (id int)", "got CREATE"},
		{"ALTER TABLE customers ADD COLUMN pwned int", "got ALTER"},
		{"TRUNCATE order_items", "got TRUNCATE"},
		{"SELECT 1; DROP TABLE order_items", "multiple statements"},
		{"SELECT 1 /* harmless */; DELETE FROM order_items", "multiple statements"},
		{"/* SELECT */ DELETE FROM order_items", "got DELETE"},
		{"-- SELECT\nDROP TABLE order_items", "got DROP"},
		{"WITH gone AS (DELETE FROM order_items RETURNING *) SELECT count(*) FROM gone", "read-only"},
		{"SELECT nextval('customers_id_seq')", "read-only"},
	}
	for _, tt := range tests {
		msg := callError(t, cs, "query", map[string]any{"sql": tt.sql})
		if !strings.Contains(msg, tt.want) {
			t.Errorf("%q: error = %q, want it to contain %q", tt.sql, msg, tt.want)
		}
	}

	// Nothing changed.
	out := call[query.Result](t, ctx, cs, "query", map[string]any{
		"sql": "SELECT (SELECT count(*) FROM customers), (SELECT count(*) FROM order_items), to_regclass('stolen')",
	})
	if got, _ := json.Marshal(out.Rows); string(got) != `[[12,34,null]]` {
		t.Errorf("demo data changed: %s", got)
	}
}

// TestQueryToolCannotReadServerFilesAsReader runs the query tool as the
// demo read-only role: file access functions pass the statement allowlist and
// work in a READ ONLY transaction, so the role is what stops them. The server
// refuses to start with roles that could call them (see cmd and
// database.CheckRole).
func TestQueryToolCannotReadServerFilesAsReader(t *testing.T) {
	testutil.RequireDatabase(t)
	dsn, err := testutil.ReaderDatabaseURL()
	if err != nil {
		t.Fatal(err)
	}
	pool, err := database.Connect(t.Context(), dsn)
	if err != nil {
		t.Fatalf("connect as %s: %v", testutil.ReaderUser, err)
	}
	t.Cleanup(pool.Close)
	cs, _ := connectWith(t, setup{pool: pool})

	for _, sql := range []string{
		"SELECT pg_read_file('/etc/hostname')",
		"SELECT pg_read_file('postgresql.conf')",
		"SELECT pg_read_binary_file('/etc/passwd')",
		"SELECT * FROM pg_ls_dir('.')",
	} {
		msg := callError(t, cs, "query", map[string]any{"sql": sql})
		if !strings.Contains(msg, "permission denied") {
			t.Errorf("%s: error = %q, want permission denied", sql, msg)
		}
	}
}

func TestQueryToolTruncates(t *testing.T) {
	cs, ctx := connectWith(t, setup{maxRows: 5})

	out := call[query.Result](t, ctx, cs, "query", map[string]any{"sql": "SELECT * FROM customers"})
	if out.RowCount != 5 || !out.Truncated || !strings.Contains(out.Notice, "only the first 5") {
		t.Errorf("row_count=%d truncated=%v notice=%q", out.RowCount, out.Truncated, out.Notice)
	}
}

func TestQueryToolTimeout(t *testing.T) {
	cs, _ := connectWith(t, setup{timeout: 300 * time.Millisecond})

	start := time.Now()
	msg := callError(t, cs, "query", map[string]any{"sql": "SELECT pg_sleep(5)"})
	if !strings.Contains(msg, "statement timeout of 300ms") {
		t.Errorf("error = %q, want it to explain the timeout", msg)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Errorf("timeout took %s", elapsed)
	}
}

func TestAuditLog(t *testing.T) {
	var buf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&buf, nil))
	cs, ctx := connectWith(t, setup{logger: logger})

	call[query.Result](t, ctx, cs, "query", map[string]any{"sql": "SELECT id FROM customers LIMIT 3"})
	callError(t, cs, "query", map[string]any{"sql": "DELETE FROM customers"})
	call[map[string]any](t, ctx, cs, "list_tables", nil)

	var records []map[string]any
	sc := bufio.NewScanner(bytes.NewReader(buf.Bytes()))
	for sc.Scan() {
		var rec map[string]any
		if err := json.Unmarshal(sc.Bytes(), &rec); err != nil {
			t.Fatalf("log line is not JSON: %s", sc.Bytes())
		}
		records = append(records, rec)
	}
	if len(records) != 3 {
		t.Fatalf("got %d log records, want 3:\n%s", len(records), buf.String())
	}

	ok, failed := records[0], records[1]
	for _, key := range []string{"time", "tool", "duration_ms", "rows"} {
		if _, present := ok[key]; !present {
			t.Errorf("success record lacks %q: %v", key, ok)
		}
	}
	if ok["tool"] != "query" || ok["rows"] != float64(3) || ok["error"] != nil {
		t.Errorf("success record = %v", ok)
	}
	if errText, _ := failed["error"].(string); failed["tool"] != "query" || failed["level"] != "WARN" ||
		!strings.Contains(errText, "got DELETE") {
		t.Errorf("failure record = %v", failed)
	}
	if records[2]["tool"] != "list_tables" {
		t.Errorf("list_tables record = %v", records[2])
	}

	// The connection string, and its credentials in particular, never reach
	// the log.
	logged := buf.String()
	dsn := testutil.DatabaseURL()
	if strings.Contains(logged, dsn) {
		t.Error("audit log contains the DSN")
	}
	if u, err := url.Parse(dsn); err == nil && u.User != nil {
		if pw, set := u.User.Password(); set && strings.Contains(logged, u.User.Username()+":"+pw+"@") {
			t.Error("audit log contains database credentials")
		}
	}
}
