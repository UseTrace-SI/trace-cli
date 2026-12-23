package agy

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The oversized record is in an earlier turn; the later turn is small.
func TestAnOversizedLineCostsOnlyItself(t *testing.T) {
	path := filepath.Join(t.TempDir(), "t.jsonl")
	big := `{"type":"TOOL_OUTPUT","status":"DONE","content":"` + strings.Repeat("A", 5<<20) + `"}` + "\n"
	os.WriteFile(path, []byte(`{"type":"USER_INPUT","status":"DONE","content":"first"}`+"\n"+big+`{"type":"USER_INPUT","status":"DONE","content":"second"}`+"\n"), 0600)
	prompt, offset, err := LatestPrompt(path)
	if prompt != "second" {
		t.Errorf("prompt %q offset %d err %v", prompt, offset, err)
	}
}
