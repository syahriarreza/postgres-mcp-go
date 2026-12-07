// Package server wires the database tools into an MCP server.
package server

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/syahriarreza/postgres-mcp-go/internal/query"
	"github.com/syahriarreza/postgres-mcp-go/internal/schema"
)

// Name is the implementation name reported to MCP clients.
const Name = "postgres-mcp-go"

const instructions = `Read-only access to a PostgreSQL database.
Call list_tables to discover the available tables, then describe_table to learn
the columns and relationships of a table before writing SQL against it.
Run read-only SQL with the query tool; writes are always rejected.
Only schemas allowed by the server operator are visible.`

// maxLoggedSQL caps the SQL text recorded in the audit log.
const maxLoggedSQL = 2000

// Options configures the MCP server.
type Options struct {
	// Inspector backs list_tables and describe_table. Required.
	Inspector *schema.Inspector
	// Query backs the query tool. Required.
	Query *query.Runner
	// Logger receives one structured audit record per tool call. Nil
	// discards the records.
	Logger *slog.Logger
	// Version is reported to clients during initialization.
	Version string
}

// New returns an MCP server exposing the database tools.
func New(opts Options) *mcp.Server {
	s := mcp.NewServer(
		&mcp.Implementation{Name: Name, Version: opts.Version},
		&mcp.ServerOptions{Instructions: instructions},
	)
	logger := opts.Logger
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	t := tools{inspector: opts.Inspector, runner: opts.Query, logger: logger}

	mcp.AddTool(s, &mcp.Tool{
		Name:  "list_tables",
		Title: "List tables",
		Description: "List the tables and views the server exposes, with their schema, type, " +
			"approximate row count and comment. Call this first to discover what data exists.",
		Annotations: readOnly(),
	}, t.listTables)

	mcp.AddTool(s, &mcp.Tool{
		Name:  "describe_table",
		Title: "Describe table",
		Description: "Describe a table or view: its columns (type, nullability, default, comment), " +
			"primary key, and foreign keys to other tables. Use it before writing a query.",
		Annotations: readOnly(),
	}, t.describeTable)

	mcp.AddTool(s, &mcp.Tool{
		Name:  "query",
		Title: "Run read-only SQL",
		Description: fmt.Sprintf("Run one read-only PostgreSQL query (SELECT, WITH, VALUES or TABLE) and return "+
			"the column names and rows as JSON. Writes, DDL and multiple statements are rejected. At most %d rows "+
			"are returned (truncated is true when more exist) and the query is cancelled after %s. "+
			"Prefer aggregates and LIMIT over fetching raw rows.", opts.Query.MaxRows(), opts.Query.Timeout()),
		Annotations: readOnly(),
	}, t.query)

	return s
}

func readOnly() *mcp.ToolAnnotations {
	openWorld := false
	return &mcp.ToolAnnotations{
		ReadOnlyHint:   true,
		IdempotentHint: true,
		OpenWorldHint:  &openWorld,
	}
}

type tools struct {
	inspector *schema.Inspector
	runner    *query.Runner
	logger    *slog.Logger
}

// audit writes one structured record for a finished tool call. It never logs
// connection details.
func (t tools) audit(ctx context.Context, tool string, start time.Time, err error, attrs ...slog.Attr) {
	attrs = append([]slog.Attr{
		slog.String("tool", tool),
		slog.Int64("duration_ms", time.Since(start).Milliseconds()),
	}, attrs...)
	level := slog.LevelInfo
	if err != nil {
		level = slog.LevelWarn
		attrs = append(attrs, slog.String("error", err.Error()))
	}
	t.logger.LogAttrs(ctx, level, "tool call", attrs...)
}

// ListTablesInput is the (empty) input of the list_tables tool.
type ListTablesInput struct{}

// ListTablesOutput is the structured output of the list_tables tool.
type ListTablesOutput struct {
	Tables []schema.Table `json:"tables"`
}

func (t tools) listTables(ctx context.Context, _ *mcp.CallToolRequest, _ ListTablesInput) (*mcp.CallToolResult, ListTablesOutput, error) {
	start := time.Now()
	tables, err := t.inspector.ListTables(ctx)
	t.audit(ctx, "list_tables", start, err, slog.Int("rows", len(tables)))
	if err != nil {
		return nil, ListTablesOutput{}, err
	}
	return nil, ListTablesOutput{Tables: tables}, nil
}

// DescribeTableInput is the input of the describe_table tool.
type DescribeTableInput struct {
	Schema string `json:"schema,omitempty" jsonschema:"schema of the table; optional, searched across all allowed schemas when omitted"`
	Table  string `json:"table" jsonschema:"name of the table or view, as returned by list_tables"`
}

func (t tools) describeTable(ctx context.Context, _ *mcp.CallToolRequest, in DescribeTableInput) (*mcp.CallToolResult, *schema.TableDetail, error) {
	start := time.Now()
	detail, err := t.describe(ctx, in)
	t.audit(ctx, "describe_table", start, err, slog.String("table", in.Table))
	if err != nil {
		return nil, nil, err
	}
	return nil, detail, nil
}

func (t tools) describe(ctx context.Context, in DescribeTableInput) (*schema.TableDetail, error) {
	if strings.TrimSpace(in.Table) == "" {
		return nil, fmt.Errorf("the %q argument is required", "table")
	}
	return t.inspector.DescribeTable(ctx, in.Schema, in.Table)
}

// QueryInput is the input of the query tool.
type QueryInput struct {
	SQL string `json:"sql" jsonschema:"a single read-only SQL statement starting with SELECT, WITH, VALUES or TABLE"`
}

func (t tools) query(ctx context.Context, _ *mcp.CallToolRequest, in QueryInput) (*mcp.CallToolResult, *query.Result, error) {
	start := time.Now()
	res, err := t.runner.Run(ctx, in.SQL)
	rows := 0
	if res != nil {
		rows = res.RowCount
	}
	t.audit(ctx, "query", start, err, slog.Int("rows", rows), slog.String("sql", truncate(in.SQL, maxLoggedSQL)))
	if err != nil {
		return nil, nil, err
	}
	return nil, res, nil
}

// truncate shortens s to at most n bytes without splitting a UTF-8 sequence.
func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n] + "...(truncated)"
}
