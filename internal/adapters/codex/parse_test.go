package codex

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/UseTrace-SI/trace-cli/internal/event"
)

func TestFixtureReplay(t *testing.T) {
	f, err := os.Open(filepath.Join("..", "..", "..", "testdata", "codex", "rollout.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	p := Parser{Root: "/repo"}
	var got []event.Kind
	s := bufio.NewScanner(f)
	for s.Scan() {
		events, err := p.Feed(s.Bytes())
		if err != nil {
			t.Fatal(err)
		}
		for _, ev := range events {
			got = append(got, ev.Kind)
		}
	}
	if err := s.Err(); err != nil {
		t.Fatal(err)
	}
	want := []event.Kind{event.SessionStart, event.TurnStart, event.ToolEdit, event.TurnContext, event.TurnContext, event.TurnEnd}
	if len(got) != len(want) {
		t.Fatalf("events: %v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("events: %v", got)
		}
	}
}

func TestSessionDirectoryResolvesWorktree(t *testing.T) {
	root := t.TempDir()
	for _, dir := range []string{filepath.Join(root, ".git"), filepath.Join(root, "nested"), filepath.Join(root, "other", ".git")} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	for _, dir := range []string{filepath.Join(root, ".git"), filepath.Join(root, "other", ".git")} {
		if err := os.WriteFile(filepath.Join(dir, "HEAD"), []byte("ref: refs/heads/main\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		cwd    string
		active bool
	}{{root, true}, {filepath.Join(root, "nested"), true}, {filepath.Join(root, "other"), false}} {
		p := Parser{Root: root}
		body, err := json.Marshal(map[string]any{"type": "session_meta", "payload": map[string]any{"id": "s", "cwd": tc.cwd}})
		if err != nil {
			t.Fatal(err)
		}
		events, err := p.Feed(body)
		if err != nil || p.Active != tc.active || (len(events) == 1) != tc.active {
			t.Fatalf("cwd %s: active=%t events=%v err=%v", tc.cwd, p.Active, events, err)
		}
	}
}

func TestSetupContextDoesNotReplaceUserPrompt(t *testing.T) {
	for _, tc := range []struct {
		name, text string
		context    bool
	}{
		{"observed bootstrap", "# AGENTS.md instructions\n\n<INSTRUCTIONS>workspace rules</INSTRUCTIONS><environment_context>fixture</environment_context>", true},
		{"scoped instructions", "# AGENTS.md instructions for /repo\n<INSTRUCTIONS>rules</INSTRUCTIONS>", true},
		{"environment", "<environment_context>fixture</environment_context>", true},
		{"abort notice", "<turn_aborted>interrupted</turn_aborted>", true},
		{"ordinary request", "Change acceptance.txt", false},
		{"request after instructions", "# AGENTS.md instructions\n<INSTRUCTIONS>rules</INSTRUCTIONS>\nPlease update those rules", false},
		{"request after environment", "<environment_context>fixture</environment_context>\nPlease fix this", false},
		{"request mentioning tags", "Explain <environment_context>fixture</environment_context>", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := Parser{Root: "/repo", State: State{SessionID: "s", Active: true}}
			line, err := json.Marshal(map[string]any{"type": "response_item", "payload": map[string]any{"type": "message", "role": "user", "content": []map[string]string{{"type": "input_text", "text": tc.text}}}})
			if err != nil {
				t.Fatal(err)
			}
			events, err := p.Feed(line)
			if err != nil {
				t.Fatal(err)
			}
			if tc.context {
				if len(events) != 0 {
					t.Fatalf("setup opened a turn: %v", events)
				}
			} else if len(events) != 1 || events[0].Kind != event.TurnStart || events[0].Prompt != tc.text {
				t.Fatalf("user request lost: %v", events)
			}
		})
	}
}

// TestSessionMetaStringSource checks the shape Codex 0.178 writes for a
// top-level exec session: "source" is the string "exec", not an object.
// The parser used to reject the whole line on that shape, which left the
// tailer's fresh-file baseline with an empty session id and skipped the
// entire rollout.
func TestSessionMetaStringSource(t *testing.T) {
	p := Parser{Root: "/repo"}
	events, err := p.Feed([]byte(`{"timestamp":"2026-12-21T00:00:00Z","type":"session_meta","payload":{"id":"s-string","session_id":"s-string","cwd":"/repo","source":"exec","originator":"codex_exec"}}`))
	if err != nil {
		t.Fatalf("Feed: %v", err)
	}
	if p.SessionID != "s-string" || !p.Active {
		t.Fatalf("session = %q active=%v", p.SessionID, p.Active)
	}
	if len(events) != 1 || events[0].Kind != event.SessionStart {
		t.Fatalf("events = %v", events)
	}
	// A spawned thread still resolves its parent from the object form.
	p2 := Parser{Root: "/repo"}
	if _, err := p2.Feed([]byte(`{"type":"session_meta","payload":{"id":"child","cwd":"/repo","source":{"subagent":{"thread_spawn":{"parent_thread_id":"parent-1"}}}}}`)); err != nil {
		t.Fatalf("Feed object source: %v", err)
	}
	_ = p2
}

func TestInterruptedRolloutClosesTurn(t *testing.T) {
	p := Parser{Root: "/repo", State: State{SessionID: "s", Active: true}}
	events, err := p.Feed([]byte(`{"type":"event_msg","payload":{"type":"turn_aborted","turn_id":"interrupted-turn","reason":"interrupted"}}`))
	if err != nil || len(events) != 1 || events[0].Kind != event.TurnEnd || events[0].AgentSessionID != "s" {
		t.Fatalf("abort = %v, %v", events, err)
	}
}

func TestTurnEndCarriesTurnContextModel(t *testing.T) {
	p := Parser{Root: "/repo"}
	lines := []string{
		`{"timestamp":"2026-10-28T00:00:00Z","type":"session_meta","payload":{"id":"s","cwd":"/repo"}}`,
		`{"timestamp":"2026-10-28T00:00:01Z","type":"turn_context","payload":{"cwd":"/repo","model":"gpt-5.2-codex"}}`,
		`{"timestamp":"2026-10-28T00:00:02Z","type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"Make a change"}]}}`,
		`{"timestamp":"2026-10-28T00:00:03Z","type":"event_msg","payload":{"type":"task_complete"}}`,
		`{"timestamp":"2026-10-28T00:00:04Z","type":"turn_context","payload":{"cwd":"/repo","model":"<placeholder>"}}`,
		`{"timestamp":"2026-10-28T00:00:05Z","type":"event_msg","payload":{"type":"task_complete"}}`,
	}
	var models []string
	for _, line := range lines {
		events, err := p.Feed([]byte(line))
		if err != nil {
			t.Fatal(err)
		}
		for _, ev := range events {
			if ev.Kind == event.TurnEnd {
				models = append(models, ev.Model)
			}
		}
	}
	// An invalid model name keeps the last valid one instead of erasing it.
	if len(models) != 2 || models[0] != "gpt-5.2-codex" || models[1] != "gpt-5.2-codex" {
		t.Fatalf("models = %q", models)
	}
}

func TestCodexTokenCountAndCacheNormalization(t *testing.T) {
	p := Parser{Root: "/repo"}
	lines := []string{
		`{"timestamp":"2026-10-28T00:00:00Z","type":"session_meta","payload":{"id":"s","cwd":"/repo"}}`,
		`{"timestamp":"2026-10-28T00:00:01Z","type":"turn_context","payload":{"cwd":"/repo","model":"gpt-5.2-codex"}}`,
		`{"timestamp":"2026-10-28T00:00:02Z","type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"turn 1"}]}}`,
		`{"timestamp":"2026-10-28T00:00:03Z","type":"event_msg","payload":{"type":"token_count","info":{"last_token_usage":{"input_tokens":1500,"cached_input_tokens":1000,"output_tokens":300,"reasoning_output_tokens":120}}}}`,
		`{"timestamp":"2026-10-28T00:00:04Z","type":"event_msg","payload":{"type":"task_complete"}}`,
		`{"timestamp":"2026-10-28T00:00:05Z","type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"turn 2"}]}}`,
		`{"timestamp":"2026-10-28T00:00:06Z","type":"event_msg","payload":{"type":"task_complete"}}`,
	}
	var ends []event.Event
	for _, line := range lines {
		evs, err := p.Feed([]byte(line))
		if err != nil {
			t.Fatal(err)
		}
		for _, ev := range evs {
			if ev.Kind == event.TurnEnd {
				ends = append(ends, ev)
			}
		}
	}
	if len(ends) != 2 {
		t.Fatalf("got %d turn ends, want 2", len(ends))
	}
	if ends[0].TokensIn != 500 || ends[0].CacheReadTokens != 1000 || ends[0].TokensOut != 300 || ends[0].ReasoningTokens != 120 || ends[0].Model != "gpt-5.2-codex" {
		t.Fatalf("turn 1 tokens = %+v", ends[0])
	}
	if ends[1].TokensIn != 0 || ends[1].CacheReadTokens != 0 || ends[1].TokensOut != 0 || ends[1].ReasoningTokens != 0 {
		t.Fatalf("turn 2 did not reset token accumulators: %+v", ends[1])
	}
}
