package otel_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/UseTrace-SI/trace-cli/internal/engine"
	"github.com/UseTrace-SI/trace-cli/internal/event"
	"github.com/UseTrace-SI/trace-cli/internal/otel"
)

func initTestRepo(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	for _, args := range [][]string{
		{"init", "-q"},
		{"config", "user.name", "Trace Test"},
		{"config", "user.email", "test@example.invalid"},
		{"remote", "add", "origin", "git@github.com:UseTrace-SI/demo-repo.git"},
	} {
		cmd := exec.Command("git", append([]string{"-C", root}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "main.go"), []byte("package main\n"), 0644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"add", "main.go"}, {"commit", "-q", "-m", "init"}} {
		cmd := exec.Command("git", append([]string{"-C", root}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	return root
}

func TestOTLPExportSpecComplianceAndSubagentTree(t *testing.T) {
	root := initTestRepo(t)
	e, err := engine.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	if err := e.Baseline(); err != nil {
		t.Fatal(err)
	}

	tp := "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"
	if err := e.Process(event.Event{Kind: event.SessionStart, Agent: "claude-code", AgentSessionID: "parent-1", Traceparent: tp, Worktree: root, At: 1000}); err != nil {
		t.Fatal(err)
	}
	if err := e.Process(event.Event{Kind: event.TurnStart, Agent: "claude-code", AgentSessionID: "parent-1", Prompt: "Fix bug with token ghp_123456789012345678901234567890123456", Worktree: root, At: 1100}); err != nil {
		t.Fatal(err)
	}
	// Simulate 3 identical tool calls in one turn to exercise stuck-loop detection.
	for i := 0; i < 3; i++ {
		if err := e.Process(event.Event{Kind: event.ToolEdit, Agent: "claude-code", AgentSessionID: "parent-1", ToolName: "Bash", Worktree: root, At: int64(1200 + i*10)}); err != nil {
			t.Fatal(err)
		}
	}
	if err := e.Process(event.Event{
		Kind: event.TurnEnd, Agent: "claude-code", AgentSessionID: "parent-1", Worktree: root, At: 1500,
		Model: "claude-sonnet-4-5-20250929", TokensIn: 2000, TokensOut: 500, CacheReadTokens: 1000, CacheWriteTokens: 250,
	}); err != nil {
		t.Fatal(err)
	}
	// Child subagent session referencing parent by agent_sid.
	if err := e.Process(event.Event{Kind: event.SessionStart, Agent: "claude-code", AgentSessionID: "child-1", ParentSessionID: "parent-1", Worktree: root, At: 1600}); err != nil {
		t.Fatal(err)
	}
	if err := e.Process(event.Event{Kind: event.TurnStart, Agent: "claude-code", AgentSessionID: "child-1", Prompt: "Run tests", Worktree: root, At: 1650}); err != nil {
		t.Fatal(err)
	}
	if err := e.Process(event.Event{
		Kind: event.TurnEnd, Agent: "claude-code", AgentSessionID: "child-1", Worktree: root, At: 1900,
		Model: "claude-sonnet-4-5-20250929", TokensIn: 1000, TokensOut: 200,
	}); err != nil {
		t.Fatal(err)
	}
	if err := e.Process(event.Event{Kind: event.SessionEnd, Agent: "claude-code", AgentSessionID: "child-1", Worktree: root, At: 1950}); err != nil {
		t.Fatal(err)
	}
	if err := e.Process(event.Event{Kind: event.SessionEnd, Agent: "claude-code", AgentSessionID: "parent-1", Worktree: root, At: 2000}); err != nil {
		t.Fatal(err)
	}

	// 1. Export OTLP JSON (metadata-only default).
	payload, stats, err := otel.ExportTracesJSON(e.DB.DB, root, otel.ExportOptions{ServiceVersion: "0.0.2"})
	if err != nil {
		t.Fatal(err)
	}
	if stats.Sessions != 2 || stats.Spans < 7 {
		t.Fatalf("unexpected export stats: %+v", stats)
	}
	rawStr := string(payload)
	// Spec rule: NEVER emit deprecated gen_ai.system or random gen_ai.agent.id.
	if strings.Contains(rawStr, `"gen_ai.system"`) {
		t.Fatalf("payload must never emit deprecated gen_ai.system:\n%s", rawStr)
	}
	if strings.Contains(rawStr, `"gen_ai.agent.id"`) {
		t.Fatalf("payload must never emit fabricated gen_ai.agent.id:\n%s", rawStr)
	}
	// Default export must not leak prompt text.
	if strings.Contains(rawStr, "Fix bug") {
		t.Fatalf("default metadata-only OTLP export leaked prompt text")
	}

	var parsed struct {
		ResourceSpans []struct {
			Resource struct {
				Attributes []struct {
					Key   string         `json:"key"`
					Value map[string]any `json:"value"`
				} `json:"attributes"`
			} `json:"resource"`
			ScopeSpans []struct {
				Spans []struct {
					TraceID           string `json:"traceId"`
					SpanID            string `json:"spanId"`
					ParentSpanID      string `json:"parentSpanId"`
					Name              string `json:"name"`
					Kind              any    `json:"kind"`
					StartTimeUnixNano any    `json:"startTimeUnixNano"`
					EndTimeUnixNano   any    `json:"endTimeUnixNano"`
					Status            struct {
						Code any `json:"code"`
					} `json:"status"`
					Attributes []struct {
						Key   string         `json:"key"`
						Value map[string]any `json:"value"`
					} `json:"attributes"`
				} `json:"spans"`
			} `json:"scopeSpans"`
		} `json:"resourceSpans"`
	}
	if err := json.Unmarshal(payload, &parsed); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	resAttrs := map[string]any{}
	for _, a := range parsed.ResourceSpans[0].Resource.Attributes {
		resAttrs[a.Key] = a.Value["stringValue"]
	}
	if resAttrs["vcs.repository.url.full"] != "https://github.com/UseTrace-SI/demo-repo" {
		t.Fatalf("vcs.repository.url.full = %v (must strip .git)", resAttrs["vcs.repository.url.full"])
	}
	if resAttrs["vcs.repository.name"] != "demo-repo" {
		t.Fatalf("vcs.repository.name = %v (must be basename only)", resAttrs["vcs.repository.name"])
	}
	if resAttrs["vcs.provider.name"] != "github" {
		t.Fatalf("vcs.provider.name = %v", resAttrs["vcs.provider.name"])
	}

	var sawProvider, sawCacheRead, sawCacheCreate, sawChildInheritedTrace bool
	for _, sp := range parsed.ResourceSpans[0].ScopeSpans[0].Spans {
		// Verify W3C traceparent inheritance across both parent & child sessions!
		if sp.TraceID != "4bf92f3577b34da6a3ce929d0e0e4736" {
			t.Fatalf("span %s traceId = %q, want inherited W3C traceparent", sp.Name, sp.TraceID)
		}
		if len(sp.SpanID) != 16 {
			t.Fatalf("spanId %q not 16-char hex", sp.SpanID)
		}
		// Verify strict OTLP JSON wire types: timestamps as strings, kind & status.code as integers.
		if _, ok := sp.StartTimeUnixNano.(string); !ok {
			t.Fatalf("startTimeUnixNano must be JSON string, got %T", sp.StartTimeUnixNano)
		}
		if _, ok := sp.EndTimeUnixNano.(string); !ok {
			t.Fatalf("endTimeUnixNano must be JSON string, got %T", sp.EndTimeUnixNano)
		}
		if _, ok := sp.Kind.(float64); !ok {
			t.Fatalf("kind must be JSON integer, got %T", sp.Kind)
		}
		if _, ok := sp.Status.Code.(float64); !ok {
			t.Fatalf("status.code must be JSON integer, got %T", sp.Status.Code)
		}
		for _, a := range sp.Attributes {
			switch a.Key {
			case "gen_ai.provider.name":
				if a.Value["stringValue"] == "anthropic" {
					sawProvider = true
				}
			case "gen_ai.usage.cache_read.input_tokens":
				if v, ok := a.Value["intValue"].(string); !ok || v != "1000" {
					t.Fatalf("cache_read.input_tokens intValue must be string \"1000\", got %#v", a.Value)
				}
				sawCacheRead = true
			case "gen_ai.usage.cache_creation.input_tokens":
				if v, ok := a.Value["intValue"].(string); !ok || v != "250" {
					t.Fatalf("cache_creation.input_tokens intValue must be string \"250\", got %#v", a.Value)
				}
				sawCacheCreate = true
			case "trace.parent_session_id":
				sawChildInheritedTrace = true
			}
		}
	}
	if !sawProvider || !sawCacheRead || !sawCacheCreate || !sawChildInheritedTrace {
		t.Fatalf("missing expected OTel attributes: provider=%v cacheRead=%v cacheCreate=%v childInherited=%v",
			sawProvider, sawCacheRead, sawCacheCreate, sawChildInheritedTrace)
	}

	// 2. Verify live HTTP POST to local mock OTLP collector.
	var receivedPath, receivedCT, receivedAuth string
	var receivedLen int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		receivedPath = r.URL.Path
		receivedCT = r.Header.Get("Content-Type")
		receivedAuth = r.Header.Get("Authorization")
		b, _ := io.ReadAll(r.Body)
		receivedLen = len(b)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	tracesURL, err := otel.ResolveTracesURL(root, srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	if err := otel.SendTraces(context.Background(), srv.Client(), tracesURL, otel.ParseHeaders("Authorization=Bearer%20tok123"), payload); err != nil {
		t.Fatal(err)
	}
	if receivedPath != "/v1/traces" || receivedCT != "application/json" || receivedAuth != "Bearer tok123" || receivedLen != len(payload) {
		t.Fatalf("collector received path=%q ct=%q auth=%q len=%d", receivedPath, receivedCT, receivedAuth, receivedLen)
	}

	// 3. Verify hierarchical subagent tree + rolled-up cost + stuck-loop detection.
	trees, err := otel.BuildSessionTrees(context.Background(), e.DB.DB, "", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(trees) != 1 {
		t.Fatalf("expected 1 root tree with 1 child, got %d roots", len(trees))
	}
	rootNode := trees[0]
	if len(rootNode.Children) != 1 {
		t.Fatalf("expected 1 child subagent session, got %d", len(rootNode.Children))
	}
	if rootNode.SubtreeTokensIn != 3000 || rootNode.SubtreeTokensOut != 700 {
		t.Fatalf("unexpected subtree token rollup: in=%d out=%d", rootNode.SubtreeTokensIn, rootNode.SubtreeTokensOut)
	}
	if rootNode.SubtreeCostUSD <= rootNode.CostUSD {
		t.Fatalf("expected subtree cost (%f) > parent direct cost (%f)", rootNode.SubtreeCostUSD, rootNode.CostUSD)
	}
	if len(rootNode.StuckLoops) != 1 || rootNode.StuckLoops[0].ToolName != "Bash" || rootNode.StuckLoops[0].Count != 3 {
		t.Fatalf("expected Bash stuck-loop warning (count 3), got %+v", rootNode.StuckLoops)
	}

	// Verify rootSessionID filtering and context cancellation.
	byRoot, err := otel.BuildSessionTrees(context.Background(), e.DB.DB, "parent-1", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(byRoot) != 1 || len(byRoot[0].Children) != 1 {
		t.Fatalf("BuildSessionTrees(parent-1) = %+v, want 1 root with 1 child", byRoot)
	}
	cancelledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := otel.BuildSessionTrees(cancelledCtx, e.DB.DB, "", 10); err == nil {
		t.Fatal("expected cancelled context error from BuildSessionTrees")
	}
}

func TestSendTracesRefusesRedirects(t *testing.T) {
	var targetHit bool
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		targetHit = true
		w.WriteHeader(http.StatusOK)
	}))
	defer target.Close()

	redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+"/v1/traces", http.StatusTemporaryRedirect)
	}))
	defer redirector.Close()

	err := otel.SendTraces(context.Background(), redirector.Client(), redirector.URL+"/v1/traces",
		map[string]string{"Authorization": "Bearer secret"}, []byte(`{}`))
	if err == nil {
		t.Fatal("expected SendTraces to fail on redirect")
	}
	if !strings.Contains(err.Error(), "HTTP 307") {
		t.Fatalf("unexpected error: %v", err)
	}
	if targetHit {
		t.Fatal("SendTraces followed redirect and leaked request to target")
	}
}

func TestNormalizeRemoteURL(t *testing.T) {
	for _, tc := range []struct {
		in, wantURL, wantName, wantProv string
	}{
		{"git@github.com:UseTrace-SI/trace-cli.git", "https://github.com/UseTrace-SI/trace-cli", "trace-cli", "github"},
		{"https://user:secret@gitlab.com/team/sub/service.git", "https://gitlab.com/team/sub/service", "service", "gitlab"},
		{"https://bitbucket.org/acme/app", "https://bitbucket.org/acme/app", "app", "bitbucket"},
	} {
		u, n, p := otel.NormalizeRemoteURL(tc.in)
		if !strings.EqualFold(u, tc.wantURL) || n != tc.wantName || p != tc.wantProv {
			t.Errorf("NormalizeRemoteURL(%q) = (%q,%q,%q), want (%q,%q,%q)", tc.in, u, n, p, tc.wantURL, tc.wantName, tc.wantProv)
		}
	}
}
