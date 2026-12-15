package agy

import (
	"bufio"
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/UseTrace-SI/trace-cli/internal/event"
	"github.com/UseTrace-SI/trace-cli/internal/testpath"
)

func TestHookFixtureReplay(t *testing.T) {
	f, err := os.Open(filepath.Join("..", "..", "..", "testdata", "agy", "hooks.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	want := []event.Kind{event.SessionStart, event.TurnStart, event.ToolEdit, event.TurnEnd}
	var got []event.Kind
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		var row struct {
			Event   string          `json:"event"`
			Payload json.RawMessage `json:"payload"`
		}
		if err := json.Unmarshal(scanner.Bytes(), &row); err != nil {
			t.Fatal(err)
		}
		payload := bytes.ReplaceAll(row.Payload, []byte(`"/repo/main.go"`), []byte(testpath.JSON("/repo/main.go")))
		events, err := Parse(row.Event, payload, testpath.Abs("/repo"))
		if err != nil || len(events) != 1 {
			t.Fatalf("event=%s events=%+v err=%v", row.Event, events, err)
		}
		got = append(got, events[0].Kind)
		if row.Event == "PostToolUse" && (events[0].ToolName != "replace_file_content" || len(events[0].Paths) != 1 || events[0].Paths[0] != testpath.Abs("/repo/main.go")) {
			t.Fatalf("tool event=%+v", events[0])
		}
	}
	if err := scanner.Err(); err != nil {
		t.Fatal(err)
	}
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for i := range got {
		if got[i] != want[i] {
			t.Fatalf("got %v, want %v", got, want)
		}
	}
}

func TestStopWaitsUntilFullyIdle(t *testing.T) {
	events, err := Parse("Stop", []byte(`{"conversationId":"s","fullyIdle":false}`), "/repo")
	if err != nil || len(events) != 0 {
		t.Fatalf("events=%v err=%v", events, err)
	}
}

func TestTranscriptContext(t *testing.T) {
	source, err := os.ReadFile(filepath.Join("..", "..", "..", "testdata", "agy", "transcript.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	// The fixture names /repo/main.go; on Windows the same file under C:\repo.
	source = bytes.ReplaceAll(source, []byte(`"/repo/`), []byte(strings.TrimSuffix(testpath.JSON("/repo/"), `"`)))
	path := filepath.Join(t.TempDir(), "transcript.jsonl")
	if err := os.WriteFile(path, source, 0600); err != nil {
		t.Fatal(err)
	}
	prompt, offset, err := LatestPrompt(path)
	if err != nil || prompt != "Update main.go" || offset != 0 {
		t.Fatalf("prompt=%q offset=%d err=%v", prompt, offset, err)
	}
	ctx, next, err := ReadTranscript(path, offset, testpath.Abs("/repo"))
	if err != nil {
		t.Fatal(err)
	}
	if ctx.Prompt != prompt || !strings.Contains(ctx.Reasoning, "function needs a guard") ||
		!strings.Contains(ctx.Reasoning, "Added the guard") || ctx.FilesRead != `["main.go"]` ||
		len(ctx.WrittenPaths) != 1 || ctx.WrittenPaths[0] != "main.go" ||
		strings.Contains(ctx.ToolCalls, "do not store this") || next != int64(len(source)) {
		t.Fatalf("context=%+v offset=%d", ctx, next)
	}
}

// Antigravity CLI 1.5 names its file tools write_file and edit_file and passes
// the target as Path (relative or absolute).
func TestCurrentFileToolNames(t *testing.T) {
	for _, tc := range []struct{ tool, path, want string }{
		{"write_file", "acceptance.txt", testpath.Abs("/repo/acceptance.txt")},
		{"edit_file", testpath.Abs("/repo/main.go"), testpath.Abs("/repo/main.go")},
	} {
		body := `{"conversationId":"c","toolCall":{"name":"` + tc.tool + `","args":{"Path":` + testpath.Quote(tc.path) + `}}}`
		evs, err := Parse("PostToolUse", []byte(body), testpath.Abs("/repo"))
		if err != nil || len(evs) != 1 || evs[0].ToolName != tc.tool || len(evs[0].Paths) != 1 || evs[0].Paths[0] != tc.want {
			t.Fatalf("%s: %+v, %v", tc.tool, evs, err)
		}
	}
	if evs, err := Parse("PostToolUse", []byte(`{"conversationId":"c","toolCall":{"name":"read_file","args":{"Path":"a"}}}`), testpath.Abs("/repo")); err != nil || evs != nil {
		t.Fatalf("read_file: %+v, %v", evs, err)
	}
}

func TestReadTranscriptRejectsSymlinkEscapeAndShrinkReplay(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	secretFile := filepath.Join(outside, "outside.txt")
	if err := os.WriteFile(secretFile, []byte("outside secret"), 0600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "escape.txt")
	if err := os.Symlink(secretFile, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	inside := filepath.Join(root, "inside.go")
	if err := os.WriteFile(inside, []byte("package main\n"), 0600); err != nil {
		t.Fatal(err)
	}
	transcript := filepath.Join(t.TempDir(), "transcript.jsonl")
	lines := `{"type":"USER_INPUT","status":"DONE","content":"turn 1"}` + "\n" +
		`{"type":"PLANNER_RESPONSE","status":"DONE","content":"old reply"}` + "\n" +
		`{"type":"USER_INPUT","status":"DONE","content":"turn 2"}` + "\n" +
		`{"type":"PLANNER_RESPONSE","status":"DONE","content":"new reply","tool_calls":[` +
		`{"name":"view_file","args":{"AbsolutePath":` + testpath.Quote(link) + `}},` +
		`{"name":"write_to_file","args":{"TargetFile":` + testpath.Quote(link) + `}},` +
		`{"name":"view_file","args":{"AbsolutePath":` + testpath.Quote(inside) + `}}]}` + "\n"
	if err := os.WriteFile(transcript, []byte(lines), 0600); err != nil {
		t.Fatal(err)
	}
	// Pass offset larger than file size to simulate shrink/compaction.
	ctx, _, err := ReadTranscript(transcript, int64(len(lines))+500, root)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(ctx.Reasoning, "old reply") || !strings.Contains(ctx.Reasoning, "new reply") {
		t.Fatalf("shrink replayed prior turn: %q", ctx.Reasoning)
	}
	if strings.Contains(ctx.FilesRead, "escape.txt") || len(ctx.WrittenPaths) != 0 {
		t.Fatalf("symlink escape not rejected: filesRead=%q written=%v", ctx.FilesRead, ctx.WrittenPaths)
	}
	if ctx.FilesRead != `["inside.go"]` {
		t.Fatalf("filesRead = %q, want [\"inside.go\"]", ctx.FilesRead)
	}
}
