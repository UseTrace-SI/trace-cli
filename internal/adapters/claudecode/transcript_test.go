package claudecode

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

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
	ctx1, offset1, entry1, err := ReadTranscriptCursor(path, 0, "", root)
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
	ctx2, offset2, entry2, err := ReadTranscriptCursor(path, offset1, entry1, root)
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
	ctx3, _, entry3, err := ReadTranscriptCursor(path, offset2+500, entry2, root)
	if err != nil {
		t.Fatal(err)
	}
	if ctx3.TokensIn != 70 || ctx3.TokensOut != 15 || strings.Contains(ctx3.Reasoning, "old summary") || entry3 != "uuid:a3" {
		t.Fatalf("compacted transcript replayed summary: ctx=%+v entry=%q", ctx3, entry3)
	}
}
