package httpserver_test

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/syahriarreza/postgres-mcp-go/internal/httpserver"
	"github.com/syahriarreza/postgres-mcp-go/internal/query"
	"github.com/syahriarreza/postgres-mcp-go/internal/schema"
	"github.com/syahriarreza/postgres-mcp-go/internal/server"
)

const token = "test-token-0123456789abcdef"

const initializeBody = `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{` +
	`"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"raw","version":"0"}}}`

// mcpServer builds the real MCP server. Listing tools does not touch the
// database, so these tests need no PostgreSQL.
func mcpServer() *mcp.Server {
	return server.New(server.Options{
		Inspector: schema.NewInspector(nil, []string{"public"}),
		Query:     query.NewRunner(nil, 100, 5*time.Second),
		Version:   "test",
	})
}

func startServer(t *testing.T, opts httpserver.Options) *httptest.Server {
	t.Helper()
	h, err := httpserver.Handler(mcpServer(), opts)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(h)
	t.Cleanup(ts.Close)
	return ts
}

// bearer adds an Authorization header to every request.
type bearer struct {
	token string
	next  http.RoundTripper
}

func (b bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+b.token)
	return b.next.RoundTrip(r)
}

// listTools connects an MCP client over streamable HTTP and lists the tools.
func listTools(t *testing.T, endpoint string, client *http.Client) ([]string, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	c := mcp.NewClient(&mcp.Implementation{Name: "http-test", Version: "test"}, nil)
	cs, err := c.Connect(ctx, &mcp.StreamableClientTransport{
		Endpoint:             endpoint,
		HTTPClient:           client,
		MaxRetries:           -1,
		DisableStandaloneSSE: true,
	}, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = cs.Close() }()
	res, err := cs.ListTools(ctx, nil)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, tool := range res.Tools {
		names = append(names, tool.Name)
	}
	slices.Sort(names)
	return names, nil
}

func post(t *testing.T, url, authorization string) *http.Response {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, url, strings.NewReader(initializeBody))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if authorization != "" {
		req.Header.Set("Authorization", authorization)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = resp.Body.Close() })
	return resp
}

func TestHandlerRequiresTokenOrExplicitInsecure(t *testing.T) {
	_, err := httpserver.Handler(mcpServer(), httpserver.Options{})
	if !errors.Is(err, httpserver.ErrNoToken) {
		t.Fatalf("Handler without token: error = %v, want ErrNoToken", err)
	}
}

func TestUnauthorizedRequestsAreRejected(t *testing.T) {
	ts := startServer(t, httpserver.Options{Token: token})
	endpoint := ts.URL + httpserver.MCPPath

	for name, authz := range map[string]string{
		"no header":         "",
		"wrong token":       "Bearer wrong-token-0123456789abcdef",
		"token prefix only": "Bearer " + token[:10],
		"token with suffix": "Bearer " + token + "x",
		"wrong scheme":      "Basic " + token,
		"empty bearer":      "Bearer ",
	} {
		t.Run(name, func(t *testing.T) {
			resp := post(t, endpoint, authz)
			if resp.StatusCode != http.StatusUnauthorized {
				t.Errorf("status = %d, want 401", resp.StatusCode)
			}
			body, _ := io.ReadAll(resp.Body)
			if strings.Contains(string(body), token) {
				t.Errorf("response leaks the token: %s", body)
			}
		})
	}

	t.Run("mcp client without token", func(t *testing.T) {
		if _, err := listTools(t, endpoint, http.DefaultClient); err == nil {
			t.Fatal("tools/list without a token succeeded")
		}
	})
}

func TestAuthorizedClientCanListTools(t *testing.T) {
	ts := startServer(t, httpserver.Options{Token: token})

	resp := post(t, ts.URL+httpserver.MCPPath, "Bearer "+token)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("initialize with token: status = %d", resp.StatusCode)
	}

	client := &http.Client{Transport: bearer{token: token, next: http.DefaultTransport}}
	names, err := listTools(t, ts.URL+httpserver.MCPPath, client)
	if err != nil {
		t.Fatalf("tools/list with token: %v", err)
	}
	if want := []string{"describe_table", "list_tables", "query"}; !slices.Equal(names, want) {
		t.Errorf("tools = %v, want %v", names, want)
	}
}

func TestInsecureModeServesWithoutToken(t *testing.T) {
	ts := startServer(t, httpserver.Options{Insecure: true})

	names, err := listTools(t, ts.URL+httpserver.MCPPath, http.DefaultClient)
	if err != nil {
		t.Fatalf("tools/list in insecure mode: %v", err)
	}
	if len(names) != 3 {
		t.Errorf("tools = %v", names)
	}
}

func TestHealthzNeedsNoAuth(t *testing.T) {
	ts := startServer(t, httpserver.Options{Token: token})

	for _, authz := range []string{"", "Bearer wrong"} {
		req, _ := http.NewRequest(http.MethodGet, ts.URL+httpserver.HealthPath, nil)
		if authz != "" {
			req.Header.Set("Authorization", authz)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK || string(body) != "ok\n" {
			t.Errorf("authorization %q: status=%d body=%q", authz, resp.StatusCode, body)
		}
	}
}

func TestCrossOriginRequestsAreRejected(t *testing.T) {
	ts := startServer(t, httpserver.Options{Insecure: true})

	req, _ := http.NewRequest(http.MethodPost, ts.URL+httpserver.MCPPath, strings.NewReader(initializeBody))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	req.Header.Set("Origin", "https://evil.example")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Errorf("cross-site POST: status = %d, want 403", resp.StatusCode)
	}
}

func TestServeShutsDownOnCancel(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	h, err := httpserver.Handler(mcpServer(), httpserver.Options{Token: token})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- httpserver.Serve(ctx, ln, h, nil) }()

	resp, err := http.Get("http://" + ln.Addr().String() + httpserver.HealthPath)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("Serve returned %v after cancel, want nil", err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("Serve did not return after cancel")
	}
}
