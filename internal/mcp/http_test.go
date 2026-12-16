package mcpserver

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/UseTrace-SI/trace-cli/internal/engine"
	"github.com/UseTrace-SI/trace-cli/internal/event"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type bearerRoundTripper struct {
	base  http.RoundTripper
	token string
}

func (b bearerRoundTripper) RoundTrip(r *http.Request) (*http.Response, error) {
	clone := r.Clone(r.Context())
	if b.token != "" {
		clone.Header.Set("Authorization", "Bearer "+b.token)
	}
	return b.base.RoundTrip(clone)
}

func TestStreamableHTTPMCPAndSecurity(t *testing.T) {
	root := t.TempDir()
	if out, err := exec.Command("git", "-C", root, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("git init: %s: %v", out, err)
	}
	e, err := engine.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	if err := e.Baseline(); err != nil {
		t.Fatal(err)
	}
	for _, ev := range []event.Event{
		{Kind: event.SessionStart, Agent: "claude-code", AgentSessionID: "p1", Worktree: root, At: 1000},
		{Kind: event.TurnStart, Agent: "claude-code", AgentSessionID: "p1", Prompt: "parent task", Worktree: root, At: 1100},
		{Kind: event.TurnEnd, Agent: "claude-code", AgentSessionID: "p1", Model: "claude-sonnet-4-5-20250929", TokensIn: 500, TokensOut: 100, Worktree: root, At: 1200},
		{Kind: event.SessionStart, Agent: "claude-code", AgentSessionID: "c1", ParentSessionID: "p1", Worktree: root, At: 1300},
		{Kind: event.TurnStart, Agent: "claude-code", AgentSessionID: "c1", Prompt: "child task", Worktree: root, At: 1350},
		{Kind: event.TurnEnd, Agent: "claude-code", AgentSessionID: "c1", Model: "claude-sonnet-4-5-20250929", TokensIn: 200, TokensOut: 50, Worktree: root, At: 1450},
	} {
		if err := e.Process(ev); err != nil {
			t.Fatal(err)
		}
	}

	const secret = "test-mcp-bearer-token"
	handler := NewHTTPHandler(e, "0.0.2", HTTPOptions{AuthToken: secret})
	srv := httptest.NewServer(handler)
	defer srv.Close()

	// 1. Query-string token must be rejected with 400.
	resp, err := http.Get(srv.URL + "/mcp?token=" + secret)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("query token status = %d, want 400", resp.StatusCode)
	}

	// 2. Untrusted Origin must be rejected with 403.
	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/mcp", strings.NewReader(`{}`))
	req.Header.Set("Origin", "https://evil.example")
	req.Header.Set("Authorization", "Bearer "+secret)
	resp, err = srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("untrusted origin status = %d, want 403", resp.StatusCode)
	}

	// 3. Missing Bearer auth must be rejected with 401 + WWW-Authenticate.
	req, _ = http.NewRequest(http.MethodPost, srv.URL+"/mcp", strings.NewReader(`{}`))
	resp, err = srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized || !strings.HasPrefix(resp.Header.Get("WWW-Authenticate"), "Bearer") {
		t.Fatalf("unauthenticated status=%d www-auth=%q", resp.StatusCode, resp.Header.Get("WWW-Authenticate"))
	}

	// 4. DNS rebinding foreign Host header rejected with 403 by SDK localhost protection.
	req = httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8765/mcp", strings.NewReader(`{}`))
	req.Host = "evil.example:8765"
	req.RemoteAddr = "127.0.0.1:54321"
	req.Header.Set("Authorization", "Bearer "+secret)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("DNS rebinding foreign Host status = %d, want 403", rec.Code)
	}

	// 5. Real Streamable HTTP MCP client calling get_session_tree end-to-end.
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	httpClient := &http.Client{Transport: bearerRoundTripper{base: srv.Client().Transport, token: secret}}
	client := mcp.NewClient(&mcp.Implementation{Name: "streamable-test", Version: "1"}, nil)
	session, err := client.Connect(ctx, &mcp.StreamableClientTransport{
		Endpoint:   srv.URL + "/mcp",
		HTTPClient: httpClient,
	}, nil)
	if err != nil {
		t.Fatalf("StreamableClientTransport connect: %v", err)
	}
	defer session.Close()

	res, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "get_session_tree", Arguments: map[string]any{"limit": 10}})
	if err != nil {
		t.Fatalf("CallTool get_session_tree: %v", err)
	}
	raw, err := json.Marshal(res.StructuredContent)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"content_trust":"untrusted"`) || !strings.Contains(string(raw), `"subtree_tokens_in":700`) {
		t.Fatalf("unexpected get_session_tree structured output: %s", string(raw))
	}

	// 6. Stateless 2026-07-28 mode rejects GET and DELETE with 405.
	statelessSrv := httptest.NewServer(NewHTTPHandler(e, "0.0.2", HTTPOptions{Stateless: true, JSONResponse: true}))
	defer statelessSrv.Close()
	for _, method := range []string{http.MethodGet, http.MethodDelete} {
		r, _ := http.NewRequest(method, statelessSrv.URL+"/mcp", nil)
		out, err := statelessSrv.Client().Do(r)
		if err != nil {
			t.Fatal(err)
		}
		out.Body.Close()
		if out.StatusCode != http.StatusMethodNotAllowed {
			t.Fatalf("stateless %s status = %d, want 405", method, out.StatusCode)
		}
	}
}

func TestValidateBindAddr(t *testing.T) {
	if err := ValidateBindAddr("127.0.0.1:8765", false, ""); err != nil {
		t.Fatalf("loopback rejected: %v", err)
	}
	if err := ValidateBindAddr("[::1]:8765", false, ""); err != nil {
		t.Fatalf("ipv6 loopback rejected: %v", err)
	}
	if err := ValidateBindAddr("0.0.0.0:8765", false, "tok"); err == nil {
		t.Fatal("expected non-loopback without --allow-remote to fail")
	}
	if err := ValidateBindAddr("0.0.0.0:8765", true, ""); err == nil {
		t.Fatal("expected non-loopback without auth token to fail")
	}
	if err := ValidateBindAddr("0.0.0.0:8765", true, "secret-token"); err != nil {
		t.Fatalf("authorized non-loopback rejected: %v", err)
	}
}

func TestIsLoopbackHostHandlesBareIPv6Brackets(t *testing.T) {
	for _, tc := range []struct {
		host string
		want bool
	}{
		{"localhost", true},
		{"127.0.0.1", true},
		{"::1", true},
		{"[::1]", true},
		{"[::ffff:127.0.0.1]", true},
		{"[2001:db8::1]", false},
		{"evil.example", false},
	} {
		if got := isLoopbackHost(tc.host); got != tc.want {
			t.Errorf("isLoopbackHost(%q) = %v, want %v", tc.host, got, tc.want)
		}
	}
	// Bare Host: [::1] without a port must pass loopback Host validation (not 403).
	root := t.TempDir()
	if out, err := exec.Command("git", "-C", root, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("git init: %s: %v", out, err)
	}
	e, err := engine.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	h := NewHTTPHandler(e, "0.0.2", HTTPOptions{Stateless: true, JSONResponse: true})
	req := httptest.NewRequest(http.MethodGet, "http://[::1]/mcp", nil)
	req.Host = "[::1]"
	req.RemoteAddr = "[::1]:54321"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code == http.StatusForbidden {
		t.Fatalf("bare IPv6 loopback Host: [::1] rejected with 403: %s", rec.Body.String())
	}
	// Stateless GET should reach the MCP handler and return 405 Method Not Allowed.
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("bare IPv6 loopback GET /mcp status = %d, want 405", rec.Code)
	}
}
