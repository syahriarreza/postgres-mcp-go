package query

import (
	"errors"
	"strings"
	"testing"
)

func TestCheckAllowsReadOnlyQueries(t *testing.T) {
	tests := []struct {
		name, sql, want string
	}{
		{"select", "SELECT 1", "SELECT 1"},
		{"lower case and whitespace", "  select *\n from customers  \n", "select *\n from customers"},
		{"trailing semicolons", "SELECT 1;  ; \n", "SELECT 1"},
		{"leading comments", "-- top customers\n/* report */ SELECT 1", "SELECT 1"},
		{"trailing comment after semicolon", "SELECT 1; -- done", "SELECT 1"},
		{"cte", "WITH t AS (SELECT 1 AS x) SELECT x FROM t", "WITH t AS (SELECT 1 AS x) SELECT x FROM t"},
		{"values", "VALUES (1), (2)", "VALUES (1), (2)"},
		{"table", "TABLE customers", "TABLE customers"},
		{"parenthesized", "(SELECT 1) UNION (SELECT 2)", "(SELECT 1) UNION (SELECT 2)"},
		{"semicolon in string", "SELECT 'a;b' AS s", "SELECT 'a;b' AS s"},
		{"doubled quote", "SELECT 'it''s; DROP TABLE x' AS s", "SELECT 'it''s; DROP TABLE x' AS s"},
		{"escape string", `SELECT E'\'; DROP TABLE x; --' AS s`, `SELECT E'\'; DROP TABLE x; --' AS s`},
		{"dollar quoted", "SELECT $$; DELETE FROM x;$$ AS s", "SELECT $$; DELETE FROM x;$$ AS s"},
		{"tagged dollar quote", "SELECT $q$ $$; $q$ AS s", "SELECT $q$ $$; $q$ AS s"},
		{"quoted identifier", `SELECT 1 AS "x;y"`, `SELECT 1 AS "x;y"`},
		{"semicolon in comment", "SELECT 1 /* ; DROP TABLE x */", "SELECT 1"},
		{"nested comment", "SELECT /* a /* b; */ still a comment; */ 1", "SELECT /* a /* b; */ still a comment; */ 1"},
		{"dollar in identifier", "SELECT a$b FROM t", "SELECT a$b FROM t"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Check(tt.sql)
			if err != nil {
				t.Fatalf("Check(%q) error: %v", tt.sql, err)
			}
			if got != tt.want {
				t.Errorf("Check(%q) = %q, want %q", tt.sql, got, tt.want)
			}
		})
	}
}

func TestCheckRejects(t *testing.T) {
	tests := []struct {
		name, sql, wantMsg string
	}{
		// Writes and DDL.
		{"insert", "INSERT INTO customers (email) VALUES ('x')", "got INSERT"},
		{"update", "update customers set email = 'x'", "got UPDATE"},
		{"delete", "DELETE FROM customers", "got DELETE"},
		{"merge", "MERGE INTO t USING s ON true WHEN MATCHED THEN DELETE", "got MERGE"},
		{"drop", "DROP TABLE customers", "got DROP"},
		{"create", "CREATE TABLE t (id int)", "got CREATE"},
		{"alter", "ALTER TABLE customers ADD COLUMN x int", "got ALTER"},
		{"truncate", "TRUNCATE customers", "got TRUNCATE"},
		{"grant", "GRANT ALL ON customers TO public", "got GRANT"},
		{"copy", "COPY customers TO '/tmp/x'", "got COPY"},
		{"transaction control", "COMMIT", "got COMMIT"},
		{"set", "SET statement_timeout = 0", "got SET"},
		{"do block", "DO $$ BEGIN DELETE FROM customers; END $$", "got DO"},
		{"explain", "EXPLAIN ANALYZE DELETE FROM customers", "got EXPLAIN"},
		{"not a keyword", "'x'", "does not start with a keyword"},

		// Multiple statements, including attempts to hide them.
		{"two statements", "SELECT 1; DROP TABLE customers", "multiple statements"},
		{"two selects", "SELECT 1; SELECT 2", "multiple statements"},
		{"after line comment", "SELECT 1 -- harmless\n; DELETE FROM customers", "multiple statements"},
		{"after closed block comment", "SELECT 1 /* x */; DELETE FROM customers", "multiple statements"},
		{"after string", "SELECT 'a'';'; DELETE FROM customers", "multiple statements"},
		{"after dollar quote", "SELECT $$x$$; DELETE FROM customers", "multiple statements"},

		// Hiding the real statement behind comments.
		{"select in comment", "/* SELECT */ DELETE FROM customers", "got DELETE"},
		{"select in line comment", "-- SELECT\nDROP TABLE customers", "got DROP"},
		{"nested comment trick", "/* /* */ SELECT */ DELETE FROM customers", "got DELETE"},

		// Malformed input is rejected rather than guessed at.
		{"empty", "", "empty"},
		{"only comments", "-- nothing\n/* here */ ;", "empty"},
		{"unterminated string", "SELECT 'abc", "unterminated string"},
		{"unterminated escape string", `SELECT E'abc\'`, "unterminated string"},
		{"unterminated identifier", `SELECT "abc`, "unterminated quoted identifier"},
		{"unterminated comment", "SELECT 1 /* /* */", "unterminated block comment"},
		{"unterminated dollar quote", "SELECT $x$ abc $$", "unterminated dollar-quoted"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Check(tt.sql)
			if err == nil {
				t.Fatalf("Check(%q) = %q, want an error", tt.sql, got)
			}
			if !errors.Is(err, ErrNotAllowed) {
				t.Errorf("error %v does not wrap ErrNotAllowed", err)
			}
			if !strings.Contains(err.Error(), tt.wantMsg) {
				t.Errorf("error = %q, want it to contain %q", err, tt.wantMsg)
			}
		})
	}
}
