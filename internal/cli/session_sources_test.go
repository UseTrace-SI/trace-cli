package cli

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/UseTrace-SI/trace-cli/internal/adapters/claudecode"
	"github.com/UseTrace-SI/trace-cli/internal/engine"
	"github.com/UseTrace-SI/trace-cli/internal/event"
	"github.com/UseTrace-SI/trace-cli/internal/testpath"
)

func TestCodexSourcesPreferHooksPerSession(t *testing.T) {
	var got []event.Event
	s := newSessionSources(func(ev event.Event) error { got = append(got, ev); return nil })
	hook := event.Event{Agent: "codex", AgentSessionID: "hooked", Kind: event.SessionStart}
	if err := s.hook(hook); err != nil {
		t.Fatal(err)
	}
	for _, kind := range []event.Kind{event.TurnStart, event.ToolEdit, event.TurnEnd, event.TurnContext} {
		hook.Kind = kind
		if err := s.hook(hook); err != nil {
			t.Fatal(err)
		}
	}
	got = nil
	for _, ev := range []event.Event{
		{Agent: "codex", AgentSessionID: "hooked", Kind: event.TurnStart},
		{Agent: "codex", AgentSessionID: "hooked", Kind: event.ToolEdit},
		{Agent: "codex", AgentSessionID: "hooked", Kind: event.TurnEnd}, // its hook can have been lost
		{Agent: "codex", AgentSessionID: "hooked", Kind: event.TurnContext, ContextType: "response"},
		{Agent: "codex", AgentSessionID: "hooked", Kind: event.TurnContext, ContextType: "thinking"},
		{Agent: "codex", AgentSessionID: "transcript-only", Kind: event.TurnStart},
	} {
		if err := s.transcript(ev); err != nil {
			t.Fatal(err)
		}
	}
	if len(got) != 4 || got[0].Kind != event.TurnEnd || got[1].ContextType != "response" || got[2].ContextType != "thinking" || got[3].AgentSessionID != "transcript-only" {
		t.Fatalf("events: %+v", got)
	}
}

func TestCodexSourcesAllowUnobservedHookKinds(t *testing.T) {
	var got []event.Event
	s := newSessionSources(func(ev event.Event) error { got = append(got, ev); return nil })
	ev := event.Event{Agent: "codex", AgentSessionID: "s", Kind: event.SessionStart}
	if err := s.hook(ev); err != nil {
		t.Fatal(err)
	}
	ev.Kind = event.TurnStart
	if err := s.transcript(ev); err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[1].Kind != event.TurnStart {
		t.Fatalf("partial trust lost transcript fallback: %+v", got)
	}
}

func TestCodexSourcesPreserveUnobservedTools(t *testing.T) {
	var got []event.Event
	s := newSessionSources(func(ev event.Event) error { got = append(got, ev); return nil })
	ev := event.Event{Agent: "codex", AgentSessionID: "s", Kind: event.ToolEdit, ToolName: "exec_command"}
	if err := s.hook(ev); err != nil {
		t.Fatal(err)
	}
	if err := s.transcript(ev); err != nil {
		t.Fatal(err)
	}
	ev.ToolName = "custom_tool"
	if err := s.transcript(ev); err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[1].ToolName != "custom_tool" {
		t.Fatalf("unobserved tool lost: %+v", got)
	}
}

func TestFailedHookLeavesTranscriptFallback(t *testing.T) {
	failed := true
	count := 0
	s := newSessionSources(func(event.Event) error {
		if failed {
			failed = false
			return errors.New("failure")
		}
		count++
		return nil
	})
	ev := event.Event{Agent: "codex", AgentSessionID: "s", Kind: event.TurnStart}
	if err := s.hook(ev); err == nil {
		t.Fatal("expected hook failure")
	}
	if err := s.transcript(ev); err != nil || count != 1 {
		t.Fatalf("transcript fallback: %d %v", count, err)
	}
}

