package adapters

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/UseTrace-SI/trace-cli/internal/event"
)

func hookEvents(t *testing.T, agent, name, root string, payload any) []event.Event {
	t.Helper()
	body, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	a, global := ForHook(agent)
	call := NewHookCall(a.Name(), agent, name, global, bytes.NewReader(body))
	got, err := call.Body()
	if err != nil {
		t.Fatal(err)
	}
	if len(got) > maxHookPayload {
		t.Fatalf("kept %d bytes", len(got))
	}
	events, err := DecodeHook(a, call, got, root)
	if err != nil {
		t.Fatal(err)
	}
	return events
}

// The path and session follow the content, as they can in any JSON object.
func TestLargeWriteIsStillRecorded(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "big.txt")
	for name, content := range map[string]string{
		"lines":    strings.Repeat("a \"line\" of \\ text\n", 400_000),
		"one line": strings.Repeat("é", 3<<20),
	} {
		t.Run(name, func(t *testing.T) {
			events := hookEvents(t, "claude-code", "PostToolUse", root, map[string]any{
				"hook_event_name": "PostToolUse", "session_id": "s1", "tool_name": "Write", "tool_use_id": "t1", "cwd": root,
				"tool_input": map[string]any{"content": content, "file_path": path},
			})
			if len(events) != 1 || events[0].Kind != event.ToolEdit || events[0].AgentSessionID != "s1" ||
				len(events[0].Paths) != 1 || events[0].Paths[0] != path {
				t.Fatalf("events: %+v", events)
			}
			events = hookEvents(t, "cursor", "afterFileEdit", root, map[string]any{
				"conversation_id": "c1", "edits": []any{map[string]string{"new_string": content}}, "file_path": path,
			})
			if len(events) != 1 || events[0].AgentSessionID != "c1" || len(events[0].Paths) != 1 || events[0].Paths[0] != path {
				t.Fatalf("cursor events: %+v", events)
			}
		})
	}
}

func TestLongPromptKeepsWholeLines(t *testing.T) {
	line := "please read this line\n"
	prompt := strings.Repeat(line, (5<<20)/len(line))
	events := hookEvents(t, "claude-code", "UserPromptSubmit", t.TempDir(), map[string]any{"session_id": "s1", "prompt": prompt})
	if len(events) != 1 {
		t.Fatalf("events: %+v", events)
	}
	kept, ok := strings.CutSuffix(events[0].Prompt, cutMark)
	if !ok || !strings.HasPrefix(prompt, kept) || !strings.HasSuffix(kept, line) || len(kept) < maxLongText*9/10 || len(kept) > maxLongText {
		t.Fatalf("kept %d bytes, marked %t", len(kept), ok)
	}
}

// The cut falls inside a quoted value, whose second word redaction would keep.
func TestCutTextHoldsNoPartOfASecret(t *testing.T) {
	prompt := "first line\n" + strings.Repeat("x ", maxLongText/2-20) + `PASSWORD="correct horse battery` + strings.Repeat(" staple", 1<<20) + `"`
	events := hookEvents(t, "claude-code", "UserPromptSubmit", t.TempDir(), map[string]any{"session_id": "s1", "prompt": prompt})
	if len(events) != 1 || events[0].Prompt != "first line\n"+cutMark {
		t.Fatalf("prompt is %d bytes", len(events[0].Prompt))
	}
}

func TestPayloadLimits(t *testing.T) {
	exact := `{"a":"` + strings.Repeat("b", maxHookPayload-8) + `"}`
	if got, err := readPayload(strings.NewReader(exact)); err != nil || string(got) != exact {
		t.Fatalf("a payload at the limit was changed: %d bytes, %v", len(got), err)
	}
	// Many short texts cannot be shortened.
	many := "[" + strings.Repeat(`"abcdefgh",`, 1<<20) + `""]`
	if _, err := readPayload(strings.NewReader(many)); err != errPayloadTooLarge {
		t.Fatalf("error: %v", err)
	}
}

func BenchmarkReadLargePayload(b *testing.B) {
	body := `{"content":"` + strings.Repeat("some text of a file ", 16<<20/20) + `"}`
	b.SetBytes(int64(len(body)))
	for b.Loop() {
		if _, err := readPayload(strings.NewReader(body)); err != nil {
			b.Fatal(err)
		}
	}
}
