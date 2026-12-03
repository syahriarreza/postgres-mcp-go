package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/syahriarreza/postgres-mcp-go/internal/config"
	"github.com/syahriarreza/postgres-mcp-go/internal/testutil"
)

// TestStdioEndToEnd launches the real binary with `go run .`, exactly as an MCP
// client would launch it, and talks to it over stdin/stdout.
func TestStdioEndToEnd(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping end-to-end test in -short mode")
	}
	testutil.RequireDatabase(t)

	// Generous timeout: the first run may need to compile the binary.
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()

	cmd := exec.Command("go", "run", ".")
	cmd.Env = append(os.Environ(),
		config.EnvDatabaseURL+"="+testutil.DatabaseURL(),
		config.EnvAllowedSchemas+"=public",
	)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("server stderr:\n%s", stderr.String())
		}
	})

	client := mcp.NewClient(&mcp.Implementation{Name: "e2e-test", Version: "test"}, nil)
	cs, err := client.Connect(ctx, &mcp.CommandTransport{Command: cmd}, nil)
	if err != nil {
		t.Fatalf("connect over stdio: %v", err)
	}
	defer func() {
		if err := cs.Close(); err != nil {
			t.Errorf("close session: %v", err)
		}
	}()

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
}

// callText calls a tool and returns its text content, failing on tool errors.
func callText(t *testing.T, ctx context.Context, cs *mcp.ClientSession, tool string, args map[string]any) string {
	t.Helper()
	res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: tool, Arguments: args})
	if err != nil {
		t.Fatalf("%s: %v", tool, err)
	}
	var b strings.Builder
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			b.WriteString(tc.Text)
		}
	}
	if res.IsError {
		t.Fatalf("%s returned a tool error: %s", tool, b.String())
	}
	return b.String()
}
