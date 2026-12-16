package cli

import (
	"bytes"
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
	traceotel "github.com/UseTrace-SI/trace-cli/internal/otel"
)

func TestOTLPExportConfigAndSessionsTreeCLI(t *testing.T) {
	root := t.TempDir()
	for _, args := range [][]string{
		{"init", "-q"},
		{"config", "user.name", "Trace"},
		{"config", "user.email", "trace@example.invalid"},
	} {
		if out, err := exec.Command("git", append([]string{"-C", root}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "a.go"), []byte("package a\n"), 0644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"add", "a.go"}, {"commit", "-q", "-m", "init"}} {
		if out, err := exec.Command("git", append([]string{"-C", root}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	e, err := engine.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.Baseline(); err != nil {
		t.Fatal(err)
	}
	for _, ev := range []event.Event{
		{Kind: event.SessionStart, Agent: "claude-code", AgentSessionID: "p1", Worktree: root, At: 1000},
		{Kind: event.TurnStart, Agent: "claude-code", AgentSessionID: "p1", Prompt: "build", Worktree: root, At: 1100},
		{Kind: event.TurnEnd, Agent: "claude-code", AgentSessionID: "p1", Model: "claude-sonnet-4-5-20250929", TokensIn: 1000, TokensOut: 250, Worktree: root, At: 1200},
		{Kind: event.SessionStart, Agent: "claude-code", AgentSessionID: "c1", ParentSessionID: "p1", Worktree: root, At: 1300},
		{Kind: event.TurnStart, Agent: "claude-code", AgentSessionID: "c1", Prompt: "subtask", Worktree: root, At: 1350},
		{Kind: event.TurnEnd, Agent: "claude-code", AgentSessionID: "c1", Model: "claude-sonnet-4-5-20250929", TokensIn: 500, TokensOut: 100, Worktree: root, At: 1450},
	} {
		if err := e.Process(ev); err != nil {
			t.Fatal(err)
		}
	}
	e.Close()

	var gotPayload []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/traces" {
			http.Error(w, "bad path", http.StatusNotFound)
			return
		}
		gotPayload, _ = io.ReadAll(r.Body)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	run := func(jsonOut bool, args ...string) string {
		t.Helper()
		rp := root
		jo := jsonOut
		var cmd interface {
			SetOut(io.Writer)
			SetErr(io.Writer)
			SetArgs([]string)
			Execute() error
		}
		switch args[0] {
		case "config":
			cmd = configCommand(&rp, &jo)
		case "export":
			cmd = exportCommandWithVersion(&rp, &jo, "0.0.2")
		case "sessions":
			cmd = sessionsCommand(&rp, &jo)
		default:
			t.Fatalf("unsupported test subcommand %q", args[0])
		}
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(&out)
		cmd.SetArgs(args[1:])
		if err := cmd.Execute(); err != nil {
			t.Fatalf("trace %v failed: %v\n%s", args, err, out.String())
		}
		return out.String()
	}

	out := run(false, "config", "set", "otlp-endpoint", srv.URL)
	if !strings.Contains(out, srv.URL) {
		t.Fatalf("config set output: %q", out)
	}
	// Verify config set otlp-endpoint recorded an undoable oplog entry.
	eCheck, err := engine.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	var opCount int
	if err := eCheck.DB.QueryRow(`SELECT COUNT(*) FROM oplog WHERE command='config set otlp-endpoint' AND reversible=1`).Scan(&opCount); err != nil || opCount != 1 {
		eCheck.Close()
		t.Fatalf("expected 1 reversible oplog entry for otlp-endpoint, got %d (err=%v)", opCount, err)
	}
	eCheck.Close()
	out = run(true, "export", "--format", "otlp")
	if !strings.Contains(out, `"format":"otlp"`) || len(gotPayload) == 0 {
		t.Fatalf("export otlp output=%q received=%d", out, len(gotPayload))
	}
	if strings.Contains(string(gotPayload), `"gen_ai.system"`) {
		t.Fatalf("exported OTLP payload contains deprecated gen_ai.system")
	}
	if !strings.Contains(string(gotPayload), `"service.version"`) || !strings.Contains(string(gotPayload), `"0.0.2"`) {
		t.Fatalf("exported OTLP payload missing service.version 0.0.2:\n%s", string(gotPayload))
	}

	treeJSON := run(true, "sessions", "--tree")
	var parsed struct {
		Trees []*traceotel.SessionNode `json:"trees"`
	}
	if err := json.Unmarshal([]byte(treeJSON), &parsed); err != nil {
		t.Fatalf("parsing sessions --tree JSON: %v\n%s", err, treeJSON)
	}
	if len(parsed.Trees) != 1 || len(parsed.Trees[0].Children) != 1 {
		t.Fatalf("expected 1 root with 1 child, got %+v", parsed.Trees)
	}
	if parsed.Trees[0].SubtreeTokensIn != 1500 {
		t.Fatalf("subtree tokens_in = %d, want 1500", parsed.Trees[0].SubtreeTokensIn)
	}

	// Verify /api/waterfall in local dashboard.
	e2, err := engine.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer e2.Close()
	h := newDashboardHandler(e2.DB.DB, 8787, "tok")
	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8787/api/waterfall", nil)
	req.Host = "127.0.0.1:8787"
	req.AddCookie(&http.Cookie{Name: "trace_dashboard_8787", Value: "tok"})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("/api/waterfall status %d: %s", rec.Code, rec.Body.String())
	}
	var wf []*traceotel.SessionNode
	if err := json.Unmarshal(rec.Body.Bytes(), &wf); err != nil || len(wf) != 1 || len(wf[0].Children) != 1 {
		t.Fatalf("unexpected /api/waterfall body: %s (err=%v)", rec.Body.String(), err)
	}
}
