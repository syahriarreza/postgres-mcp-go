package main

import (
	"context"
	"encoding/json"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/syahriarreza/postgres-mcp-go/internal/config"
	"github.com/syahriarreza/postgres-mcp-go/internal/testutil"
)

// The test harness connects as the demo superuser pgmcp, which is exactly the
// kind of role the server must refuse.

// TestRefusesPrivilegedRole starts the built binary as the demo superuser in
// both transports and expects it to exit with an explanation instead of
// serving.
func TestRefusesPrivilegedRole(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping binary test in -short mode")
	}
	testutil.RequireDatabase(t)
	bin := buildBinary(t)

	for _, transport := range []string{config.TransportStdio, config.TransportHTTP} {
		t.Run(transport, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, bin)
			cmd.Env = cleanEnv(
				config.EnvDatabaseURL+"="+testutil.DatabaseURL(),
				config.EnvTransport+"="+transport,
				config.EnvHTTPAddr+"="+freeAddr(t),
				config.EnvAuthToken+"="+httpToken,
			)
			// stdin is the null device: a stdio server that got past the
			// check would read EOF and exit, so the exit code alone is not
			// enough; the message must be there too.
			out, err := cmd.CombinedOutput()
			if ctx.Err() != nil {
				t.Fatalf("server kept running with a superuser role:\n%s", out)
			}
			if err == nil {
				t.Errorf("server exited successfully with a superuser role:\n%s", out)
			}
			for _, want := range []string{
				`role \"pgmcp\" is a superuser`,
				"Recommended: a read-only database role",
				config.EnvAllowPrivilegedRole + "=true",
			} {
				if !strings.Contains(string(out), want) {
					t.Errorf("output lacks %q:\n%s", want, out)
				}
			}
			if strings.Contains(string(out), "serving MCP") {
				t.Errorf("server started serving before refusing:\n%s", out)
			}
		})
	}
}

// TestAllowPrivilegedRoleOverHTTP proves the override in HTTP mode: the
// server serves, and stderr carries a warning naming the reason.
func TestAllowPrivilegedRoleOverHTTP(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping binary test in -short mode")
	}
	testutil.RequireDatabase(t)
	bin := buildBinary(t)
	addr := freeAddr(t)

	var stderr syncBuffer
	cmd := exec.Command(bin)
	cmd.Env = cleanEnv(
		config.EnvDatabaseURL+"="+testutil.DatabaseURL(),
		config.EnvTransport+"=http",
		config.EnvHTTPAddr+"="+addr,
		config.EnvAuthToken+"="+httpToken,
		config.EnvAllowPrivilegedRole+"=true",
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

	waitHealthy(t, "http://"+addr+"/healthz")
	assertPrivilegeWarning(t, stderr.String())
}

// TestAllowPrivilegedRoleOverStdio proves the override in stdio mode with a
// real MCP session.
func TestAllowPrivilegedRoleOverStdio(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping binary test in -short mode")
	}
	testutil.RequireDatabase(t)
	bin := buildBinary(t)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.Command(bin)
	cmd.Env = cleanEnv(
		config.EnvDatabaseURL+"="+testutil.DatabaseURL(),
		config.EnvAllowPrivilegedRole+"=true",
	)
	var stderr syncBuffer
	cmd.Stderr = &stderr

	client := mcp.NewClient(&mcp.Implementation{Name: "override-test", Version: "test"}, nil)
	cs, err := client.Connect(ctx, &mcp.CommandTransport{Command: cmd}, nil)
	if err != nil {
		t.Fatalf("connect over stdio: %v\n%s", err, stderr.String())
	}
	if out := callText(t, ctx, cs, "query", map[string]any{"sql": "SELECT 1 AS one"}); !strings.Contains(out, `"rows":[[1]]`) {
		t.Errorf("query: %s", out)
	}
	if err := cs.Close(); err != nil {
		t.Errorf("close session: %v", err)
	}
	assertPrivilegeWarning(t, stderr.String())
}

// assertPrivilegeWarning looks for the structured WARN record about the
// privileged role in the server's JSON logs.
func assertPrivilegeWarning(t *testing.T, logs string) {
	t.Helper()
	for line := range strings.Lines(strings.TrimSpace(logs)) {
		var rec struct {
			Level   string   `json:"level"`
			Msg     string   `json:"msg"`
			Reasons []string `json:"reasons"`
		}
		if json.Unmarshal([]byte(line), &rec) != nil || rec.Level != "WARN" ||
			!strings.Contains(rec.Msg, config.EnvAllowPrivilegedRole+"=true") {
			continue
		}
		for _, r := range rec.Reasons {
			if r == `role "pgmcp" is a superuser` {
				return
			}
		}
		t.Fatalf("privilege warning lacks the superuser reason: %s", line)
	}
	t.Fatalf("no privilege warning on stderr:\n%s", logs)
}
