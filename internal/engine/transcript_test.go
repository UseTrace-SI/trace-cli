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
