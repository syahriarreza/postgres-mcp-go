package database

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
)

// FileAccessRoles are the predefined PostgreSQL roles whose members can read
// or write files, or run programs, on the database host. A query such as
// SELECT pg_read_file('/etc/passwd') passes every read-only guardrail, so an
// AI-facing server must not run with them.
var FileAccessRoles = []string{"pg_read_server_files", "pg_write_server_files", "pg_execute_server_program"}

// Querier runs a query. *pgxpool.Pool and *pgx.Conn satisfy it.
type Querier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

// PrivilegedRoleError reports why the connected role is too powerful for a
// server that runs AI-written SQL.
type PrivilegedRoleError struct {
	// Reasons has one entry per problem, such as `role "admin" is a superuser`.
	Reasons []string
}

func (e *PrivilegedRoleError) Error() string {
	return "the database role is too powerful: " + strings.Join(e.Reasons, "; ")
}

// roleQuery inspects the session role (the login role) and the current role.
// Both matter: a query can switch between them with set_config('role', ...).
// pg_has_role(..., 'MEMBER') follows direct and indirect memberships, so a
// role that can SET ROLE to a superuser or a file access role counts too.
const roleQuery = `
SELECT r.rolname::text, r.rolsuper,
       ARRAY(SELECT g.rolname::text FROM pg_roles g
             WHERE g.oid <> r.oid AND g.rolsuper AND pg_has_role(r.oid, g.oid, 'MEMBER')
             ORDER BY g.rolname),
       ARRAY(SELECT g.rolname::text FROM pg_roles g
             WHERE g.rolname = ANY($1) AND pg_has_role(r.oid, g.oid, 'MEMBER')
             ORDER BY g.rolname)
FROM pg_roles r
WHERE r.rolname IN (session_user, current_user)
ORDER BY r.rolname`

// CheckRole returns a *PrivilegedRoleError when the role db is connected as
// is a superuser, or is a member of a superuser role or of one of
// FileAccessRoles. Any other error means the check itself failed; callers
// should treat that as a refusal too.
func CheckRole(ctx context.Context, db Querier) error {
	rows, err := db.Query(ctx, roleQuery, FileAccessRoles)
	if err != nil {
		return fmt.Errorf("check database role: %w", err)
	}
	type role struct {
		Name       string
		Super      bool
		SuperRoles []string
		FileRoles  []string
	}
	roles, err := pgx.CollectRows(rows, pgx.RowToStructByPos[role])
	if err != nil {
		return fmt.Errorf("check database role: %w", err)
	}
	if len(roles) == 0 {
		return errors.New("check database role: the connected role was not found in pg_roles")
	}

	var reasons []string
	for _, r := range roles {
		if r.Super {
			// A superuser can do everything; listing memberships adds nothing.
			reasons = append(reasons, fmt.Sprintf("role %q is a superuser", r.Name))
			continue
		}
		for _, g := range r.SuperRoles {
			reasons = append(reasons, fmt.Sprintf("role %q is a member of the superuser role %q", r.Name, g))
		}
		for _, g := range r.FileRoles {
			reasons = append(reasons, fmt.Sprintf("role %q is a member of %q", r.Name, g))
		}
	}
	if len(reasons) > 0 {
		return &PrivilegedRoleError{Reasons: reasons}
	}
	return nil
}
