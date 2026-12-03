// Package schema inspects the PostgreSQL system catalogs to describe the
// tables an AI client is allowed to see.
//
// Every lookup is restricted to a configured list of schemas. Objects outside
// that list are indistinguishable from objects that do not exist, so a client
// cannot probe for hidden tables.
package schema

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"
)

var (
	// ErrTableNotFound is returned when a table does not exist or lives in a
	// schema that is not allowed. The two cases are deliberately the same.
	ErrTableNotFound = errors.New("table not found")
	// ErrAmbiguousTable is returned when a table name without a schema matches
	// tables in more than one allowed schema.
	ErrAmbiguousTable = errors.New("table name is ambiguous")
)

// Querier is the subset of pgx used by the Inspector. *pgxpool.Pool, *pgx.Conn
// and pgx.Tx all satisfy it.
type Querier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// Table is a summary of a table-like relation.
type Table struct {
	Schema string `json:"schema"`
	Name   string `json:"name"`
	// Type is one of: table, partitioned table, view, materialized view, foreign table.
	Type string `json:"type" jsonschema:"one of: table, partitioned table, view, materialized view, foreign table"`
	// EstimatedRows comes from planner statistics (pg_class.reltuples). It is
	// absent for views and for tables that have never been analyzed.
	EstimatedRows *int64 `json:"estimated_rows,omitempty" jsonschema:"approximate row count from planner statistics; absent when unknown"`
	Comment       string `json:"comment,omitempty"`
}

// Column describes one column of a table.
type Column struct {
	Name       string  `json:"name"`
	Type       string  `json:"type" jsonschema:"SQL type, e.g. numeric(10,2) or timestamp with time zone"`
	Nullable   bool    `json:"nullable"`
	Default    *string `json:"default,omitempty" jsonschema:"default expression, if any"`
	PrimaryKey bool    `json:"primary_key" jsonschema:"whether the column is part of the primary key"`
	Comment    string  `json:"comment,omitempty"`
}

// ForeignKey describes an outgoing foreign key constraint.
type ForeignKey struct {
	Name              string   `json:"name"`
	Columns           []string `json:"columns"`
	ReferencedSchema  string   `json:"referenced_schema"`
	ReferencedTable   string   `json:"referenced_table"`
	ReferencedColumns []string `json:"referenced_columns"`
}

// TableDetail is the full description of a table returned by DescribeTable.
type TableDetail struct {
	Table
	Columns     []Column     `json:"columns"`
	PrimaryKey  []string     `json:"primary_key" jsonschema:"primary key columns in key order; empty if none"`
	ForeignKeys []ForeignKey `json:"foreign_keys" jsonschema:"foreign keys to tables in allowed schemas"`
}

// Inspector reads table metadata restricted to a set of allowed schemas.
type Inspector struct {
	db      Querier
	schemas []string
}

// NewInspector returns an Inspector that only exposes objects in schemas.
func NewInspector(db Querier, schemas []string) *Inspector {
	return &Inspector{db: db, schemas: slices.Clone(schemas)}
}

// AllowedSchemas returns the schemas this Inspector exposes.
func (in *Inspector) AllowedSchemas() []string {
	return slices.Clone(in.schemas)
}

// relkindLabel maps pg_class.relkind to a human-readable type. Only the
// relation kinds listed here are exposed.
const relkindLabel = `CASE c.relkind
		WHEN 'r' THEN 'table'
		WHEN 'p' THEN 'partitioned table'
		WHEN 'v' THEN 'view'
		WHEN 'm' THEN 'materialized view'
		WHEN 'f' THEN 'foreign table'
	END`

const listTablesSQL = `
SELECT n.nspname,
       c.relname,
       ` + relkindLabel + `,
       CASE WHEN c.relkind IN ('r', 'm', 'f') AND c.reltuples >= 0
            THEN c.reltuples::bigint END,
       coalesce(obj_description(c.oid, 'pg_class'), '')
FROM pg_catalog.pg_class c
JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
WHERE c.relkind IN ('r', 'p', 'v', 'm', 'f')
  AND NOT c.relispartition
  AND n.nspname = ANY($1)
ORDER BY n.nspname, c.relname`

