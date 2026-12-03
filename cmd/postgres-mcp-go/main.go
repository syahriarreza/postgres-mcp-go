// Command postgres-mcp-go is a read-only Model Context Protocol server that
// lets AI assistants explore and query a PostgreSQL database safely.
//
// It speaks MCP over stdio, which is how Claude Desktop, Claude Code and most
// other MCP clients launch local servers. Configuration is read from the
// environment; see .env.example.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/syahriarreza/postgres-mcp-go/internal/config"
	"github.com/syahriarreza/postgres-mcp-go/internal/database"
	"github.com/syahriarreza/postgres-mcp-go/internal/schema"
	"github.com/syahriarreza/postgres-mcp-go/internal/server"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

func main() {
	// Logs go to stderr: stdout carries the MCP protocol.
	logger := slog.New(slog.NewTextHandler(os.Stderr, nil))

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

	srv := server.New(schema.NewInspector(pool, cfg.AllowedSchemas), version)

	logger.Info("serving MCP over stdio", "version", version, "allowed_schemas", cfg.AllowedSchemas)
	err = srv.Run(ctx, &mcp.StdioTransport{})
	if errors.Is(err, context.Canceled) {
		return nil // interrupted by a signal: a normal shutdown
	}
	return err
}
