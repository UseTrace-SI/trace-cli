package mcpserver

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/UseTrace-SI/trace-cli/internal/companions"
	"github.com/UseTrace-SI/trace-cli/internal/engine"
	"github.com/UseTrace-SI/trace-cli/internal/event"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestUnifiedSearchTool(t *testing.T) {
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
	ev := event.Event{Agent: "codex", AgentSessionID: "search", Worktree: root, At: 1}
	for _, kind := range []event.Kind{event.SessionStart, event.TurnStart} {
		ev.Kind = kind
		ev.Prompt = "fix authentication"
		if err := e.Process(ev); err != nil {
			t.Fatal(err)
		}
	}
	ev.Kind = event.TurnEnd
	if err := e.Process(ev); err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	for _, name := range []string{"brain", "graph"} {
		db := companions.DBPath(root, name)
		if err := os.MkdirAll(filepath.Dir(db), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(db, nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	write := func(name, script string) {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"+script+"\n"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	write("trace-brain", `echo '{"protocol":1,"status":"ready","memories":[{"id":"m1","content":"use bounded auth retries"}]}'`)
	write("trace-graph", `echo "auth.go:3: func authenticate"`)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	serverTransport, clientTransport := mcp.NewInMemoryTransports()
	serverSession, err := New(e).Connect(ctx, serverTransport, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer serverSession.Close()
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0"}, nil)
	clientSession, err := client.Connect(ctx, clientTransport, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer clientSession.Close()
	call := func(args map[string]any) UnifiedSearchOutput {
		t.Helper()
		result, err := clientSession.CallTool(ctx, &mcp.CallToolParams{Name: "search", Arguments: args})
		if err != nil || result.IsError {
			t.Fatalf("search: %v %v", err, result)
		}
		b, err := json.Marshal(result.StructuredContent)
		if err != nil {
			t.Fatal(err)
		}
		var out UnifiedSearchOutput
		if err := json.Unmarshal(b, &out); err != nil {
			t.Fatalf("%s: %v", b, err)
		}
		return out
	}
	all := call(map[string]any{"query": "authentication"})
	if all.Sources.History == nil || all.Sources.History.Status != "ok" || len(all.Sources.History.Results) != 1 ||
		all.Sources.Memory == nil || all.Sources.Memory.Status != "ok" || len(all.Sources.Memory.Results) != 1 ||
		all.Sources.Code == nil || all.Sources.Code.Status != "ok" || len(all.Sources.Code.Results) != 1 {
		t.Fatalf("sources = %+v", all.Sources)
	}
	if all.ContentTrust != ContentTrust {
		t.Fatalf("content trust = %q", all.ContentTrust)
	}
	memoryOnly := call(map[string]any{"query": "authentication", "source": "memory"})
	if memoryOnly.Sources.History != nil || memoryOnly.Sources.Code != nil || memoryOnly.Sources.Memory == nil {
		t.Fatalf("source selection = %+v", memoryOnly.Sources)
	}
	result, err := clientSession.CallTool(ctx, &mcp.CallToolParams{Name: "search", Arguments: map[string]any{"query": "x", "source": "vectors"}})
	if err != nil || !result.IsError {
		t.Fatalf("invalid source was accepted: %v %v", err, result)
	}
	result, err = clientSession.CallTool(ctx, &mcp.CallToolParams{Name: "search", Arguments: map[string]any{}})
	if err != nil || !result.IsError {
		t.Fatalf("missing query was accepted: %v %v", err, result)
	}
}
