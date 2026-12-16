package hookcmd

import (
	"encoding/json"
	"testing"
)

// A hook command as Trace writes it into an agent's JSON config on Windows:
// Command double-quotes the path, and the JSON encoding doubles its backslashes.
func TestReferencesWindows(t *testing.T) {
	exe := `C:\Users\a b\.local\bin\trace.exe`
	quoted := shellPath(exe)
	wantQuoted := `"` + exe + `"`
	if quoted != wantQuoted {
		t.Fatalf("shellPath(%q) = %q, want %q", exe, quoted, wantQuoted)
	}
	cmd := quoted + " hook claude-code Stop"
	config, err := json.Marshal(map[string]string{"command": cmd})
	if err != nil {
		t.Fatal(err)
	}
	got := References(config)
	if len(got) != 1 || got[0] != exe {
		t.Fatalf("References(%s) = %q, want [%q]", config, got, exe)
	}
	if !IsTraceHook(cmd, "claude-code") {
		t.Fatal("IsTraceHook does not recognize the command Command writes")
	}
}
