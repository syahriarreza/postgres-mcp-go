package database_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/syahriarreza/postgres-mcp-go/internal/database"
	"github.com/syahriarreza/postgres-mcp-go/internal/testutil"
)

func TestConnectRejectsInvalidURL(t *testing.T) {
	_, err := database.Connect(context.Background(), "postgres://%zz")
	if err == nil || !strings.Contains(err.Error(), "parse database url") {
		t.Fatalf("error = %v, want a parse error", err)
	}
}

func TestConnectReadsDemoData(t *testing.T) {
	pool := testutil.Pool(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	var appName string
	if err := pool.QueryRow(ctx, "SELECT current_setting('application_name')").Scan(&appName); err != nil {
		t.Fatalf("read application_name: %v", err)
	}
	if appName != database.ApplicationName {
		t.Errorf("application_name = %q, want %q", appName, database.ApplicationName)
	}

	// A join across all relations proves the seed data is present and consistent.
	rows, err := pool.Query(ctx, `
		SELECT c.email, o.id, count(oi.*), sum(oi.quantity * oi.unit_price)
		FROM customers c
		JOIN orders o       ON o.customer_id = c.id
		JOIN order_items oi ON oi.order_id   = o.id
		JOIN products p     ON p.id          = oi.product_id
		GROUP BY c.email, o.id
		ORDER BY o.id
		LIMIT 5`)
	if err != nil {
		t.Fatalf("query demo data: %v", err)
	}
	defer rows.Close()

	n := 0
	for rows.Next() {
		var (
			email      string
			orderID    int64
			itemCount  int64
			orderTotal float64
		)
		if err := rows.Scan(&email, &orderID, &itemCount, &orderTotal); err != nil {
			t.Fatalf("scan row: %v", err)
		}
		if !strings.Contains(email, "@") || itemCount == 0 || orderTotal <= 0 {
			t.Errorf("unexpected row: email=%q order=%d items=%d total=%.2f", email, orderID, itemCount, orderTotal)
		}
		n++
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate rows: %v", err)
	}
	if n == 0 {
		t.Fatal("demo database returned no orders; is the seed data loaded?")
	}
}
