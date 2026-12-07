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
	"strings"
	"syscall"
	"time"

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

	if len(os.Args) > 1 && os.Args[1] == "healthcheck" {
		os.Exit(healthcheck(ctx))
	}

	if err := run(ctx, logger); err != nil {
		logger.Error("server stopped", "error", err)
		os.Exit(1)
	}
}

// healthcheck implements `postgres-mcp-go healthcheck` for container
// healthchecks: it exits 0 when the HTTP server configured by the
// environment answers on /healthz. In stdio mode there is no endpoint to
// probe, so it reports success.
func healthcheck(ctx context.Context) int {
	if !strings.EqualFold(strings.TrimSpace(os.Getenv(config.EnvTransport)), config.TransportHTTP) {
		fmt.Println("healthcheck: stdio transport, nothing to probe")
		return 0
	}
	addr := strings.TrimSpace(os.Getenv(config.EnvHTTPAddr))
	if addr == "" {
		addr = config.DefaultHTTPAddr
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if err := httpserver.Probe(ctx, addr); err != nil {
		fmt.Fprintln(os.Stderr, "healthcheck:", err)
		return 1
	}
	fmt.Println("healthcheck: ok")
	return 0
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

	if err := checkRole(ctx, cfg, pool, logger); err != nil {
		return err
	}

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

// checkRole refuses a database role that could read files, write files or run
// programs on the database host: AI-written SQL such as
// SELECT pg_read_file('/etc/passwd') passes every read-only guardrail.
// PGMCP_ALLOW_PRIVILEGED_ROLE=true downgrades the refusal to a warning. A
// failed check is always a refusal.
func checkRole(ctx context.Context, cfg config.Config, pool database.Querier, logger *slog.Logger) error {
	err := database.CheckRole(ctx, pool)
	var priv *database.PrivilegedRoleError
	if !errors.As(err, &priv) {
		return err
	}
	if cfg.AllowPrivilegedRole {
		logger.Warn("starting with a privileged database role because "+config.EnvAllowPrivilegedRole+"=true; "+
			"AI-written queries can read server files and bypass read-only guardrails",
			"reasons", priv.Reasons)
		return nil
	}
	return fmt.Errorf("%w. Connect with a least-privileged role that is not a superuser and not a member of %s "+
		"(see \"Recommended: a read-only database role\" in the README), or set %s=true to start anyway",
		err, strings.Join(database.FileAccessRoles, ", "), config.EnvAllowPrivilegedRole)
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
	var lc net.ListenConfig
	ln, err := lc.Listen(ctx, "tcp", cfg.HTTPAddr)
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
