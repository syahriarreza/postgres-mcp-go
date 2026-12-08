# postgres-mcp-go

[![CI](https://github.com/syahriarreza/postgres-mcp-go/actions/workflows/ci.yml/badge.svg)](https://github.com/syahriarreza/postgres-mcp-go/actions/workflows/ci.yml)

**Let Claude and other AI assistants answer questions from your PostgreSQL database, without giving them the power to change it.**

`postgres-mcp-go` is a read-only Model Context Protocol (MCP) server written in Go. Point it at a database and your team can ask things like *"Who were our top customers last quarter?"* in plain English. The AI explores the schema, writes the SQL and reads the result. Every query passes through several independent guardrails, so a confused or manipulated model cannot write, lock up or flood your database.

![Claude Code lists the tables of the demo store database, finds the top customers with one SQL query, then tries a DELETE and a DELETE hidden in a CTE, which are both rejected](docs/demo.gif)

*A real Claude Code session (`claude -p`) against the demo database: two business questions answered, two write attempts rejected. [How it was recorded](docs/demo.md#recording-the-gif).*

## Why

Connecting an AI assistant straight to a database is risky:

- **Writes.** A model can be talked into `DELETE`, `DROP` or `UPDATE`, or hide them in a comment, a second statement or a CTE.
- **Runaway queries.** One bad join can scan a production table for minutes.
- **Context flooding.** `SELECT *` on a large table returns more rows than anyone needs.
- **Over-exposure.** Payroll or credential tables should not even be visible.
- **No trail.** You cannot see what was asked of the database.

This server addresses each of these, in layers, so that no single check has to be perfect.

## What it does

| Tool | What the AI gets |
|------|------------------|
| `list_tables` | Tables and views in the allowed schemas, with approximate row counts and comments |
| `describe_table` | Columns, types, nullability, defaults, primary key and foreign keys of one table |
| `query` | Runs one read-only SQL query and returns column names and rows as JSON, with a `truncated` flag |

- **Two transports:** stdio for Claude Desktop and Claude Code on your machine, or streamable HTTP with a bearer token for a shared server on a VPS or in the cloud.
- **Small and fast:** a single static Go binary; the Docker image is about 6 MB, distroless and runs as a non-root user.
- **Tested against a real PostgreSQL:** integration tests, including attempts to bypass every guardrail, are part of the CI workflow and run with the race detector.

## Security model

Each layer works on its own. A query that slips past one is stopped by the next.

| # | Guardrail | What it stops | Enforced by |
|---|-----------|---------------|-------------|
| 1 | Statement allowlist | Anything that does not start with `SELECT`, `WITH`, `VALUES` or `TABLE`; multiple statements. Comments, string literals and dollar quoting are parsed, so they cannot hide a second statement. | Server |
| 2 | Single-statement protocol | Multiple statements, even if layer 1 were bypassed: queries use PostgreSQL's extended protocol, which accepts one statement per request. | PostgreSQL |
| 3 | Cursor wrapper | Data-modifying CTEs (`WITH d AS (DELETE ...) SELECT ...`) and `SELECT ... INTO`: every query runs as `DECLARE ... CURSOR FOR <query>`. | PostgreSQL |
| 4 | `READ ONLY` transaction | Any write that gets this far, including side effects such as `nextval()` and `SELECT ... FOR UPDATE`. | PostgreSQL |
| 5 | Always rolled back | Session changes: `SET` or `set_config()` inside a query never outlive it. | PostgreSQL |
| 6 | Statement timeout | Runaway queries: `SET LOCAL statement_timeout` (default 5s), with a client-side deadline as a backstop. | PostgreSQL + server |
| 7 | Row cap | Context flooding: at most `PGMCP_MAX_ROWS` rows (default 100) are fetched; the response says when the result was truncated. | PostgreSQL + server |
| 8 | Schema allowlist | Discovery of sensitive schemas: `list_tables` and `describe_table` only show `PGMCP_ALLOWED_SCHEMAS`; a hidden table looks exactly like a missing one. | Server |
| 9 | Audit log | Blind spots: every tool call is one JSON line on stderr with time, tool, duration, row count, SQL and error. Connection strings and tokens are never logged. | Server |
| 10 | HTTP authentication | Unauthenticated network access: HTTP mode requires a bearer token (compared in constant time) and refuses to start without one. Cross-origin browser requests and DNS rebinding are rejected. | Server |
| 11 | Privileged role check | Reading files or running programs on the database host: the server refuses to start when its role is a superuser or a member of `pg_read_server_files`, `pg_write_server_files` or `pg_execute_server_program`. See below. | Server + PostgreSQL catalog |

### Recommended: a read-only database role

Layers 1 to 10 protect the database from the AI. A dedicated role protects it from everything else, including tables you forgot to hide. Connect the server with a role that can only read what the AI should see:

```sql
CREATE ROLE mcp_reader LOGIN PASSWORD 'choose-a-strong-password';
ALTER ROLE mcp_reader SET default_transaction_read_only = on;
GRANT USAGE ON SCHEMA public TO mcp_reader;
GRANT SELECT ON ALL TABLES IN SCHEMA public TO mcp_reader;
ALTER DEFAULT PRIVILEGES IN SCHEMA public GRANT SELECT ON TABLES TO mcp_reader;
```

The demo stack uses exactly this role (see [`demo/initdb/03-readonly-role.sql`](demo/initdb/03-readonly-role.sql)).

**Why the server refuses powerful roles.** A query such as `SELECT pg_read_file('/etc/passwd')` is a plain `SELECT`: it passes the allowlist and works inside a `READ ONLY` transaction. Only the role can stop it. So at startup, before it serves any request, the server checks the PostgreSQL catalog (`pg_roles` and `pg_has_role`) for both the login role and the current role, and refuses to start if either one is a superuser, can switch to a superuser role, or is a direct or indirect member of `pg_read_server_files`, `pg_write_server_files` or `pg_execute_server_program`. The error names the offending role and membership. If you must run with such a role, for example against a disposable local database, set `PGMCP_ALLOW_PRIVILEGED_ROLE=true`: the server then starts and logs a warning on stderr.

### Know the limits

- `PGMCP_ALLOWED_SCHEMAS` filters what the discovery tools show. The `query` tool can still read any table the database role can read, so use `GRANT`s, as above, to make hidden data truly unreachable.
- A `READ ONLY` transaction does not block functions with side effects outside the database, such as `pg_terminate_backend()` or `dblink`, when the role is allowed to call them. A least-privileged role is the answer here as well.
- Query results are sent to the AI provider you use. Only expose data you are comfortable sharing with it.

## Quickstart

Requires Docker with Compose v2. This starts a demo store database (customers, products, orders) and the MCP server over HTTP on `127.0.0.1:8080`:

```sh
git clone https://github.com/syahriarreza/postgres-mcp-go.git
cd postgres-mcp-go
docker compose --profile app up -d --wait
curl http://127.0.0.1:8080/healthz
```

List the tools over MCP with plain `curl` (the demo token is `demo-token-change-me`):

```sh
mcp() { curl -s http://127.0.0.1:8080/mcp -H "Authorization: Bearer demo-token-change-me" \
  -H "Content-Type: application/json" -H "Accept: application/json, text/event-stream" "$@"; }
SESSION=$(mcp -D - -o /dev/null -d '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"curl","version":"1"}}}' \
  | awk 'tolower($1) == "mcp-session-id:" { print $2 }' | tr -d '\r')
mcp -H "Mcp-Session-Id: $SESSION" -d '{"jsonrpc":"2.0","method":"notifications/initialized"}'
mcp -H "Mcp-Session-Id: $SESSION" -d '{"jsonrpc":"2.0","id":2,"method":"tools/list"}'
```

Then connect Claude Code to it and ask a question:

```sh
claude mcp add --transport http postgres-demo http://127.0.0.1:8080/mcp \
  --header "Authorization: Bearer demo-token-change-me"
```

Stop everything with `docker compose --profile app down`. A scripted demo with sample questions is in [`docs/demo.md`](docs/demo.md).

## Connect your AI client

Install the binary (Go 1.25 or newer):

```sh
go install github.com/syahriarreza/postgres-mcp-go/cmd/postgres-mcp-go@latest
```

### Claude Desktop

Add the server to `claude_desktop_config.json` (macOS: `~/Library/Application Support/Claude/`, Windows: `%APPDATA%\Claude\`) and restart Claude Desktop. Use the full path of the binary, for example `~/go/bin/postgres-mcp-go` expanded to an absolute path.

```json
{
  "mcpServers": {
    "postgres": {
      "command": "/home/you/go/bin/postgres-mcp-go",
      "env": {
        "DATABASE_URL": "postgres://mcp_reader:password@localhost:5432/app?sslmode=disable",
        "PGMCP_ALLOWED_SCHEMAS": "public"
      }
    }
  }
}
```

### Claude Code

Over stdio, with the binary on your `PATH`:

```sh
claude mcp add postgres \
  -e DATABASE_URL="postgres://mcp_reader:password@localhost:5432/app?sslmode=disable" \
  -- postgres-mcp-go
```

Or against a server running in HTTP mode:

```sh
claude mcp add --transport http postgres https://mcp.example.internal/mcp \
  --header "Authorization: Bearer <your token>"
```

## Running as a shared HTTP server

Build the image and run it next to your database. Generate the token with `openssl rand -hex 32`, keep it secret and put TLS (a reverse proxy or load balancer) in front of the server when it leaves your private network.

```sh
docker build -t postgres-mcp-go .
docker run -d --name postgres-mcp -p 8080:8080 \
  -e DATABASE_URL="postgres://mcp_reader:password@db.internal:5432/app" \
  -e PGMCP_AUTH_TOKEN="$(openssl rand -hex 32)" \
  postgres-mcp-go
```

The image listens on `0.0.0.0:8080` in HTTP mode, serves MCP at `/mcp` and an unauthenticated liveness probe at `/healthz`, and includes a container healthcheck.

## Configuration

All settings are environment variables. See [`.env.example`](.env.example) for a template.

| Variable | Default | Description |
|----------|---------|-------------|
| `DATABASE_URL` | *(required)* | PostgreSQL connection string, URL or keyword/value form. Use a read-only role. |
| `PGMCP_ALLOWED_SCHEMAS` | `public` | Comma-separated schemas shown by `list_tables` and `describe_table`. |
| `PGMCP_MAX_ROWS` | `100` | Maximum rows returned by one `query` call. |
| `PGMCP_STATEMENT_TIMEOUT` | `5s` | Per-query timeout, as a Go duration such as `5s` or `1500ms`. |
| `PGMCP_TRANSPORT` | `stdio` | `stdio` or `http`. The Docker image sets `http`. |
| `PGMCP_HTTP_ADDR` | `127.0.0.1:8080` | Listen address in HTTP mode. The Docker image sets `0.0.0.0:8080`. |
| `PGMCP_AUTH_TOKEN` | *(none)* | Bearer token required in HTTP mode, at least 16 characters. |
| `PGMCP_INSECURE_NO_AUTH` | `false` | Set to `true` to run HTTP mode without a token. Local development only. |
| `PGMCP_ALLOW_PRIVILEGED_ROLE` | `false` | Set to `true` to start even though the database role is a superuser or can read files or run programs on the database host. Logs a warning. Not for production. |

Development and test variables:

| Variable | Default | Description |
|----------|---------|-------------|
| `PGMCP_TEST_DATABASE_URL` | demo database | Database used by the integration tests. They connect as the demo superuser to create throwaway roles, and start the server as the read-only role. |
| `PGMCP_TEST_REQUIRE_DB` | unset | Set to `1` to fail, instead of skip, integration tests when the database is unreachable. |
| `PGMCP_DEMO_PORT` | `55432` | Host port of the demo database in `docker-compose.yml`. |
| `PGMCP_APP_PORT` | `8080` | Host port of the MCP server in the compose `app` profile. |

## Development

Requires Go 1.25 or newer (the toolchain pinned in `go.mod` is downloaded automatically) and Docker.

```sh
docker compose up -d --wait          # demo database on 127.0.0.1:55432
go test ./...                        # integration tests skip when the database is down
PGMCP_TEST_REQUIRE_DB=1 go test ./...  # make a missing database a failure
docker compose down                  # the next start re-seeds the demo data
```

The tests cover each guardrail, including bypass attempts that skip the application checks and send writes straight into the read-only transaction, statement timeouts with `pg_sleep`, the read-only role (including `pg_read_file`), the privileged role check with throwaway roles, HTTP authentication, and end-to-end sessions over stdio and HTTP with the real binary. CI ([`.github/workflows/ci.yml`](.github/workflows/ci.yml)) runs `go vet`, `golangci-lint`, the full test suite with the race detector against a PostgreSQL service container, and a Docker build.

```text
cmd/postgres-mcp-go   entry point: configuration, transports, healthcheck command
internal/config       environment configuration
internal/database     connection pool
internal/schema       list_tables and describe_table (catalog queries)
internal/query        the query tool and its guardrails
internal/server       MCP tool wiring and audit log
internal/httpserver   streamable HTTP transport, authentication, health probe
demo/initdb           demo schema, seed data and the read-only role
```

## License

[MIT](LICENSE)
