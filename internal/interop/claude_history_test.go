package interop

import (
	"strings"
	"testing"

	"github.com/UseTrace-SI/trace-cli/internal/adapters/transcriptio"
)

func TestClaudeConversation(t *testing.T) {
	const sid = "0a1b2c3d-0000-4000-8000-000000000001"
	line := func(s string) string { return strings.ReplaceAll(s, "SID", sid) + "\n" }
	transcript := line(`{"type":"mode","mode":"default","sessionId":"SID"}`) +
		line(`{"type":"user","sessionId":"SID","cwd":"/work/app","timestamp":"2026-01-02T03:04:05.000Z","message":{"content":"add retry"}}`) +
		line(`{"type":"assistant","sessionId":"SID","message":{"content":[{"type":"thinking","thinking":"private"},{"type":"text","text":"Looking."},{"type":"tool_use","name":"Read","input":{"file_path":"/work/app/client.go"}}]}}`) +
		line(`{"type":"user","sessionId":"SID","message":{"content":[{"type":"tool_result","content":"file text"}]}}`) +
		line(`{"type":"assistant","sessionId":"SID","message":{"content":[{"type":"tool_use","name":"Bash","input":{"command":"secret"}},{"type":"text","text":"Done."}]}}`) +
		line(`{"type":"user","sessionId":"SID","isMeta":true,"message":{"content":"meta"}}`) +
		line(`{"type":"user","sessionId":"SID","isCompactSummary":true,"message":{"content":"summary"}}`) +
		line(`{"type":"user","sessionId":"SID","isSidechain":true,"message":{"content":"subagent"}}`) +
		line(`{"type":"user","sessionId":"SID","message":{"content":"<task-notification>done</task-notification>"}}`) +
		"not json\n" + strings.Repeat("x", transcriptio.MaxLineBytes+1) + "\n" +
		strings.TrimSuffix(line(`{"type":"user","sessionId":"SID","timestamp":"2026-01-02T03:05:05.000Z","message":{"content":[{"type":"text","text":"now test it"},{"type":"image"}]}}`), "\n")
	conv, skipped, err := ClaudeConversation(sid, strings.NewReader(transcript))
	if err != nil {
		t.Fatal(err)
	}
	if skipped != 2 || conv.Worktree != "/work/app" || conv.StartedAt != 1767323045000 || len(conv.Turns) != 2 {
		t.Fatalf("skipped=%d conversation=%+v", skipped, conv)
	}
	first := conv.Turns[0]
	if first.Prompt != "add retry" || first.Response != "Looking.\n\nDone." || strings.Join(first.ToolCalls, ",") != "Read,Bash" ||
		strings.Join(first.FilesRead, ",") != "/work/app/client.go" {
		t.Fatalf("first turn = %+v", first)
	}
	if conv.Turns[1].Prompt != "now test it" {
		t.Fatalf("second turn = %+v", conv.Turns[1])
	}
}

func TestClaudeConversationRejects(t *testing.T) {
	for name, transcript := range map[string]string{
		"empty":           "",
		"no conversation": `{"type":"mode","sessionId":"mine"}`,
		"another session": `{"type":"user","sessionId":"other","message":{"content":"hi"}}`,
	} {
		t.Run(name, func(t *testing.T) {
			if _, _, err := ClaudeConversation("mine", strings.NewReader(transcript)); err == nil {
				t.Fatal("accepted")
			}
		})
	}
}
