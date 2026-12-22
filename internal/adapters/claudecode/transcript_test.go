package claudecode

import (
	"bytes"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/UseTrace-SI/trace-cli/internal/agenttest"
	"github.com/UseTrace-SI/trace-cli/internal/testpath"
)

func TestReadTranscriptCompleteLinesAndRedaction(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "session.jsonl")
	secret := "ghp_" + strings.Repeat("a", 36)
	first := `{"type":"assistant","message":{"content":[{"type":"thinking","thinking":"checking ` + secret + `"},{"type":"tool_use","name":"Read","input":{"file_path":` + testpath.Quote(filepath.Join(root, "main.go")) + `}}]}}` + "\n"
	partial := `{"type":"assistant","message":{"content":[{"type":"text","text":"done"}]}}`
	if err := os.WriteFile(path, []byte(first+partial), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, offset, err := ReadTranscript(path, 0, root)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(ctx.Reasoning, secret) || !strings.Contains(ctx.Reasoning, "redacted") {
		t.Fatalf("secret not redacted: %q", ctx.Reasoning)
	}
	if ctx.FilesRead != `["main.go"]` || !strings.Contains(ctx.ToolCalls, "Read") || offset != int64(len(first)) {
		t.Fatalf("context=%+v offset=%d", ctx, offset)
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString("\n"); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	ctx, _, err = ReadTranscript(path, offset, root)
	if err != nil || ctx.Reasoning != "Assistant response: done" {
		t.Fatalf("context=%+v err=%v", ctx, err)
	}
}

func TestReadTranscriptSkipsSecretFilePath(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "session.jsonl")
	line := `{"type":"assistant","message":{"content":[{"type":"tool_use","name":"Read","input":{"file_path":` + testpath.Quote(filepath.Join(root, ".env")) + `}}]}}` + "\n"
	if err := os.WriteFile(path, []byte(line), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, _, err := ReadTranscript(path, 0, root)
	if err != nil || ctx.FilesRead != "" || ctx.ToolCalls != "" {
		t.Fatalf("context=%+v err=%v", ctx, err)
	}
}

func TestReadTranscriptRecordsLastReportedModel(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "session.jsonl")
	lines := `{"type":"assistant","message":{"model":"claude-sonnet-5-5","content":[{"type":"text","text":"first"}]}}` + "\n" +
		`{"type":"assistant","message":{"model":"claude-opus-5-5","content":[{"type":"text","text":"second"}]}}` + "\n" +
		`{"type":"assistant","message":{"model":"<synthetic>","content":[{"type":"text","text":"interrupted"}]}}` + "\n"
	if err := os.WriteFile(path, []byte(lines), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, _, err := ReadTranscript(path, 0, root)
	if err != nil {
		t.Fatal(err)
	}
	if ctx.Model != "claude-opus-5-5" {
		t.Fatalf("model = %q", ctx.Model)
	}
}

func TestReadTranscriptCursorCacheTokensAndShrinkNoDoubleCount(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "session.jsonl")
	padding := strings.Repeat(" ", 400)
	turn1 := `{"type":"user","uuid":"u1","message":{"content":"first prompt` + padding + `"}}` + "\n" +
		`{"type":"assistant","uuid":"a1","message":{"model":"claude-sonnet-4-5","usage":{"input_tokens":1000,"output_tokens":200,"cache_read_input_tokens":5000,"cache_creation_input_tokens":800},"content":[{"type":"text","text":"turn1"}]}}` + "\n"
	if err := os.WriteFile(path, []byte(turn1), 0600); err != nil {
		t.Fatal(err)
	}
	ctx1, offset1, entry1, err := ReadTranscriptCursor(path, 0, 0, "", root)
	if err != nil {
		t.Fatal(err)
	}
	if ctx1.TokensIn != 1000 || ctx1.TokensOut != 200 || ctx1.CacheReadTokens != 5000 || ctx1.CacheWriteTokens != 800 || entry1 != "uuid:a1" {
		t.Fatalf("turn1 ctx=%+v entry=%q", ctx1, entry1)
	}

	// Simulate rewrite/compaction that shrinks file below offset1 while keeping a1 + adding a2.
	shrunkWithAnchor := `{"type":"assistant","uuid":"a1","message":{"model":"claude-sonnet-4-5","usage":{"input_tokens":1000,"output_tokens":200,"cache_read_input_tokens":5000,"cache_creation_input_tokens":800},"content":[{"type":"text","text":"turn1"}]}}` + "\n" +
		`{"type":"assistant","uuid":"a2","message":{"model":"claude-sonnet-4-5","usage":{"input_tokens":300,"output_tokens":50,"cache_read_input_tokens":1200,"cache_creation_input_tokens":0},"content":[{"type":"text","text":"turn2"}]}}` + "\n"
	if int64(len(shrunkWithAnchor)) >= offset1 {
		// Ensure file actually shrank relative to offset1.
		offset1 = int64(len(shrunkWithAnchor)) + 200
	}
	if err := os.WriteFile(path, []byte(shrunkWithAnchor), 0600); err != nil {
		t.Fatal(err)
	}
	ctx2, offset2, entry2, err := ReadTranscriptCursor(path, offset1, 0, entry1, root)
	if err != nil {
		t.Fatal(err)
	}
	if ctx2.TokensIn != 300 || ctx2.TokensOut != 50 || ctx2.CacheReadTokens != 1200 || ctx2.CacheWriteTokens != 0 || strings.Contains(ctx2.Reasoning, "turn1") || entry2 != "uuid:a2" {
		t.Fatalf("shrunk-with-anchor double-counted: ctx=%+v entry=%q", ctx2, entry2)
	}

	// Simulate full compaction dropping old UUIDs: summary assistant + new user + turn3 assistant.
	compacted := `{"type":"assistant","uuid":"sum","message":{"model":"claude-sonnet-4-5","usage":{"input_tokens":9999,"output_tokens":999},"content":[{"type":"text","text":"old summary"}]}}` + "\n" +
		`{"type":"user","uuid":"u3","message":{"content":"third"}}` + "\n" +
		`{"type":"assistant","uuid":"a3","message":{"model":"claude-sonnet-4-5","usage":{"input_tokens":70,"output_tokens":15},"content":[{"type":"text","text":"turn3"}]}}` + "\n"
	if err := os.WriteFile(path, []byte(compacted), 0600); err != nil {
		t.Fatal(err)
	}
	ctx3, _, entry3, err := ReadTranscriptCursor(path, offset2+500, 0, entry2, root)
	if err != nil {
		t.Fatal(err)
	}
	if ctx3.TokensIn != 70 || ctx3.TokensOut != 15 || strings.Contains(ctx3.Reasoning, "old summary") || entry3 != "uuid:a3" {
		t.Fatalf("compacted transcript replayed summary: ctx=%+v entry=%q", ctx3, entry3)
	}
}

