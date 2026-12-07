package main

import (
	"bytes"
	"context"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/syahriarreza/postgres-mcp-go/internal/config"
	"github.com/syahriarreza/postgres-mcp-go/internal/testutil"
)

const httpToken = "e2e-token-0123456789abcdef"

// cleanEnv returns the process environment without any server configuration,
// followed by extra.
func cleanEnv(extra ...string) []string {
	var env []string
	for _, kv := range os.Environ() {
		if strings.HasPrefix(kv, "PGMCP_") || strings.HasPrefix(kv, config.EnvDatabaseURL+"=") {
			continue
		}
		env = append(env, kv)
	}
	return append(env, extra...)
}

// buildBinary compiles the server once per test so the process under test is
// the server itself (killing `go run` would orphan the child on Windows).
func buildBinary(t *testing.T) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "postgres-mcp-go")
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}
	out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput()
	if err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	return bin
}

func freeAddr(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	return addr
}

// TestHTTPModeRefusesToStartWithoutToken needs no database: configuration is
// validated before anything else happens.
func TestHTTPModeRefusesToStartWithoutToken(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping binary test in -short mode")
	}
	bin := buildBinary(t)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin)
	cmd.Env = cleanEnv(
		config.EnvDatabaseURL+"=postgres://u:p@127.0.0.1:1/db",
		config.EnvTransport+"=http",
		config.EnvHTTPAddr+"="+freeAddr(t),
	)
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatalf("server started without a token:\n%s", out)
	}
	if ctx.Err() != nil {
		t.Fatal("server kept running instead of refusing to start")
	}
	if !strings.Contains(string(out), config.EnvAuthToken+" is required") {
		t.Errorf("output does not explain the missing token:\n%s", out)
	}
}

func TestHTTPEndToEnd(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping end-to-end test in -short mode")
	}
	testutil.RequireDatabase(t)
	bin := buildBinary(t)
	addr := freeAddr(t)
	base := "http://" + addr

	var stderr syncBuffer // read while the server is still writing to it
	cmd := exec.Command(bin)
	cmd.Env = cleanEnv(
		config.EnvDatabaseURL+"="+testutil.DatabaseURL(),
		config.EnvTransport+"=http",
		config.EnvHTTPAddr+"="+addr,
		config.EnvAuthToken+"="+httpToken,
	)
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		if t.Failed() {
			t.Logf("server stderr:\n%s", stderr.String())
		}
	})

	waitHealthy(t, base+"/healthz")

	// No token: 401.
	resp, err := http.Post(base+"/mcp", "application/json", strings.NewReader(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("POST /mcp without token: status = %d, want 401", resp.StatusCode)
	}

	// With the token: a real MCP session that lists tools and runs a query.
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	client := mcp.NewClient(&mcp.Implementation{Name: "http-e2e", Version: "test"}, nil)
	cs, err := client.Connect(ctx, &mcp.StreamableClientTransport{
		Endpoint:   base + "/mcp",
		HTTPClient: &http.Client{Transport: authTransport{}},
		MaxRetries: -1,
	}, nil)
	if err != nil {
		t.Fatalf("connect over HTTP: %v", err)
	}
	defer func() { _ = cs.Close() }()

	tools, err := cs.ListTools(ctx, nil)
	if err != nil {
		t.Fatalf("tools/list: %v", err)
	}
	if len(tools.Tools) != 3 {
		t.Errorf("tools/list returned %d tools, want 3", len(tools.Tools))
	}
	if out := callText(t, ctx, cs, "query", map[string]any{"sql": "SELECT count(*) FROM products"}); !strings.Contains(out, `"rows":[[15]]`) {
		t.Errorf("query over HTTP: %s", out)
	}
	if strings.Contains(stderr.String(), httpToken) {
		t.Error("server logs contain the bearer token")
	}
}

// syncBuffer is a bytes.Buffer that is safe for one writer and concurrent
// readers.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

type authTransport struct{}

func (authTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+httpToken)
	return http.DefaultTransport.RoundTrip(r)
}

func waitHealthy(t *testing.T, url string) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		resp, err := http.Get(url)
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("%s did not become healthy", url)
}
