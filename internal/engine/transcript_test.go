package engine

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/UseTrace-SI/trace-cli/internal/event"
	"github.com/UseTrace-SI/trace-cli/internal/testpath"
)

func TestClaudeTurnPersistsOnlyNewTranscriptContext(t *testing.T) {
	root := t.TempDir()
	if out, err := exec.Command("git", "-C", root, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("git init: %s: %v", out, err)
	}
	e, err := Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	if err := e.Baseline(); err != nil {
		t.Fatal(err)
	}
	transcript := filepath.Join(root, "session.jsonl")
	old := `{"type":"assistant","message":{"content":[{"type":"text","text":"old turn"}]}}` + "\n"
	if err := os.WriteFile(transcript, []byte(old), 0600); err != nil {
		t.Fatal(err)
	}
	at := time.Now().UnixMilli()
	ev := event.Event{Kind: event.TurnStart, Agent: "claude-code", AgentSessionID: "s", Worktree: root, At: at, Prompt: "make a change", TranscriptPath: transcript}
	if err := e.Process(ev); err != nil {
		t.Fatal(err)
	}
	newLine := `{"type":"assistant","message":{"content":[{"type":"thinking","thinking":"because test needs it"},{"type":"tool_use","name":"Read","input":{"file_path":` + testpath.Quote(filepath.Join(root, "main.go")) + `}}]}}` + "\n"
	f, err := os.OpenFile(transcript, os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(newLine); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	ev.Kind = event.TurnEnd
	ev.Text = "Final answer from Stop"
	ev.At++
	if err := e.Process(ev); err != nil {
		t.Fatal(err)
	}
	var reasoning, calls, files string
	if err := e.DB.QueryRow("SELECT reasoning,tool_calls,files_read FROM turns WHERE seq=1").Scan(&reasoning, &calls, &files); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(reasoning, "old turn") || !strings.Contains(reasoning, "because test needs it") || !strings.Contains(reasoning, "Final answer from Stop") || !strings.Contains(calls, "Read") || files != `["main.go"]` {
		t.Fatalf("reasoning=%q calls=%q files=%q", reasoning, calls, files)
	}
}

func TestTurnRecordsModelFromTranscriptOrEvent(t *testing.T) {
	root := t.TempDir()
	if out, err := exec.Command("git", "-C", root, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("git init: %s: %v", out, err)
	}
	e, err := Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	if err := e.Baseline(); err != nil {
		t.Fatal(err)
	}
	transcript := filepath.Join(root, "session.jsonl")
	if err := os.WriteFile(transcript, nil, 0600); err != nil {
		t.Fatal(err)
	}
	at := time.Now().UnixMilli()
	ev := event.Event{Kind: event.TurnStart, Agent: "claude-code", AgentSessionID: "s", Worktree: root, At: at, Prompt: "one", TranscriptPath: transcript}
	if err := e.Process(ev); err != nil {
		t.Fatal(err)
	}
	line := `{"type":"assistant","message":{"model":"claude-opus-5-5","content":[{"type":"text","text":"done"}]}}` + "\n"
	if err := os.WriteFile(transcript, []byte(line), 0600); err != nil {
		t.Fatal(err)
	}
	ev.Kind, ev.At, ev.Model = event.TurnEnd, at+1, "ignored-when-transcript-names-one"
	if err := e.Process(ev); err != nil {
		t.Fatal(err)
	}
	// A turn without a transcript keeps the model its end event reports.
	codex := event.Event{Kind: event.TurnStart, Agent: "codex", AgentSessionID: "c", Worktree: root, At: at + 2, Prompt: "two"}
	if err := e.Process(codex); err != nil {
		t.Fatal(err)
	}
	codex.Kind, codex.At, codex.Model = event.TurnEnd, at+3, "gpt-5.2-codex"
	if err := e.Process(codex); err != nil {
		t.Fatal(err)
	}
	// A turn whose agent reports nothing stays empty.
	plain := event.Event{Kind: event.TurnStart, Agent: "codex", AgentSessionID: "d", Worktree: root, At: at + 4, Prompt: "three"}
	if err := e.Process(plain); err != nil {
		t.Fatal(err)
	}
	plain.Kind, plain.At = event.TurnEnd, at+5
	if err := e.Process(plain); err != nil {
		t.Fatal(err)
	}
	rows, err := e.DB.Query("SELECT COALESCE(model,'') FROM turns ORDER BY seq")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var got []string
	for rows.Next() {
		var m string
		if err := rows.Scan(&m); err != nil {
			t.Fatal(err)
		}
		got = append(got, m)
	}
	if strings.Join(got, ",") != "claude-opus-5-5,gpt-5.2-codex," {
		t.Fatalf("models = %q", got)
	}
}

func TestTurnEndComputesCostUSDAndCacheTokensWithoutShrinkDoubleCount(t *testing.T) {
	root := t.TempDir()
	if out, err := exec.Command("git", "-C", root, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("git init: %s: %v", out, err)
	}
	e, err := Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	if err := e.Baseline(); err != nil {
		t.Fatal(err)
	}
	transcript := filepath.Join(root, "claude.jsonl")
	if err := os.WriteFile(transcript, nil, 0600); err != nil {
		t.Fatal(err)
	}
	at := time.Now().UnixMilli()
	ev := event.Event{Kind: event.TurnStart, Agent: "claude-code", AgentSessionID: "cost-s", Worktree: root, At: at, Prompt: "first", TranscriptPath: transcript}
	if err := e.Process(ev); err != nil {
		t.Fatal(err)
	}
	pad := strings.Repeat("x", 500)
	t1Lines := `{"type":"user","uuid":"u1","message":{"content":"first ` + pad + `"}}` + "\n" +
		`{"type":"assistant","uuid":"a1","message":{"model":"claude-sonnet-4-5-20250929","usage":{"input_tokens":100000,"output_tokens":20000,"cache_read_input_tokens":500000,"cache_creation_input_tokens":50000},"content":[{"type":"text","text":"done 1"}]}}` + "\n"
	if err := os.WriteFile(transcript, []byte(t1Lines), 0600); err != nil {
		t.Fatal(err)
	}
	ev.Kind, ev.At = event.TurnEnd, at+1
	if err := e.Process(ev); err != nil {
		t.Fatal(err)
	}

	// Turn 2: shrink transcript (removing user padding) while preserving a1 and adding a2.
	ev = event.Event{Kind: event.TurnStart, Agent: "claude-code", AgentSessionID: "cost-s", Worktree: root, At: at + 2, Prompt: "second", TranscriptPath: transcript}
	if err := e.Process(ev); err != nil {
		t.Fatal(err)
	}
	t2Lines := `{"type":"assistant","uuid":"a1","message":{"model":"claude-sonnet-4-5-20250929","usage":{"input_tokens":100000,"output_tokens":20000,"cache_read_input_tokens":500000,"cache_creation_input_tokens":50000},"content":[{"type":"text","text":"done 1"}]}}` + "\n" +
		`{"type":"assistant","uuid":"a2","message":{"model":"claude-sonnet-4-5-20250929","usage":{"input_tokens":10000,"output_tokens":5000,"cache_read_input_tokens":20000,"cache_creation_input_tokens":0},"content":[{"type":"text","text":"done 2"}]}}` + "\n"
	if err := os.WriteFile(transcript, []byte(t2Lines), 0600); err != nil {
		t.Fatal(err)
	}
	ev.Kind, ev.At = event.TurnEnd, at+3
	if err := e.Process(ev); err != nil {
		t.Fatal(err)
	}

	// Turn 3: Codex rollout TurnEnd with tokens and reasoning tokens.
	codex := event.Event{Kind: event.TurnStart, Agent: "codex", AgentSessionID: "codex-s", Worktree: root, At: at + 4, Prompt: "third"}
	if err := e.Process(codex); err != nil {
		t.Fatal(err)
	}
	codex.Kind, codex.At, codex.Model = event.TurnEnd, at+5, "gpt-5.2-codex"
	codex.TokensIn, codex.CacheReadTokens, codex.TokensOut, codex.ReasoningTokens = 100_000, 200_000, 10_000, 4_000
	if err := e.Process(codex); err != nil {
		t.Fatal(err)
	}

	type row struct {
		tin, tout, cread, cwrite, reas int64
		cost                           float64
		src                            string
	}
	rows, err := e.DB.Query("SELECT COALESCE(tokens_in,0),COALESCE(tokens_out,0),COALESCE(cache_read_tokens,0),COALESCE(cache_write_tokens,0),COALESCE(reasoning_tokens,0),COALESCE(cost_usd,0),COALESCE(pricing_source,'') FROM turns ORDER BY seq")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var got []row
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.tin, &r.tout, &r.cread, &r.cwrite, &r.reas, &r.cost, &r.src); err != nil {
			t.Fatal(err)
		}
		got = append(got, r)
	}
	if len(got) != 3 {
		t.Fatalf("got %d turns, want 3", len(got))
	}
	// Turn 1: 0.9375 USD
	if got[0].tin != 100000 || got[0].cread != 500000 || got[0].cwrite != 50000 || got[0].src != "catalog" || got[0].cost < 0.93 || got[0].cost > 0.94 {
		t.Fatalf("turn 1 = %+v", got[0])
	}
	// Turn 2: strictly turn 2 tokens only (no double-count of turn 1!)
	if got[1].tin != 10000 || got[1].tout != 5000 || got[1].cread != 20000 || got[1].cwrite != 0 || got[1].src != "catalog" || got[1].cost <= 0 {
		t.Fatalf("turn 2 = %+v", got[1])
	}
	// Turn 3: Codex gpt-5.2-codex (0.175 + 0.035 + 0.14 = 0.35 USD)
	if got[2].tin != 100000 || got[2].cread != 200000 || got[2].tout != 10000 || got[2].reas != 4000 || got[2].src != "catalog" || got[2].cost < 0.349 || got[2].cost > 0.351 {
		t.Fatalf("turn 3 = %+v", got[2])
	}
}