// The transcript shows what a lost hook would have reported.
func TestReadTranscriptRecoversPromptAndCalls(t *testing.T) {
	root := t.TempDir()
	file := func(name string) string { return strings.ReplaceAll(filepath.Join(root, name), `\\`, `\\\\`) }
	records := []string{
		`{"type":"user","isMeta":true,"timestamp":"2026-01-02T03:04:00.000Z","message":{"content":"added by Claude Code"}}`,
		`{"type":"user","timestamp":"2026-01-02T03:04:01.000Z","message":{"content":"fix the retry"}}`,
		`{"type":"assistant","timestamp":"2026-01-02T03:04:02.000Z","message":{"content":[{"type":"tool_use","id":"e1","name":"Edit","input":{"file_path":"` + file("a.go") + `"}}]}}`,
		`{"type":"user","timestamp":"2026-01-02T03:04:03.500Z","message":{"content":[{"type":"tool_result","tool_use_id":"e1"}]}}`,
		`{"type":"assistant","timestamp":"2026-01-02T03:04:04.000Z","message":{"content":[{"type":"tool_use","id":"e2","name":"Edit","input":{"file_path":"` + file("b.go") + `"}}]}}`,
		`{"type":"user","timestamp":"2026-01-02T03:04:05.000Z","message":{"content":[{"type":"tool_result","tool_use_id":"e2","is_error":true}]}}`,
		`{"type":"assistant","timestamp":"not a time","message":{"content":[{"type":"tool_use","id":"e3","name":"Edit","input":{"file_path":"` + file("c.go") + `"}}]}}`,
		`{"type":"assistant","timestamp":"2026-01-02T03:04:06.000Z","message":{"content":[{"type":"tool_use","id":"c1","name":"Bash","input":{"command":"make"}}]}}`,
		`{"type":"user","timestamp":"2026-01-02T03:04:07.000Z","message":{"content":[{"type":"text","text":"[Request interrupted by user for tool use]"}]}}`,
		`{"type":"user","timestamp":"2026-01-02T03:04:08.000Z","message":{"content":"a later request"}}`,
	}
	path := filepath.Join(t.TempDir(), "session.jsonl")
	if err := os.WriteFile(path, []byte(strings.Join(records, "\n")+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	got, _, err := ReadTranscript(path, 0, root)
	if err != nil {
		t.Fatal(err)
	}
	start := time.Date(2026, 1, 2, 3, 4, 0, 0, time.UTC).UnixMilli()
	want := []Call{{Path: "a.go", From: start + 2000, To: start + 3500}, {From: start + 6000, To: math.MaxInt64}}
	if got.Prompt != "fix the retry" || got.PromptAt != start+1000 || !slices.Equal(got.Calls, want) {
		t.Fatalf("prompt %q at %d, calls %+v, want %+v", got.Prompt, got.PromptAt, got.Calls, want)
	}
}

// Claude Code writes each part of a reply as a record of its own, with the
// tokens of the whole reply in every one of them.
func TestReadTranscriptCountsAReplyOnce(t *testing.T) {
	root := t.TempDir()
	claude := &agenttest.Claude{T: t, Path: filepath.Join(root, "s.jsonl"), CWD: root, ID: "s", Now: time.Now}
	claude.User("first")
	claude.Uses(100, 10)
	claude.Call("t1", "Bash", map[string]any{"command": "make"})(false)
	claude.Uses(200, 20)
	claude.Say("Done.")
	all, err := os.ReadFile(claude.Path)
	if err != nil {
		t.Fatal(err)
	}
	// The first turn ends before the last record is written.
	cut := bytes.LastIndexByte(bytes.TrimSuffix(all, []byte("\n")), '\n') + 1
	if err := os.WriteFile(claude.Path, all[:cut], 0600); err != nil {
		t.Fatal(err)
	}
	got, next, state, err := ReadTranscriptCursor(claude.Path, 0, 0, "", root)
	if err != nil || got.TokensIn != 300 || got.TokensOut != 30 || next != int64(cut) {
		t.Fatalf("first turn: %d in, %d out, read to %d of %d, %v", got.TokensIn, got.TokensOut, next, cut, err)
	}
	if err := os.WriteFile(claude.Path, all, 0600); err != nil {
		t.Fatal(err)
	}
	claude.User("second")
	claude.Uses(400, 40)
	claude.Say("Done again.")
	got, _, _, err = ReadTranscriptCursor(claude.Path, next, 0, state, root)
	if err != nil || got.TokensIn != 400 || got.TokensOut != 40 || got.Prompt != "second" {
		t.Fatalf("second turn: %q, %d in, %d out, %v", got.Prompt, got.TokensIn, got.TokensOut, err)
	}
}

// Trace can hear of the end of a turn late or never. The transcript shows
// where the next one begins, and how this one ended.
func TestReadTranscriptOneTurn(t *testing.T) {
	root := t.TempDir()
	for _, tc := range []struct {
		name  string
		until int64 // seconds, 0 for unknown
		write func(c *agenttest.Claude, at func(int64))
		want  TranscriptContext // LastAt in seconds
		calls []Call
	}{
		{"a turn that finished", 0, func(c *agenttest.Claude, at func(int64)) {
			c.Call("1", "Bash", nil)(false)
			at(5)
			c.Say("Done.")
			at(50)
			c.User("next")
			c.Say("Another turn.")
		}, TranscriptContext{Finished: true, LastAt: 5}, []Call{{From: 1, To: 1}}},
		{"a cancelled turn", 0, func(c *agenttest.Claude, at func(int64)) {
			c.Call("1", "Bash", nil)
			at(5)
			c.User("[Request interrupted by user]")
			at(50)
			c.User("next")
			c.Say("Another turn.")
		}, TranscriptContext{LastAt: 5}, []Call{{From: 1, To: math.MaxInt64}}},
		{"a killed agent that was called again", 40, func(c *agenttest.Claude, at func(int64)) {
			c.Call("1", "Bash", nil)
			at(50)
			c.User("next")
			c.Say("Another turn.")
		}, TranscriptContext{Running: true, LastAt: 1}, []Call{{From: 1, To: math.MaxInt64}}},
		{"a message while the agent works", 40, func(c *agenttest.Claude, at func(int64)) {
			c.Call("1", "Bash", nil)(false)
			at(5)
			c.User("also this")
			at(9)
			c.Call("2", "Bash", nil)(false)
		}, TranscriptContext{Prompt: "also this", LastAt: 9}, []Call{{From: 1, To: 1}, {From: 9, To: 9}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var now int64
			at := func(seconds int64) { now = seconds }
			claude := &agenttest.Claude{T: t, Path: filepath.Join(t.TempDir(), "s.jsonl"), CWD: root, ID: "s", Now: func() time.Time { return time.Unix(now, 0) }}
			at(1)
			tc.write(claude, at)
			got, next, _, err := ReadTranscriptCursor(claude.Path, 0, tc.until*1000, "", root)
			if err != nil {
				t.Fatal(err)
			}
			if got.Finished != tc.want.Finished || got.Running != tc.want.Running || got.LastAt != tc.want.LastAt*1000 || got.Prompt != tc.want.Prompt {
				t.Errorf("finished %t, running %t, last at %d, prompt %q", got.Finished, got.Running, got.LastAt, got.Prompt)
			}
			for i := range got.Calls {
				got.Calls[i].From /= 1000
				if got.Calls[i].To != math.MaxInt64 {
					got.Calls[i].To /= 1000
				}
			}
			if !slices.Equal(got.Calls, tc.calls) {
				t.Errorf("calls %v, want %v", got.Calls, tc.calls)
			}
			if strings.Contains(got.Reasoning, "Another turn.") {
				t.Error("read into the next turn")
			}
			if next, _, _, err := ReadTranscriptCursor(claude.Path, next, 0, "", root); err != nil || tc.want.Prompt == "" && next.Prompt != "next" {
				t.Errorf("the next turn: %q, %v", next.Prompt, err)
			}
		})
	}
}
