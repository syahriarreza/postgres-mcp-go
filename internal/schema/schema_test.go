package schema_test

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/syahriarreza/postgres-mcp-go/internal/schema"
	"github.com/syahriarreza/postgres-mcp-go/internal/testutil"
)

func newInspector(t *testing.T, schemas ...string) (*schema.Inspector, context.Context) {
	t.Helper()
	pool := testutil.Pool(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	return schema.NewInspector(pool, schemas), ctx
}

func TestListTables(t *testing.T) {
	in, ctx := newInspector(t, "public")

	tables, err := in.ListTables(ctx)
	if err != nil {
		t.Fatal(err)
	}

	byName := map[string]schema.Table{}
	for _, tbl := range tables {
		if tbl.Schema != "public" {
			t.Errorf("table %s.%s is outside the allowed schemas", tbl.Schema, tbl.Name)
		}
		byName[tbl.Name] = tbl
	}

	wantRows := map[string]int64{"customers": 12, "products": 15, "orders": 20, "order_items": 34}
	for name, want := range wantRows {
		tbl, ok := byName[name]
		if !ok {
			t.Errorf("table %q missing from %v", name, tables)
			continue
		}
		if tbl.Type != "table" {
			t.Errorf("%s: type = %q, want table", name, tbl.Type)
		}
		if tbl.EstimatedRows == nil || *tbl.EstimatedRows != want {
			t.Errorf("%s: estimated rows = %v, want %d", name, tbl.EstimatedRows, want)
		}
		if tbl.Comment == "" {
			t.Errorf("%s: comment is empty", name)
		}
	}

	view, ok := byName["order_totals"]
	if !ok {
		t.Fatal("view order_totals missing")
	}
	if view.Type != "view" || view.EstimatedRows != nil {
		t.Errorf("order_totals = %+v, want a view without a row estimate", view)
	}
}

func TestListTablesHonoursAllowedSchemas(t *testing.T) {
	t.Run("hidden by default", func(t *testing.T) {
		in, ctx := newInspector(t, "public")
		tables, err := in.ListTables(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if slices.ContainsFunc(tables, func(tbl schema.Table) bool { return tbl.Schema == "internal" }) {
			t.Errorf("internal schema leaked: %v", tables)
		}
	})

	t.Run("visible when allowed", func(t *testing.T) {
		in, ctx := newInspector(t, "public", "internal")
		tables, err := in.ListTables(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.ContainsFunc(tables, func(tbl schema.Table) bool {
			return tbl.Schema == "internal" && tbl.Name == "employee_salaries"
		}) {
			t.Errorf("internal.employee_salaries missing: %v", tables)
		}
	})

	t.Run("unknown schema yields empty list", func(t *testing.T) {
		in, ctx := newInspector(t, "does_not_exist")
		tables, err := in.ListTables(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if tables == nil || len(tables) != 0 {
			t.Errorf("tables = %#v, want an empty non-nil slice", tables)
		}
	})
}

func TestDescribeTable(t *testing.T) {
	in, ctx := newInspector(t, "public")

	got, err := in.DescribeTable(ctx, "", "orders")
	if err != nil {
		t.Fatal(err)
	}
	if got.Schema != "public" || got.Name != "orders" || got.Type != "table" {
		t.Errorf("table = %+v", got.Table)
	}

	cols := map[string]schema.Column{}
	var order []string
	for _, c := range got.Columns {
		cols[c.Name] = c
		order = append(order, c.Name)
	}
	wantOrder := []string{"id", "customer_id", "status", "placed_at", "shipped_at", "note"}
	if !slices.Equal(order, wantOrder) {
		t.Errorf("columns = %v, want %v", order, wantOrder)
	}

	checks := []struct {
		name, typ  string
		nullable   bool
		primaryKey bool
		hasDefault bool
	}{
		{"id", "bigint", false, true, true},
		{"customer_id", "bigint", false, false, false},
		{"status", "order_status", false, false, true},
		{"placed_at", "timestamp with time zone", false, false, true},
		{"shipped_at", "timestamp with time zone", true, false, false},
		{"note", "text", true, false, false},
	}
	for _, want := range checks {
		c := cols[want.name]
		if c.Type != want.typ || c.Nullable != want.nullable || c.PrimaryKey != want.primaryKey || (c.Default != nil) != want.hasDefault {
			t.Errorf("column %s = %+v, want type=%s nullable=%v pk=%v hasDefault=%v",
				want.name, c, want.typ, want.nullable, want.primaryKey, want.hasDefault)
		}
	}
	if d := cols["id"].Default; d == nil || *d != "GENERATED ALWAYS AS IDENTITY" {
		t.Errorf("id default = %v, want identity", d)
	}

	if !slices.Equal(got.PrimaryKey, []string{"id"}) {
		t.Errorf("primary key = %v, want [id]", got.PrimaryKey)
	}
	wantFK := schema.ForeignKey{
		Name:              "orders_customer_id_fkey",
		Columns:           []string{"customer_id"},
		ReferencedSchema:  "public",
		ReferencedTable:   "customers",
		ReferencedColumns: []string{"id"},
	}
	if len(got.ForeignKeys) != 1 || !equalFK(got.ForeignKeys[0], wantFK) {
		t.Errorf("foreign keys = %+v, want [%+v]", got.ForeignKeys, wantFK)
	}
}

func TestDescribeTableCompositeKeys(t *testing.T) {
	in, ctx := newInspector(t, "public")

	got, err := in.DescribeTable(ctx, "public", "order_items")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got.PrimaryKey, []string{"order_id", "product_id"}) {
		t.Errorf("primary key = %v, want [order_id product_id]", got.PrimaryKey)
	}
	var refs []string
	for _, fk := range got.ForeignKeys {
		refs = append(refs, fk.Columns[0]+"->"+fk.ReferencedTable+"."+fk.ReferencedColumns[0])
	}
	want := []string{"order_id->orders.id", "product_id->products.id"}
	if !slices.Equal(refs, want) {
		t.Errorf("foreign keys = %v, want %v", refs, want)
	}
}

func TestDescribeTableWithoutKeys(t *testing.T) {
	in, ctx := newInspector(t, "public")

	got, err := in.DescribeTable(ctx, "", "order_totals")
	if err != nil {
		t.Fatal(err)
	}
	if got.Type != "view" || len(got.Columns) != 5 {
		t.Errorf("order_totals = %+v", got)
	}
	if got.PrimaryKey == nil || len(got.PrimaryKey) != 0 || got.ForeignKeys == nil || len(got.ForeignKeys) != 0 {
		t.Errorf("keys = %#v / %#v, want empty non-nil slices", got.PrimaryKey, got.ForeignKeys)
	}
}

func TestDescribeTableNotFound(t *testing.T) {
	in, ctx := newInspector(t, "public")

	tests := []struct{ name, schema, table string }{
		{"hidden schema given explicitly", "internal", "employee_salaries"},
		{"hidden table without schema", "", "employee_salaries"},
		{"nonexistent table", "", "no_such_table"},
		{"system catalog", "pg_catalog", "pg_authid"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := in.DescribeTable(ctx, tt.schema, tt.table)
			if !errors.Is(err, schema.ErrTableNotFound) {
				t.Fatalf("error = %v, want ErrTableNotFound", err)
			}
		})
	}
}

func TestDescribeTableAmbiguous(t *testing.T) {
	pool := testutil.Pool(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	// Create a same-named table in a second schema inside a transaction that is
	// rolled back, so the shared demo database is left untouched.
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	if _, err := tx.Exec(ctx, "CREATE TABLE internal.customers (id bigint PRIMARY KEY)"); err != nil {
		t.Fatal(err)
	}

	in := schema.NewInspector(tx, []string{"public", "internal"})

	_, err = in.DescribeTable(ctx, "", "customers")
	if !errors.Is(err, schema.ErrAmbiguousTable) {
		t.Fatalf("error = %v, want ErrAmbiguousTable", err)
	}

	got, err := in.DescribeTable(ctx, "internal", "customers")
	if err != nil {
		t.Fatal(err)
	}
	if got.Schema != "internal" || len(got.Columns) != 1 {
		t.Errorf("explicit schema resolved to %+v", got)
	}
}

func TestDescribeTableHidesReferencesToHiddenSchemas(t *testing.T) {
	pool := testutil.Pool(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	if _, err := tx.Exec(ctx, `CREATE TABLE public.payslips (
		id bigint PRIMARY KEY,
		salary_id bigint REFERENCES internal.employee_salaries (id))`); err != nil {
		t.Fatal(err)
	}

	hidden, err := schema.NewInspector(tx, []string{"public"}).DescribeTable(ctx, "", "payslips")
	if err != nil {
		t.Fatal(err)
	}
	if len(hidden.ForeignKeys) != 0 {
		t.Errorf("foreign key into hidden schema leaked: %+v", hidden.ForeignKeys)
	}

	visible, err := schema.NewInspector(tx, []string{"public", "internal"}).DescribeTable(ctx, "", "payslips")
	if err != nil {
		t.Fatal(err)
	}
	if len(visible.ForeignKeys) != 1 || visible.ForeignKeys[0].ReferencedSchema != "internal" {
		t.Errorf("foreign keys = %+v, want one into internal", visible.ForeignKeys)
	}
}

func TestDescribeTableRequiresName(t *testing.T) {
	in, ctx := newInspector(t, "public")
	if _, err := in.DescribeTable(ctx, "", "  "); err == nil {
		t.Error("blank table name: expected an error")
	}
}

func equalFK(a, b schema.ForeignKey) bool {
	return a.Name == b.Name &&
		slices.Equal(a.Columns, b.Columns) &&
		a.ReferencedSchema == b.ReferencedSchema &&
		a.ReferencedTable == b.ReferencedTable &&
		slices.Equal(a.ReferencedColumns, b.ReferencedColumns)
}
