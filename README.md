# postgres-mcp-go

A read-only [Model Context Protocol](https://modelcontextprotocol.io) server, written in Go, that lets AI assistants such as Claude explore and query a PostgreSQL database safely.

> Work in progress.

## Tools

| Tool | Purpose |
|------|---------|
| `list_tables` | Tables and views in the allowed schemas, with approximate row counts |
| `describe_table` | Columns, types, nullability, defaults, primary key and foreign keys of a table |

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
