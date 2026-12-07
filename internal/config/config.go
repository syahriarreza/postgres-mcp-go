// Package config loads server configuration from environment variables.
//
// Configuration is intentionally environment-only (12-factor style): it keeps
// credentials out of command lines and process listings, and it maps directly
// onto how MCP clients such as Claude Desktop pass settings to stdio servers.
package config

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Environment variable names understood by the server.
const (
	EnvDatabaseURL      = "DATABASE_URL"
	EnvAllowedSchemas   = "PGMCP_ALLOWED_SCHEMAS"
	EnvMaxRows          = "PGMCP_MAX_ROWS"
	EnvStatementTimeout = "PGMCP_STATEMENT_TIMEOUT"
	EnvTransport        = "PGMCP_TRANSPORT"
	EnvHTTPAddr         = "PGMCP_HTTP_ADDR"
	EnvAuthToken        = "PGMCP_AUTH_TOKEN" //nolint:gosec // G101: an environment variable name, not a credential
	EnvInsecureNoAuth   = "PGMCP_INSECURE_NO_AUTH"

	EnvAllowPrivilegedRole = "PGMCP_ALLOW_PRIVILEGED_ROLE"
)

// Transports the server can speak.
const (
	TransportStdio = "stdio"
	TransportHTTP  = "http"
)

// Defaults applied when the corresponding variable is unset or empty.
const (
	DefaultMaxRows          = 100
	DefaultStatementTimeout = 5 * time.Second
	DefaultTransport        = TransportStdio
	DefaultHTTPAddr         = "127.0.0.1:8080"
)

// MinAuthTokenLength is the shortest bearer token accepted in HTTP mode.
const MinAuthTokenLength = 16

// DefaultAllowedSchemas is used when PGMCP_ALLOWED_SCHEMAS is unset or empty.
var DefaultAllowedSchemas = []string{"public"}

// Config holds the runtime configuration of the server.
type Config struct {
	// DatabaseURL is a PostgreSQL connection string in URL or keyword/value
	// form, as accepted by pgx.
	DatabaseURL string

	// AllowedSchemas lists the schemas whose objects may be exposed to MCP
	// clients. Objects in any other schema are invisible to the tools.
	AllowedSchemas []string

	// MaxRows caps the number of rows the query tool returns per call.
	MaxRows int

	// StatementTimeout bounds how long a single query may run on the server.
	StatementTimeout time.Duration

	// Transport is TransportStdio or TransportHTTP.
	Transport string

	// HTTPAddr is the listen address in HTTP mode, e.g. "0.0.0.0:8080".
	HTTPAddr string

	// AuthToken is the bearer token HTTP clients must present. It is
	// required in HTTP mode unless InsecureNoAuth is set.
	AuthToken string

	// InsecureNoAuth disables authentication in HTTP mode. It is meant for
	// local development only and has no effect when AuthToken is set.
	InsecureNoAuth bool

	// AllowPrivilegedRole lets the server start even though its database role
	// is a superuser or may read files or run programs on the database host.
	// The server refuses such a role by default.
	AllowPrivilegedRole bool
}

// Load reads the configuration from the process environment.
func Load() (Config, error) {
	return FromLookup(os.LookupEnv)
}

// FromLookup builds a Config using lookup to resolve environment variables.
// It exists so tests can supply an environment without mutating the process.
func FromLookup(lookup func(string) (string, bool)) (Config, error) {
	var cfg Config
	var errs []error

	cfg.DatabaseURL = get(lookup, EnvDatabaseURL)
	if cfg.DatabaseURL == "" {
		errs = append(errs, fmt.Errorf("%s is required", EnvDatabaseURL))
	}

	schemas, err := parseSchemas(get(lookup, EnvAllowedSchemas))
	if err != nil {
		errs = append(errs, fmt.Errorf("%s: %w", EnvAllowedSchemas, err))
	}
	cfg.AllowedSchemas = schemas

	if cfg.MaxRows, err = parseMaxRows(get(lookup, EnvMaxRows)); err != nil {
		errs = append(errs, fmt.Errorf("%s: %w", EnvMaxRows, err))
	}
	if cfg.StatementTimeout, err = parseTimeout(get(lookup, EnvStatementTimeout)); err != nil {
		errs = append(errs, fmt.Errorf("%s: %w", EnvStatementTimeout, err))
	}

	errs = append(errs, parseTransport(lookup, &cfg)...)

	if cfg.AllowPrivilegedRole, err = parseBool(get(lookup, EnvAllowPrivilegedRole)); err != nil {
		errs = append(errs, fmt.Errorf("%s: %w", EnvAllowPrivilegedRole, err))
	}

	if err := errors.Join(errs...); err != nil {
		return Config{}, fmt.Errorf("invalid configuration: %w", err)
	}
	return cfg, nil
}

