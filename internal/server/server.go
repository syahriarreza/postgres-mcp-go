// Package server wires the database tools into an MCP server.
package server

import (
	"context"
	"fmt"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/syahriarreza/postgres-mcp-go/internal/schema"
)

// Name is the implementation name reported to MCP clients.
const Name = "postgres-mcp-go"

const instructions = `Read-only access to a PostgreSQL database.
Call list_tables to discover the available tables, then describe_table to learn
the columns and relationships of a table before writing SQL against it.
Only schemas allowed by the server operator are visible.`

// New returns an MCP server exposing the schema exploration tools backed by
// inspector. version is reported to clients during initialization.
func New(inspector *schema.Inspector, version string) *mcp.Server {
	s := mcp.NewServer(
		&mcp.Implementation{Name: Name, Version: version},
		&mcp.ServerOptions{Instructions: instructions},
	)
	t := tools{inspector: inspector}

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
}

// ListTablesInput is the (empty) input of the list_tables tool.
type ListTablesInput struct{}

// ListTablesOutput is the structured output of the list_tables tool.
type ListTablesOutput struct {
	Tables []schema.Table `json:"tables"`
}

func (t tools) listTables(ctx context.Context, _ *mcp.CallToolRequest, _ ListTablesInput) (*mcp.CallToolResult, ListTablesOutput, error) {
	tables, err := t.inspector.ListTables(ctx)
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
	if strings.TrimSpace(in.Table) == "" {
		return nil, nil, fmt.Errorf("the %q argument is required", "table")
	}
	detail, err := t.inspector.DescribeTable(ctx, in.Schema, in.Table)
	if err != nil {
		return nil, nil, err
	}
	return nil, detail, nil
}
