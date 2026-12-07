package main

import (
	"context"
	"encoding/json"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/syahriarreza/postgres-mcp-go/internal/config"
	"github.com/syahriarreza/postgres-mcp-go/internal/testutil"
)

// startStdio launches the built server binary the way an MCP client does and
// connects to it over stdin/stdout. Whatever happens in the test (success,
// failure or timeout), the session is closed and the process killed when the
// test ends, so no server outlives it.
func startStdio(t *testing.T, ctx context.Context, env ...string) (*mcp.ClientSession, *syncBuffer) {
	t.Helper()
	cmd := exec.Command(buildBinary(t))
	cmd.Env = cleanEnv(env...)
	stderr := &syncBuffer{}
	cmd.Stderr = stderr
	// Bound Wait even if something still held the stderr pipe open.
	cmd.WaitDelay = 5 * time.Second

	client := mcp.NewClient(&mcp.Implementation{Name: "stdio-e2e", Version: "test"}, nil)
	// Close shuts the server down by closing stdin, then signals and kills it
	// if it has not exited after TerminateDuration.
	cs, err := client.Connect(ctx, &mcp.CommandTransport{Command: cmd, TerminateDuration: 2 * time.Second}, nil)
	t.Cleanup(func() {
		if cs != nil {
			_ = cs.Close() // a no-op if the test already closed the session
		}
		if cmd.Process != nil {
			_ = cmd.Process.Kill() // a no-op once the process has exited
		}
		if t.Failed() {
			t.Logf("server stderr:\n%s", stderr.String())
		}
	})
	if err != nil {
		t.Fatalf("connect over stdio: %v", err)
	}
	return cs, stderr
}

// TestStdioEndToEnd launches the built server binary exactly as an MCP client
// would launch it, and talks to it over stdin/stdout.
func TestStdioEndToEnd(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping end-to-end test in -short mode")
	}
	testutil.RequireDatabase(t)
	dsn := readerURL(t)

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cs, stderr := startStdio(t, ctx,
		config.EnvDatabaseURL+"="+dsn,
		config.EnvAllowedSchemas+"=public",
	)

	if got := cs.InitializeResult().ServerInfo.Name; got != "postgres-mcp-go" {
		t.Errorf("server name = %q", got)
	}

	listed := callText(t, ctx, cs, "list_tables", nil)
	for _, want := range []string{`"customers"`, `"orders"`, `"estimated_rows"`} {
		if !strings.Contains(listed, want) {
			t.Errorf("list_tables output lacks %s: %s", want, listed)
		}
	}
	if strings.Contains(listed, "employee_salaries") {
		t.Errorf("list_tables leaked a hidden table: %s", listed)
	}

	described := callText(t, ctx, cs, "describe_table", map[string]any{"table": "orders"})
	var detail struct {
		Columns     []struct{ Name string } `json:"columns"`
		PrimaryKey  []string                `json:"primary_key"`
		ForeignKeys []struct {
			ReferencedTable string `json:"referenced_table"`
		} `json:"foreign_keys"`
	}
	if err := json.Unmarshal([]byte(described), &detail); err != nil {
		t.Fatalf("decode describe_table output: %v\n%s", err, described)
	}
	if len(detail.Columns) == 0 || len(detail.PrimaryKey) != 1 ||
		len(detail.ForeignKeys) != 1 || detail.ForeignKeys[0].ReferencedTable != "customers" {
		t.Errorf("unexpected describe_table output: %s", described)
	}

	res, err := cs.CallTool(ctx, &mcp.CallToolParams{
		Name:      "describe_table",
		Arguments: map[string]any{"schema": "internal", "table": "employee_salaries"},
	})
	if err != nil {
		t.Fatalf("describe hidden table: %v", err)
	}
	if !res.IsError {
		t.Error("describing a hidden table succeeded, want a tool error")
	}

	queried := callText(t, ctx, cs, "query", map[string]any{"sql": "SELECT count(*) AS n FROM customers"})
	if !strings.Contains(queried, `"rows":[[12]]`) {
		t.Errorf("query output: %s", queried)
	}
	res, err = cs.CallTool(ctx, &mcp.CallToolParams{
		Name:      "query",
		Arguments: map[string]any{"sql": "DROP TABLE customers"},
	})
	if err != nil || !res.IsError {
		t.Errorf("DROP TABLE: err=%v isError=%v, want a tool error", err, res != nil && res.IsError)
	}
	// The read-only role cannot read files on the database host.
	res, err = cs.CallTool(ctx, &mcp.CallToolParams{
		Name:      "query",
		Arguments: map[string]any{"sql": "SELECT pg_read_file('/etc/hostname')"},
	})
	if err != nil || !res.IsError || !strings.Contains(textOf(res), "permission denied") {
		t.Errorf("pg_read_file: err=%v result=%+v, want a permission denied tool error", err, res)
	}

	// Close the session so the server exits and its stderr is complete.
	if err := cs.Close(); err != nil {
		t.Errorf("close session: %v", err)
	}
	logs := stderr.String()
	var queryRecords int
	for line := range strings.Lines(strings.TrimSpace(logs)) {
		var rec map[string]any
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Errorf("stderr line is not JSON: %q", line)
			continue
		}
		if rec["tool"] == "query" {
			queryRecords++
		}
	}
	if queryRecords != 3 {
		t.Errorf("found %d query audit records on stderr, want 3:\n%s", queryRecords, logs)
	}
	if strings.Contains(logs, dsn) || strings.Contains(logs, testutil.ReaderUser+":"+testutil.ReaderPassword+"@") {
		t.Errorf("stderr leaks the connection string:\n%s", logs)
	}
}

// callText calls a tool and returns its text content, failing on tool errors.
func callText(t *testing.T, ctx context.Context, cs *mcp.ClientSession, tool string, args map[string]any) string {
	t.Helper()
	res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: tool, Arguments: args})
	if err != nil {
		t.Fatalf("%s: %v", tool, err)
	}
	if res.IsError {
		t.Fatalf("%s returned a tool error: %s", tool, textOf(res))
	}
	return textOf(res)
}

// textOf concatenates the text content of a tool result.
func textOf(res *mcp.CallToolResult) string {
	var b strings.Builder
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			b.WriteString(tc.Text)
		}
	}
	return b.String()
}

// readerURL returns the DSN of the demo read-only role. The server refuses to
// start as the demo superuser; see role_test.go.
func readerURL(t *testing.T) string {
	t.Helper()
	dsn, err := testutil.ReaderDatabaseURL()
	if err != nil {
		t.Fatal(err)
	}
	return dsn
}