// ListTables returns the table-like relations in the allowed schemas, sorted
// by schema and name. Individual partitions are omitted; their parent
// partitioned table is listed instead.
func (in *Inspector) ListTables(ctx context.Context) ([]Table, error) {
	rows, err := in.db.Query(ctx, listTablesSQL, in.schemas)
	if err != nil {
		return nil, fmt.Errorf("list tables: %w", err)
	}
	tables, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (Table, error) {
		var t Table
		err := row.Scan(&t.Schema, &t.Name, &t.Type, &t.EstimatedRows, &t.Comment)
		return t, err
	})
	if err != nil {
		return nil, fmt.Errorf("list tables: %w", err)
	}
	return nonNil(tables), nil
}

const findTableSQL = `
SELECT c.oid,
       n.nspname,
       c.relname,
       ` + relkindLabel + `,
       CASE WHEN c.relkind IN ('r', 'm', 'f') AND c.reltuples >= 0
            THEN c.reltuples::bigint END,
       coalesce(obj_description(c.oid, 'pg_class'), '')
FROM pg_catalog.pg_class c
JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
WHERE c.relkind IN ('r', 'p', 'v', 'm', 'f')
  AND c.relname = $1
  AND n.nspname = ANY($2)
ORDER BY n.nspname`

const columnsSQL = `
SELECT a.attname,
       format_type(a.atttypid, a.atttypmod),
       NOT a.attnotnull,
       CASE a.attidentity
            WHEN 'a' THEN 'GENERATED ALWAYS AS IDENTITY'
            WHEN 'd' THEN 'GENERATED BY DEFAULT AS IDENTITY'
            ELSE pg_get_expr(d.adbin, d.adrelid)
       END,
       coalesce(a.attnum = ANY (pk.indkey::int2[]), false),
       coalesce(col_description(a.attrelid, a.attnum), '')
FROM pg_catalog.pg_attribute a
LEFT JOIN pg_catalog.pg_attrdef d ON d.adrelid = a.attrelid AND d.adnum = a.attnum
LEFT JOIN pg_catalog.pg_index pk ON pk.indrelid = a.attrelid AND pk.indisprimary
WHERE a.attrelid = $1
  AND a.attnum > 0
  AND NOT a.attisdropped
ORDER BY a.attnum`

const primaryKeySQL = `
SELECT a.attname
FROM pg_catalog.pg_index i
CROSS JOIN LATERAL unnest(i.indkey::int2[]) WITH ORDINALITY AS k(attnum, ord)
JOIN pg_catalog.pg_attribute a ON a.attrelid = i.indrelid AND a.attnum = k.attnum
WHERE i.indrelid = $1
  AND i.indisprimary
ORDER BY k.ord`

// Foreign keys pointing at schemas that are not allowed are omitted so that
// hidden tables are not revealed through references.
const foreignKeysSQL = `
SELECT con.conname,
       array_agg(a.attname ORDER BY k.ord),
       rn.nspname,
       rc.relname,
       array_agg(ra.attname ORDER BY k.ord)
FROM pg_catalog.pg_constraint con
JOIN pg_catalog.pg_class rc ON rc.oid = con.confrelid
JOIN pg_catalog.pg_namespace rn ON rn.oid = rc.relnamespace
CROSS JOIN LATERAL unnest(con.conkey, con.confkey) WITH ORDINALITY AS k(attnum, refattnum, ord)
JOIN pg_catalog.pg_attribute a ON a.attrelid = con.conrelid AND a.attnum = k.attnum
JOIN pg_catalog.pg_attribute ra ON ra.attrelid = con.confrelid AND ra.attnum = k.refattnum
WHERE con.conrelid = $1
  AND con.contype = 'f'
  AND rn.nspname = ANY($2)
GROUP BY con.oid, con.conname, rn.nspname, rc.relname
ORDER BY con.conname`

