# postgres-mcp-go

A read-only [Model Context Protocol](https://modelcontextprotocol.io) server, written in Go, that lets AI assistants such as Claude explore and query a PostgreSQL database safely.

> Work in progress.

## Development

Requires Go 1.25+ (older Go versions download the toolchain pinned in `go.mod` automatically) and Docker.

```sh
docker compose up -d --wait   # demo database on localhost:55432
go test ./...                 # integration tests skip when the database is down
```

Configuration is read from environment variables; see [`.env.example`](.env.example).

## License

[MIT](LICENSE)
