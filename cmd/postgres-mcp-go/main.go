// Command postgres-mcp-go is a read-only Model Context Protocol server that
// lets AI assistants explore and query a PostgreSQL database safely.
//
// By default it speaks MCP over stdio, which is how Claude Desktop, Claude Code
// and most other MCP clients launch local servers. With PGMCP_TRANSPORT=http it
// serves the streamable HTTP transport at /mcp behind a bearer token instead.
// Configuration is read from the environment; see .env.example.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"syscall"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/syahriarreza/postgres-mcp-go/internal/config"
	"github.com/syahriarreza/postgres-mcp-go/internal/database"
	"github.com/syahriarreza/postgres-mcp-go/internal/httpserver"
	"github.com/syahriarreza/postgres-mcp-go/internal/query"
	"github.com/syahriarreza/postgres-mcp-go/internal/schema"
	"github.com/syahriarreza/postgres-mcp-go/internal/server"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

func main() {
	// Logs go to stderr as JSON: stdout carries the MCP protocol, and
	// structured records are easy to ship to a log pipeline.
	logger := slog.New(slog.NewJSONHandler(os.Stderr, nil))

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := run(ctx, logger); err != nil {
		logger.Error("server stopped", "error", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, logger *slog.Logger) error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}

	pool, err := database.Connect(ctx, cfg.DatabaseURL)
	if err != nil {
		return fmt.Errorf("database: %w", err)
	}
	defer pool.Close()

	srv := server.New(server.Options{
		Inspector: schema.NewInspector(pool, cfg.AllowedSchemas),
		Query:     query.NewRunner(pool, cfg.MaxRows, cfg.StatementTimeout),
		Logger:    logger,
		Version:   version,
	})

	// Never log the token or the DSN.
	logger = logger.With("version", version, "transport", cfg.Transport)
	logger.Info("starting", "allowed_schemas", cfg.AllowedSchemas,
		"max_rows", cfg.MaxRows, "statement_timeout", cfg.StatementTimeout.String())

	if cfg.Transport == config.TransportHTTP {
		return serveHTTP(ctx, cfg, srv, logger)
	}
	err = srv.Run(ctx, &mcp.StdioTransport{})
	if errors.Is(err, context.Canceled) {
		return nil // interrupted by a signal: a normal shutdown
	}
	return err
}

func serveHTTP(ctx context.Context, cfg config.Config, srv *mcp.Server, logger *slog.Logger) error {
	h, err := httpserver.Handler(srv, httpserver.Options{
		Token:    cfg.AuthToken,
		Insecure: cfg.InsecureNoAuth,
		Logger:   logger,
	})
	if err != nil {
		return err
	}
	ln, err := net.Listen("tcp", cfg.HTTPAddr)
	if err != nil {
		return err
	}
	if cfg.AuthToken == "" {
		logger.Warn("authentication is DISABLED (" + config.EnvInsecureNoAuth + "); never expose this server beyond your machine")
	}
	logger.Info("serving MCP over streamable HTTP", "addr", ln.Addr().String(),
		"mcp_path", httpserver.MCPPath, "health_path", httpserver.HealthPath, "auth", cfg.AuthToken != "")
	return httpserver.Serve(ctx, ln, h, logger)
}