func TestCodexHookedStatePruning(t *testing.T) {
	for _, tc := range []struct {
		name          string
		prepare       func(*sessionSources)
		wantProcessed bool
	}{
		{"active session suppresses fallback", func(*sessionSources) {}, false},
		{"session end clears state", func(s *sessionSources) {
			if err := s.hook(event.Event{Agent: "codex", AgentSessionID: "s", Kind: event.SessionEnd}); err != nil {
				t.Error(err)
			}
		}, true},
		{"expired session clears state", func(s *sessionSources) {
			s.hookedAt[sessionKey{"codex", "s"}] = time.Now().Add(-2 * hookedTTL)
		}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			processed := 0
			s := newSessionSources(func(event.Event) error { processed++; return nil })
			if err := s.hook(event.Event{Agent: "codex", AgentSessionID: "s", Kind: event.TurnStart}); err != nil {
				t.Fatal(err)
			}
			tc.prepare(s)
			processed = 0
			if err := s.transcript(event.Event{Agent: "codex", AgentSessionID: "s", Kind: event.TurnStart}); err != nil {
				t.Fatal(err)
			}
			if got := processed > 0; got != tc.wantProcessed {
				t.Fatalf("transcript processed = %t, want %t", got, tc.wantProcessed)
			}
		})
	}
}

func TestCodexHookedMapDoesNotGrowAcrossSessions(t *testing.T) {
	s := newSessionSources(func(event.Event) error { return nil })
	for i := 0; i < 100; i++ {
		session := strconv.Itoa(i)
		if err := s.hook(event.Event{Agent: "codex", AgentSessionID: session, Kind: event.TurnStart}); err != nil {
			t.Fatal(err)
		}
		if err := s.hook(event.Event{Agent: "codex", AgentSessionID: session, Kind: event.SessionEnd}); err != nil {
			t.Fatal(err)
		}
	}
	if len(s.hooked) != 0 || len(s.hookedAt) != 0 {
		t.Fatalf("dedup state retained: hooked=%d at=%d", len(s.hooked), len(s.hookedAt))
	}
}

func TestCodexSourcesDoNotDuplicateTurn(t *testing.T) {
	root := t.TempDir()
	if out, err := exec.Command("git", "-C", root, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("git init: %s %v", out, err)
	}
	path := filepath.Join(root, "main.txt")
	if err := os.WriteFile(path, []byte("before"), 0600); err != nil {
		t.Fatal(err)
	}
	e, err := engine.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	if err := e.Baseline(); err != nil {
		t.Fatal(err)
	}
	s := newSessionSources(e.Process)
	ev := event.Event{Agent: "codex", AgentSessionID: "s", Worktree: root, At: time.Now().UnixMilli(), Kind: event.SessionStart}
	if err := s.hook(ev); err != nil {
		t.Fatal(err)
	}
	ev.Kind, ev.Prompt = event.TurnStart, "fix"
	if err := s.hook(ev); err != nil {
		t.Fatal(err)
	}
	if err := s.transcript(ev); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("after"), 0600); err != nil {
		t.Fatal(err)
	}
	ev.Kind, ev.Prompt, ev.Paths = event.ToolEdit, "", []string{path}
	if err := s.hook(ev); err != nil {
		t.Fatal(err)
	}
	if err := s.transcript(ev); err != nil {
		t.Fatal(err)
	}
	ev.Kind, ev.Paths = event.TurnEnd, nil
	if err := s.hook(ev); err != nil {
		t.Fatal(err)
	}
	if err := s.transcript(ev); err != nil {
		t.Fatal(err)
	}
	var turns, operations int
	if err := e.DB.QueryRow("SELECT COUNT(*) FROM turns").Scan(&turns); err != nil {
		t.Fatal(err)
	}
	if err := e.DB.QueryRow("SELECT COUNT(*) FROM ops WHERE source='tool' AND start_line IS NULL").Scan(&operations); err != nil {
		t.Fatal(err)
	}
	if turns != 1 || operations != 1 {
		t.Fatalf("turns=%d tool operations=%d", turns, operations)
	}
}

