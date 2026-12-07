package database_test

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/syahriarreza/postgres-mcp-go/internal/database"
	"github.com/syahriarreza/postgres-mcp-go/internal/testutil"
)

func TestCheckRoleRejectsSuperuser(t *testing.T) {
	pool := testutil.Pool(t) // the demo superuser pgmcp
	err := database.CheckRole(t.Context(), pool)
	var priv *database.PrivilegedRoleError
	if !errors.As(err, &priv) {
		t.Fatalf("CheckRole as superuser = %v, want *PrivilegedRoleError", err)
	}
	if !slices.Contains(priv.Reasons, `role "pgmcp" is a superuser`) {
		t.Errorf("reasons = %q, want the superuser reason", priv.Reasons)
	}
}

func TestCheckRoleAcceptsReadOnlyRole(t *testing.T) {
	testutil.RequireDatabase(t)
	dsn, err := testutil.ReaderDatabaseURL()
	if err != nil {
		t.Fatal(err)
	}
	if err := database.CheckRole(t.Context(), connectAs(t, dsn)); err != nil {
		t.Fatalf("CheckRole as %s = %v, want nil", testutil.ReaderUser, err)
	}
}

// TestCheckRoleRejectsDangerousMemberships logs in as throwaway roles that
// gain dangerous privileges through role membership, directly or through an
// intermediate group role.
func TestCheckRoleRejectsDangerousMemberships(t *testing.T) {
	admin := testutil.Pool(t)

	for _, fileRole := range database.FileAccessRoles {
		t.Run("direct "+fileRole, func(t *testing.T) {
			login := tempRole(t, admin, "LOGIN", fileRole)
			wantReasons(t, connectAs(t, login.dsn), fmt.Sprintf("role %q is a member of %q", login.name, fileRole))
		})
	}

	t.Run("indirect through a group", func(t *testing.T) {
		group := tempRole(t, admin, "NOLOGIN", "pg_execute_server_program")
		login := tempRole(t, admin, "LOGIN", group.name)
		wantReasons(t, connectAs(t, login.dsn), fmt.Sprintf("role %q is a member of %q", login.name, "pg_execute_server_program"))
	})

	t.Run("member of a superuser role", func(t *testing.T) {
		super := tempRole(t, admin, "NOLOGIN SUPERUSER", "")
		login := tempRole(t, admin, "LOGIN", super.name)
		wantReasons(t, connectAs(t, login.dsn), fmt.Sprintf("role %q is a member of the superuser role %q", login.name, super.name))
	})

	t.Run("harmless membership", func(t *testing.T) {
		login := tempRole(t, admin, "LOGIN", "pg_read_all_stats")
		if err := database.CheckRole(t.Context(), connectAs(t, login.dsn)); err != nil {
			t.Errorf("CheckRole = %v, want nil for a pg_read_all_stats member", err)
		}
	})
}

func wantReasons(t *testing.T, db database.Querier, want string) {
	t.Helper()
	err := database.CheckRole(t.Context(), db)
	var priv *database.PrivilegedRoleError
	if !errors.As(err, &priv) {
		t.Fatalf("CheckRole = %v, want *PrivilegedRoleError", err)
	}
	if !slices.Contains(priv.Reasons, want) {
		t.Errorf("reasons = %q, want %q", priv.Reasons, want)
	}
	if !strings.Contains(err.Error(), want) {
		t.Errorf("error %q does not contain %q", err, want)
	}
}

type role struct{ name, dsn string }

// tempRole creates a uniquely named role with the given attributes (such as
// "LOGIN" or "NOLOGIN SUPERUSER"), optionally as a member of memberOf, and
// drops it when the test ends. LOGIN roles get a password and a DSN.
func tempRole(t *testing.T, admin *pgxpool.Pool, attrs, memberOf string) role {
	t.Helper()
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	r := role{name: "pgmcp_test_" + hex.EncodeToString(b)}
	password := hex.EncodeToString(b)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	login := strings.HasPrefix(attrs, "LOGIN")
	ident := pgx.Identifier{r.name}.Sanitize()
	stmt := "CREATE ROLE " + ident + " " + attrs
	if login {
		stmt += " PASSWORD '" + password + "'"
	}
	if memberOf != "" {
		stmt += " IN ROLE " + pgx.Identifier{memberOf}.Sanitize()
	}
	if _, err := admin.Exec(ctx, stmt); err != nil {
		t.Fatalf("create role: %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		// Sessions of the role are closed by connectAs's cleanup, which runs
		// first (cleanups run last in, first out).
		if _, err := admin.Exec(ctx, "DROP ROLE "+ident); err != nil {
			t.Errorf("drop role %s: %v", r.name, err)
		}
	})

	if login {
		dsn, err := testutil.DatabaseURLAs(r.name, password)
		if err != nil {
			t.Fatal(err)
		}
		r.dsn = dsn
	}
	return r
}

func connectAs(t *testing.T, dsn string) *pgxpool.Pool {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	pool, err := database.Connect(ctx, dsn)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(pool.Close)
	return pool
}
