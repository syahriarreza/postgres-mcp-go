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
	"strings"
)

// Environment variable names understood by the server.
const (
	EnvDatabaseURL    = "DATABASE_URL"
	EnvAllowedSchemas = "PGMCP_ALLOWED_SCHEMAS"
)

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
