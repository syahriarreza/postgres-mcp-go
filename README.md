# postgres-mcp-go

A read-only [Model Context Protocol](https://modelcontextprotocol.io) server, written in Go, that lets AI assistants such as Claude explore and query a PostgreSQL database safely.

> Work in progress.

## Tools

| Tool | Purpose |
|------|---------|
| `list_tables` | Tables and views in the allowed schemas, with approximate row counts |
| `describe_table` | Columns, types, nullability, defaults, primary key and foreign keys of a table |
| `query` | Runs one read-only SQL query and returns columns and rows as JSON |

`query` is guarded in layers: a statement allowlist that sees through comments and string literals, a `READ ONLY` transaction that is always rolled back, `SET LOCAL statement_timeout` (`PGMCP_STATEMENT_TIMEOUT`, default 5s) and a row cap (`PGMCP_MAX_ROWS`, default 100). Every tool call is logged to stderr as JSON. For production, also connect with a role that only has `SELECT` privileges.

Only schemas listed in `PGMCP_ALLOWED_SCHEMAS` (default `public`) are visible; a hidden table looks exactly like a missing one.

## Development

Requires Go 1.25+ (older Go versions download the toolchain pinned in `go.mod` automatically) and Docker.

```sh
docker compose up -d --wait   # demo database on localhost:55432
go test ./...                 # integration tests skip when the database is down
```

Configuration is read from environment variables; see [`.env.example`](.env.example).

## License

[MIT](LICENSE)