func get(lookup func(string) (string, bool), key string) string {
	v, _ := lookup(key)
	return strings.TrimSpace(v)
}

// parseSchemas parses a comma-separated schema list, trimming whitespace and
// removing duplicates while preserving order.
func parseSchemas(raw string) ([]string, error) {
	if raw == "" {
		return slices.Clone(DefaultAllowedSchemas), nil
	}
	var out []string
	for _, part := range strings.Split(raw, ",") {
		name := strings.TrimSpace(part)
		if name == "" {
			return nil, fmt.Errorf("empty schema name in %q", raw)
		}
		if !slices.Contains(out, name) {
			out = append(out, name)
		}
	}
	return out, nil
}

func parseMaxRows(raw string) (int, error) {
	if raw == "" {
		return DefaultMaxRows, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 1 {
		return 0, fmt.Errorf("must be a positive integer, got %q", raw)
	}
	return n, nil
}

// parseTimeout parses a Go duration such as "5s" or "1500ms".
func parseTimeout(raw string) (time.Duration, error) {
	if raw == "" {
		return DefaultStatementTimeout, nil
	}
	d, err := time.ParseDuration(raw)
	if err != nil || d < time.Millisecond {
		return 0, fmt.Errorf("must be a duration of at least 1ms such as 5s or 1500ms, got %q", raw)
	}
	return d, nil
}

// parseBool parses an optional boolean; empty means false.
func parseBool(raw string) (bool, error) {
	if raw == "" {
		return false, nil
	}
	v, err := strconv.ParseBool(raw)
	if err != nil {
		return false, fmt.Errorf("must be true or false, got %q", raw)
	}
	return v, nil
}

// parseTransport fills the transport settings. HTTP mode without a token is
// rejected unless authentication was explicitly disabled, so a server is
// never exposed on the network unauthenticated by accident.
func parseTransport(lookup func(string) (string, bool), cfg *Config) []error {
	var errs []error

	cfg.Transport = strings.ToLower(get(lookup, EnvTransport))
	switch cfg.Transport {
	case "":
		cfg.Transport = DefaultTransport
	case TransportStdio, TransportHTTP:
	default:
		errs = append(errs, fmt.Errorf("%s: must be %q or %q, got %q", EnvTransport, TransportStdio, TransportHTTP, cfg.Transport))
	}

	cfg.HTTPAddr = get(lookup, EnvHTTPAddr)
	if cfg.HTTPAddr == "" {
		cfg.HTTPAddr = DefaultHTTPAddr
	}

	// The token itself is never included in error messages.
	cfg.AuthToken = get(lookup, EnvAuthToken)
	var err error
	if cfg.InsecureNoAuth, err = parseBool(get(lookup, EnvInsecureNoAuth)); err != nil {
		errs = append(errs, fmt.Errorf("%s: %w", EnvInsecureNoAuth, err))
	}

	if cfg.Transport != TransportHTTP {
		return errs
	}
	switch {
	case cfg.AuthToken != "" && len(cfg.AuthToken) < MinAuthTokenLength:
		errs = append(errs, fmt.Errorf("%s must be at least %d characters; generate one with `openssl rand -hex 32`",
			EnvAuthToken, MinAuthTokenLength))
	case cfg.AuthToken == "" && !cfg.InsecureNoAuth:
		errs = append(errs, fmt.Errorf("%s is required when %s=http; set %s=true only for local development",
			EnvAuthToken, EnvTransport, EnvInsecureNoAuth))
	}
	return errs
}
