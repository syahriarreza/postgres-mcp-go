package server_test

import (
	"context"
	"encoding/json"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/syahriarreza/postgres-mcp-go/internal/query"
	"github.com/syahriarreza/postgres-mcp-go/internal/schema"
	"github.com/syahriarreza/postgres-mcp-go/internal/server"
	"github.com/syahriarreza/postgres-mcp-go/internal/testutil"
)

// setup customizes the server started by connectWith.
type setup struct {
	schemas []string
	maxRows int
	timeout time.Duration
	logger  *slog.Logger
	pool    *pgxpool.Pool // default: testutil.Pool, the demo superuser
}

// connect starts the server over an in-memory transport and returns a
// connected client session.
func connect(t *testing.T, schemas ...string) (*mcp.ClientSession, context.Context) {
	t.Helper()
	return connectWith(t, setup{schemas: schemas})
}

func connectWith(t *testing.T, cfg setup) (*mcp.ClientSession, context.Context) {
	t.Helper()
	pool := cfg.pool
	if pool == nil {
		pool = testutil.Pool(t)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	t.Cleanup(cancel)

	if len(cfg.schemas) == 0 {
		cfg.schemas = []string{"public"}
	}
	if cfg.maxRows == 0 {
		cfg.maxRows = 100
	}
	if cfg.timeout == 0 {
		cfg.timeout = 5 * time.Second
	}
	srv := server.New(server.Options{
		Inspector: schema.NewInspector(pool, cfg.schemas),
		Query:     query.NewRunner(pool, cfg.maxRows, cfg.timeout),
		Logger:    cfg.logger,
		Version:   "test",
	})
	serverTransport, clientTransport := mcp.NewInMemoryTransports()
	ss, err := srv.Connect(ctx, serverTransport, nil)
	if err != nil {
		t.Fatalf("server connect: %v", err)
	}
	t.Cleanup(func() { _ = ss.Close() })

	client := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "test"}, nil)
	cs, err := client.Connect(ctx, clientTransport, nil)
	if err != nil {
		t.Fatalf("client connect: %v", err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return cs, ctx
}

// call invokes a tool and decodes its structured output into T. It fails the
// test if the call returns a tool error.
func call[T any](t *testing.T, ctx context.Context, cs *mcp.ClientSession, tool string, args map[string]any) T {
	t.Helper()
	res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: tool, Arguments: args})
	if err != nil {
		t.Fatalf("%s: %v", tool, err)
	}
	if res.IsError {
		t.Fatalf("%s returned a tool error: %s", tool, text(res))
	}
	raw, err := json.Marshal(res.StructuredContent)
	if err != nil {
		t.Fatal(err)
	}
	var out T
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("%s: decode structured content %s: %v", tool, raw, err)
	}
	return out
}

func text(res *mcp.CallToolResult) string {
	var b strings.Builder
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			b.WriteString(tc.Text)
		}
	}
	return b.String()
}

func TestToolsAreAdvertisedAsReadOnly(t *testing.T) {
	cs, ctx := connect(t, "public")

	res, err := cs.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, tool := range res.Tools {
		names = append(names, tool.Name)
		if tool.Annotations == nil || !tool.Annotations.ReadOnlyHint {
			t.Errorf("tool %s is not annotated read-only", tool.Name)
		}
		if tool.OutputSchema == nil {
			t.Errorf("tool %s has no output schema", tool.Name)
		}
	}
	slices.Sort(names)
	if want := []string{"describe_table", "list_tables", "query"}; !slices.Equal(names, want) {
		t.Errorf("tools = %v, want %v", names, want)
	}
}

func TestListTablesTool(t *testing.T) {
	cs, ctx := connect(t, "public")

	out := call[server.ListTablesOutput](t, ctx, cs, "list_tables", nil)

	rows := map[string]int64{}
	for _, tbl := range out.Tables {
		if tbl.Schema != "public" {
			t.Errorf("table outside allowed schema: %s.%s", tbl.Schema, tbl.Name)
		}
		if tbl.EstimatedRows != nil {
			rows[tbl.Name] = *tbl.EstimatedRows
		}
	}
	want := map[string]int64{"customers": 12, "products": 15, "orders": 20, "order_items": 34}
	for name, n := range want {
		if rows[name] != n {
			t.Errorf("%s: estimated rows = %d, want %d", name, rows[name], n)
		}
	}
}

func TestDescribeTableTool(t *testing.T) {
	cs, ctx := connect(t, "public")

	out := call[schema.TableDetail](t, ctx, cs, "describe_table", map[string]any{"table": "order_items"})

	if out.Schema != "public" || out.Name != "order_items" {
		t.Errorf("described %s.%s", out.Schema, out.Name)
	}
	var cols []string
	for _, c := range out.Columns {
		cols = append(cols, c.Name+" "+c.Type)
	}
	wantCols := []string{"order_id bigint", "product_id bigint", "quantity integer", "unit_price numeric(10,2)"}
	if !slices.Equal(cols, wantCols) {
		t.Errorf("columns = %v, want %v", cols, wantCols)
	}
	if !slices.Equal(out.PrimaryKey, []string{"order_id", "product_id"}) {
		t.Errorf("primary key = %v", out.PrimaryKey)
	}
	if len(out.ForeignKeys) != 2 {
		t.Errorf("foreign keys = %+v, want 2", out.ForeignKeys)
	}
}

func TestHiddenSchema(t *testing.T) {
	t.Run("absent from list_tables", func(t *testing.T) {
		cs, ctx := connect(t, "public")
		out := call[server.ListTablesOutput](t, ctx, cs, "list_tables", nil)
		for _, tbl := range out.Tables {
			if tbl.Schema == "internal" {
				t.Errorf("hidden table listed: %s.%s", tbl.Schema, tbl.Name)
			}
		}
	})

	t.Run("describe_table returns a tool error", func(t *testing.T) {
		cs, ctx := connect(t, "public")
		for _, args := range []map[string]any{
			{"schema": "internal", "table": "employee_salaries"},
			{"table": "employee_salaries"},
		} {
			res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "describe_table", Arguments: args})
			if err != nil {
				t.Fatalf("%v: protocol error %v, want a tool error", args, err)
			}
			if !res.IsError {
				t.Errorf("%v: IsError = false, want true", args)
			}
			if msg := text(res); !strings.Contains(msg, "table not found") {
				t.Errorf("%v: error text = %q", args, msg)
			}
		}
	})

	t.Run("visible once allowed", func(t *testing.T) {
		cs, ctx := connect(t, "public", "internal")
		out := call[schema.TableDetail](t, ctx, cs, "describe_table",
			map[string]any{"schema": "internal", "table": "employee_salaries"})
		if out.Schema != "internal" {
			t.Errorf("schema = %q", out.Schema)
		}
	})
}

func TestDescribeTableRequiresTable(t *testing.T) {
	cs, ctx := connect(t, "public")
	res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "describe_table", Arguments: map[string]any{"table": ""}})
	if err != nil {
		t.Fatal(err)
	}
	if !res.IsError {
		t.Error("empty table name: IsError = false, want true")
	}
}