// Only agents whose adapter reports HooksSupersedeSessions are deduplicated.
func TestSessionSourcesSupersedeOnlyHookPreferredAgents(t *testing.T) {
	s := newSessionSources(func(event.Event) error { return nil })
	if !s.supersede["codex"] || len(s.supersede) != 1 {
		t.Fatalf("superseded agents: %v", s.supersede)
	}
	var got []event.Event
	s.process = func(ev event.Event) error { got = append(got, ev); return nil }
	ev := event.Event{Agent: "opencode", AgentSessionID: "s", Kind: event.TurnStart}
	if err := s.hook(ev); err != nil {
		t.Fatal(err)
	}
	if err := s.transcript(ev); err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || len(s.hooked) != 0 {
		t.Fatalf("events %+v, state %v", got, s.hooked)
	}
}

// With Trace hooks in both the project's and the user's Claude settings (or a
// plugin that also records), Claude Code runs every callback twice. One prompt
// must still produce one turn and each tool call one operation.
func TestClaudeHookDedupeRecordsOneTurn(t *testing.T) {
	root := competitiveRepo(t)
	e, err := engine.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	s := newSessionSources(e.Process)
	file := filepath.Join(root, "a.go")
	deliverTwice := func(name, payload string) {
		t.Helper()
		events, err := claudecode.ParseEvents(name, []byte(payload), root)
		if err != nil {
			t.Fatal(err)
		}
		for range 2 {
			for _, ev := range events {
				if err := s.hook(ev); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
	deliverTwice("SessionStart", `{"session_id":"dup","hook_event_name":"SessionStart"}`)
	deliverTwice("UserPromptSubmit", `{"session_id":"dup","hook_event_name":"UserPromptSubmit","prompt":"write a.go"}`)
	if err := os.WriteFile(file, []byte("package a\n"), 0644); err != nil {
		t.Fatal(err)
	}
	deliverTwice("PostToolUse", `{"session_id":"dup","hook_event_name":"PostToolUse","tool_name":"Write","tool_use_id":"toolu_1","tool_input":{"file_path":`+testpath.Quote(file)+`}}`)
	if err := os.WriteFile(file, []byte("package a\n\nfunc A() {}\n"), 0644); err != nil {
		t.Fatal(err)
	}
	deliverTwice("PostToolUse", `{"session_id":"dup","hook_event_name":"PostToolUse","tool_name":"Edit","tool_use_id":"toolu_2","tool_input":{"file_path":`+testpath.Quote(file)+`}}`)
	deliverTwice("Stop", `{"session_id":"dup","hook_event_name":"Stop","last_assistant_message":"done"}`)
	var turns, ops int
	var toolCalls string
	if err := e.DB.QueryRow("SELECT COUNT(*), COALESCE(MAX(tool_calls),'') FROM turns").Scan(&turns, &toolCalls); err != nil {
		t.Fatal(err)
	}
	if err := e.DB.QueryRow("SELECT COUNT(*) FROM ops WHERE source='tool' AND path='a.go'").Scan(&ops); err != nil {
		t.Fatal(err)
	}
	if turns != 1 || ops != 2 || strings.Count(toolCalls, `"name"`) != 2 {
		t.Fatalf("turns=%d ops=%d tool_calls=%s", turns, ops, toolCalls)
	}
}

func TestToolCallDedupeIgnoresFailedDeliveryAndExpires(t *testing.T) {
	fail := true
	var processed int
	s := newSessionSources(func(event.Event) error {
		if fail {
			return errors.New("busy")
		}
		processed++
		return nil
	})
	ev := event.Event{Agent: "claude-code", AgentSessionID: "s", Kind: event.ToolEdit, ToolUseID: "toolu_1"}
	if err := s.hook(ev); err == nil {
		t.Fatal("failure not returned")
	}
	fail = false
	for range 3 {
		if err := s.hook(ev); err != nil {
			t.Fatal(err)
		}
	}
	if processed != 1 {
		t.Fatalf("processed %d times, want a retried call once", processed)
	}
	if !s.repeatedToolCall(ev, time.Now()) || s.repeatedToolCall(ev, time.Now().Add(toolCallTTL+time.Second)) {
		t.Fatal("tool call memory does not expire")
	}
	other := ev
	other.ToolUseID = ""
	for range 2 {
		if err := s.hook(other); err != nil {
			t.Fatal(err)
		}
	}
	if processed != 3 {
		t.Fatalf("events without a tool call ID were dropped: %d", processed)
	}
}