// DescribeTable returns the columns, primary key and foreign keys of a table.
//
// schemaName may be empty, in which case the table is searched for in all
// allowed schemas and must match exactly one of them. A table in a schema
// that is not allowed yields ErrTableNotFound.
func (in *Inspector) DescribeTable(ctx context.Context, schemaName, tableName string) (*TableDetail, error) {
	schemaName = strings.TrimSpace(schemaName)
	tableName = strings.TrimSpace(tableName)
	if tableName == "" {
		return nil, errors.New("table name is required")
	}

	search := in.schemas
	if schemaName != "" {
		if !slices.Contains(in.schemas, schemaName) {
			return nil, in.notFound(schemaName, tableName)
		}
		search = []string{schemaName}
	}

	oid, detail, err := in.findTable(ctx, schemaName, tableName, search)
	if err != nil {
		return nil, err
	}

	if detail.Columns, err = in.columns(ctx, oid); err != nil {
		return nil, err
	}
	if detail.PrimaryKey, err = in.primaryKey(ctx, oid); err != nil {
		return nil, err
	}
	if detail.ForeignKeys, err = in.foreignKeys(ctx, oid); err != nil {
		return nil, err
	}
	return detail, nil
}

func (in *Inspector) findTable(ctx context.Context, schemaName, tableName string, search []string) (uint32, *TableDetail, error) {
	type match struct {
		oid    uint32
		detail TableDetail
	}
	rows, err := in.db.Query(ctx, findTableSQL, tableName, search)
	if err != nil {
		return 0, nil, fmt.Errorf("find table: %w", err)
	}
	matches, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (match, error) {
		var m match
		t := &m.detail.Table
		err := row.Scan(&m.oid, &t.Schema, &t.Name, &t.Type, &t.EstimatedRows, &t.Comment)
		return m, err
	})
	if err != nil {
		return 0, nil, fmt.Errorf("find table: %w", err)
	}

	switch len(matches) {
	case 0:
		return 0, nil, in.notFound(schemaName, tableName)
	case 1:
		return matches[0].oid, &matches[0].detail, nil
	default:
		found := make([]string, len(matches))
		for i, m := range matches {
			found[i] = m.detail.Schema
		}
		return 0, nil, fmt.Errorf("%w: %q exists in schemas %s; specify the schema",
			ErrAmbiguousTable, tableName, strings.Join(found, ", "))
	}
}

func (in *Inspector) columns(ctx context.Context, oid uint32) ([]Column, error) {
	rows, err := in.db.Query(ctx, columnsSQL, oid)
	if err != nil {
		return nil, fmt.Errorf("read columns: %w", err)
	}
	cols, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (Column, error) {
		var c Column
		err := row.Scan(&c.Name, &c.Type, &c.Nullable, &c.Default, &c.PrimaryKey, &c.Comment)
		return c, err
	})
	if err != nil {
		return nil, fmt.Errorf("read columns: %w", err)
	}
	return nonNil(cols), nil
}

func (in *Inspector) primaryKey(ctx context.Context, oid uint32) ([]string, error) {
	rows, err := in.db.Query(ctx, primaryKeySQL, oid)
	if err != nil {
		return nil, fmt.Errorf("read primary key: %w", err)
	}
	pk, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("read primary key: %w", err)
	}
	return nonNil(pk), nil
}

func (in *Inspector) foreignKeys(ctx context.Context, oid uint32) ([]ForeignKey, error) {
	rows, err := in.db.Query(ctx, foreignKeysSQL, oid, in.schemas)
	if err != nil {
		return nil, fmt.Errorf("read foreign keys: %w", err)
	}
	fks, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (ForeignKey, error) {
		var fk ForeignKey
		err := row.Scan(&fk.Name, &fk.Columns, &fk.ReferencedSchema, &fk.ReferencedTable, &fk.ReferencedColumns)
		return fk, err
	})
	if err != nil {
		return nil, fmt.Errorf("read foreign keys: %w", err)
	}
	return nonNil(fks), nil
}

func (in *Inspector) notFound(schemaName, tableName string) error {
	name := tableName
	if schemaName != "" {
		name = schemaName + "." + tableName
	}
	return fmt.Errorf("%w: %q (allowed schemas: %s)", ErrTableNotFound, name, strings.Join(in.schemas, ", "))
}

// nonNil turns a nil slice into an empty one so it encodes as [] in JSON.
func nonNil[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}
