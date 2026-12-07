package config

import (
	"reflect"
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

func TestTransport(t *testing.T) {
	const (
		dsn   = "postgres://x"
		token = "0123456789abcdef0123"
	)
	tests := []struct {
		name      string
		env       map[string]string
		want      Config
		wantErr   string
		forbidErr string
	}{
		{
			name: "stdio by default",
			env:  map[string]string{EnvDatabaseURL: dsn},
			want: Config{Transport: TransportStdio, HTTPAddr: DefaultHTTPAddr},
		},
		{
			name: "stdio ignores missing token",
			env:  map[string]string{EnvDatabaseURL: dsn, EnvTransport: "stdio"},
			want: Config{Transport: TransportStdio, HTTPAddr: DefaultHTTPAddr},
		},
		{
			name: "http with token",
			env:  map[string]string{EnvDatabaseURL: dsn, EnvTransport: "HTTP", EnvHTTPAddr: "0.0.0.0:9000", EnvAuthToken: token},
			want: Config{Transport: TransportHTTP, HTTPAddr: "0.0.0.0:9000", AuthToken: token},
		},
		{
			name:    "http without token refuses to start",
			env:     map[string]string{EnvDatabaseURL: dsn, EnvTransport: "http"},
			wantErr: EnvAuthToken + " is required",
		},
		{
			name:    "http with insecure set to false still needs a token",
			env:     map[string]string{EnvDatabaseURL: dsn, EnvTransport: "http", EnvInsecureNoAuth: "false"},
			wantErr: EnvAuthToken + " is required",
		},
		{
			name: "http without token when explicitly insecure",
			env:  map[string]string{EnvDatabaseURL: dsn, EnvTransport: "http", EnvInsecureNoAuth: "true"},
			want: Config{Transport: TransportHTTP, HTTPAddr: DefaultHTTPAddr, InsecureNoAuth: true},
		},
		{
			name:      "short token",
			env:       map[string]string{EnvDatabaseURL: dsn, EnvTransport: "http", EnvAuthToken: "secret-12345"},
			wantErr:   "at least 16 characters",
			forbidErr: "secret-12345",
		},
		{
			name:    "unknown transport",
			env:     map[string]string{EnvDatabaseURL: dsn, EnvTransport: "grpc"},
			wantErr: EnvTransport,
		},
		{
			name:    "invalid insecure flag",
			env:     map[string]string{EnvDatabaseURL: dsn, EnvInsecureNoAuth: "yes please"},
			wantErr: EnvInsecureNoAuth,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg, err := FromLookup(lookupFrom(tt.env))
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("error = %v, want it to contain %q", err, tt.wantErr)
				}
				if tt.forbidErr != "" && strings.Contains(err.Error(), tt.forbidErr) {
					t.Errorf("error leaks %q: %v", tt.forbidErr, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			got := Config{Transport: cfg.Transport, HTTPAddr: cfg.HTTPAddr, AuthToken: cfg.AuthToken, InsecureNoAuth: cfg.InsecureNoAuth}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("got %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestAllowPrivilegedRole(t *testing.T) {
	const dsn = "postgres://x"
	tests := []struct {
		raw     string
		want    bool
		wantErr bool
	}{
		{raw: "", want: false},
		{raw: "false", want: false},
		{raw: "true", want: true},
		{raw: " TRUE ", want: true},
		{raw: "1", want: true},
		{raw: "always", wantErr: true},
	}
	for _, tt := range tests {
		env := map[string]string{EnvDatabaseURL: dsn}
		if tt.raw != "" {
			env[EnvAllowPrivilegedRole] = tt.raw
		}
		cfg, err := FromLookup(lookupFrom(env))
		if tt.wantErr {
			if err == nil || !strings.Contains(err.Error(), EnvAllowPrivilegedRole) {
				t.Errorf("%q: error = %v, want one naming %s", tt.raw, err, EnvAllowPrivilegedRole)
			}
			continue
		}
		if err != nil {
			t.Errorf("%q: unexpected error %v", tt.raw, err)
			continue
		}
		if cfg.AllowPrivilegedRole != tt.want {
			t.Errorf("%q: AllowPrivilegedRole = %v, want %v", tt.raw, cfg.AllowPrivilegedRole, tt.want)
		}
	}
}
