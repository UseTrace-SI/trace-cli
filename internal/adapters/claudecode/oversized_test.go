package claudecode

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAnOversizedLineCostsOnlyItself(t *testing.T) {
	path := filepath.Join(t.TempDir(), "t.jsonl")
	img := strings.Repeat("A", 5<<20)
	os.WriteFile(path, []byte(fmt.Sprintf(`{"type":"user","uuid":"u1","timestamp":"2026-05-01T12:00:00Z","message":{"content":[{"type":"text","text":"look"},{"type":"image","source":{"type":"base64","data":%q}}]}}
{"type":"assistant","uuid":"a1","timestamp":"2026-05-01T12:00:05Z","message":{"id":"m1","model":"claude-opus-5-5","stop_reason":"end_turn","content":[{"type":"text","text":"the answer"}],"usage":{"input_tokens":1000,"output_tokens":200}}}
`, img)), 0600)
	ctx, next, err := ReadTranscript(path, 0, t.TempDir())
	t.Logf("tokens=%d/%d model=%q reasoning=%q next=%d err=%v", ctx.TokensIn, ctx.TokensOut, ctx.Model, ctx.Reasoning, next, err)
	if ctx.TokensOut != 200 {
		t.Error("the whole turn's usage, model and answer are lost")
	}
}
