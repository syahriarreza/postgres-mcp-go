package config

import (
	"slices"
	"strings"
	"testing"
	"time"
)

func lookupFrom(env map[string]string) func(string) (string, bool) {
	return func(key string) (string, bool) {
		v, ok := env[key]
		return v, ok
	}
}

func TestFromLookup(t *testing.T) {
	const dsn = "postgres://user:pass@localhost:5432/app"

	tests := []struct {
		name        string
		env         map[string]string
		wantSchemas []string
		wantErr     string
	}{
		{
			name:        "defaults",
			env:         map[string]string{EnvDatabaseURL: dsn},
			wantSchemas: []string{"public"},
		},
		{
			name: "custom schemas are trimmed and deduplicated",
			env: map[string]string{
				EnvDatabaseURL:    dsn,
				EnvAllowedSchemas: " sales , public,sales ",
			},
			wantSchemas: []string{"sales", "public"},
		},
		{
			name:    "missing database url",
			env:     map[string]string{},
			wantErr: EnvDatabaseURL + " is required",
		},
		{
			name:    "blank database url",
			env:     map[string]string{EnvDatabaseURL: "   "},
			wantErr: EnvDatabaseURL + " is required",
		},
		{
			name: "empty schema entry",
			env: map[string]string{
				EnvDatabaseURL:    dsn,
				EnvAllowedSchemas: "public,,sales",
			},
			wantErr: "empty schema name",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg, err := FromLookup(lookupFrom(tt.env))
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("error = %v, want it to contain %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if cfg.DatabaseURL != dsn {
				t.Errorf("DatabaseURL = %q, want %q", cfg.DatabaseURL, dsn)
			}
			if !slices.Equal(cfg.AllowedSchemas, tt.wantSchemas) {
				t.Errorf("AllowedSchemas = %v, want %v", cfg.AllowedSchemas, tt.wantSchemas)
			}
		})
	}
}

func TestDefaultsAreNotShared(t *testing.T) {
	cfg, err := FromLookup(lookupFrom(map[string]string{EnvDatabaseURL: "postgres://x"}))
	if err != nil {
		t.Fatal(err)
	}
	cfg.AllowedSchemas[0] = "mutated"
	if DefaultAllowedSchemas[0] != "public" {
		t.Fatal("mutating a loaded config changed DefaultAllowedSchemas")
	}
}

func TestQueryLimits(t *testing.T) {
	const dsn = "postgres://x"
	tests := []struct {
		name        string
		env         map[string]string
		wantRows    int
		wantTimeout time.Duration
		wantErr     string
	}{
		{
			name:        "defaults",
			env:         map[string]string{EnvDatabaseURL: dsn},
			wantRows:    DefaultMaxRows,
			wantTimeout: DefaultStatementTimeout,
		},
		{
			name:        "custom values",
			env:         map[string]string{EnvDatabaseURL: dsn, EnvMaxRows: " 25 ", EnvStatementTimeout: "1500ms"},
			wantRows:    25,
			wantTimeout: 1500 * time.Millisecond,
		},
		{name: "zero rows", env: map[string]string{EnvDatabaseURL: dsn, EnvMaxRows: "0"}, wantErr: EnvMaxRows},
		{name: "non-numeric rows", env: map[string]string{EnvDatabaseURL: dsn, EnvMaxRows: "lots"}, wantErr: EnvMaxRows},
		{name: "timeout without unit", env: map[string]string{EnvDatabaseURL: dsn, EnvStatementTimeout: "5"}, wantErr: EnvStatementTimeout},
		{name: "zero timeout", env: map[string]string{EnvDatabaseURL: dsn, EnvStatementTimeout: "0s"}, wantErr: EnvStatementTimeout},
		{name: "negative timeout", env: map[string]string{EnvDatabaseURL: dsn, EnvStatementTimeout: "-1s"}, wantErr: EnvStatementTimeout},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg, err := FromLookup(lookupFrom(tt.env))
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("error = %v, want it to mention %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if cfg.MaxRows != tt.wantRows || cfg.StatementTimeout != tt.wantTimeout {
				t.Errorf("MaxRows=%d StatementTimeout=%s, want %d %s",
					cfg.MaxRows, cfg.StatementTimeout, tt.wantRows, tt.wantTimeout)
			}
		})
	}
}
