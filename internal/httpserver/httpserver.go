// Package httpserver serves the MCP server over the streamable HTTP
// transport, for deployments where several people or agents share one server
// running on a VPS or in the cloud.
//
// The MCP endpoint always requires a bearer token unless authentication was
// explicitly disabled for local development. The health endpoint is public so
// that load balancers and container healthchecks can reach it.
package httpserver

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"time"

	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Paths served by the Handler.
const (
	MCPPath    = "/mcp"
	HealthPath = "/healthz"
)

const (
	// sessionTimeout closes MCP sessions that have been idle this long.
	sessionTimeout = 30 * time.Minute
	// shutdownTimeout bounds the graceful shutdown before connections are
	// closed forcibly (long-lived SSE streams never become idle).
	shutdownTimeout = 10 * time.Second
)

// ErrNoToken is returned by Handler when no token is configured and
// authentication was not explicitly disabled.
var ErrNoToken = errors.New("a bearer token is required unless authentication is explicitly disabled")

// Options configures the HTTP handler.
type Options struct {
	// Token is the bearer token clients must send in the Authorization
	// header.
	Token string
	// Insecure allows an empty Token, serving MCP without authentication.
	// It is meant for local development only.
	Insecure bool
	// Logger receives transport-level logs. Nil discards them.
	Logger *slog.Logger
}

// Handler returns the HTTP handler serving srv at MCPPath and a liveness
// probe at HealthPath.
//
// Besides the bearer token, the MCP endpoint keeps the go-sdk DNS rebinding
// protection and adds cross-origin request protection, so a web page in the
// user's browser cannot drive a server listening on localhost.
func Handler(srv *mcp.Server, opts Options) (http.Handler, error) {
	if opts.Token == "" && !opts.Insecure {
		return nil, ErrNoToken
	}

	var mcpHandler http.Handler = mcp.NewStreamableHTTPHandler(
		func(*http.Request) *mcp.Server { return srv },
		&mcp.StreamableHTTPOptions{Logger: opts.Logger, SessionTimeout: sessionTimeout},
	)
	mcpHandler = http.NewCrossOriginProtection().Handler(mcpHandler)
	if opts.Token != "" {
		mcpHandler = auth.RequireBearerToken(staticToken(opts.Token), &auth.RequireBearerTokenOptions{
			// A static token has no expiry of its own; it is rotated by
			// changing the configuration.
			AllowMissingExpiration: true,
		})(mcpHandler)
	}

	mux := http.NewServeMux()
	mux.Handle(MCPPath, mcpHandler)
	mux.HandleFunc("GET "+HealthPath, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = io.WriteString(w, "ok\n")
	})
	return mux, nil
}

// staticToken verifies a bearer token against want in constant time. Both
// sides are hashed first so the comparison does not reveal the token length.
func staticToken(want string) auth.TokenVerifier {
	wantSum := sha256.Sum256([]byte(want))
	return func(_ context.Context, got string, _ *http.Request) (*auth.TokenInfo, error) {
		gotSum := sha256.Sum256([]byte(got))
		if subtle.ConstantTimeCompare(gotSum[:], wantSum[:]) != 1 {
			return nil, auth.ErrInvalidToken
		}
		// All holders of the shared token are the same principal; the
		// UserID still binds each MCP session to an authenticated caller.
		return &auth.TokenInfo{UserID: "token"}, nil
	}
}

// Serve serves h on ln until ctx is cancelled, then shuts down gracefully.
func Serve(ctx context.Context, ln net.Listener, h http.Handler, logger *slog.Logger) error {
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	srv := &http.Server{
		Handler:           h,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       2 * time.Minute,
		ErrorLog:          slog.NewLogLogger(logger.Handler(), slog.LevelWarn),
	}

	errc := make(chan error, 1)
	go func() { errc <- srv.Serve(ln) }()

	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		_ = srv.Close() // streams still open after the grace period
	}
	if err := <-errc; !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// Probe checks the health endpoint of a server listening on addr, the value
// of PGMCP_HTTP_ADDR. A wildcard host such as 0.0.0.0 is probed on loopback.
// It backs the `healthcheck` command used by container healthchecks, since
// the runtime image has no shell, curl or wget.
func Probe(ctx context.Context, addr string) error {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("invalid listen address %q: %w", addr, err)
	}
	if ip := net.ParseIP(host); host == "" || ip != nil && ip.IsUnspecified() {
		host = "127.0.0.1"
	}
	url := "http://" + net.JoinHostPort(host, port) + HealthPath

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s returned %s", url, resp.Status)
	}
	return nil
}
