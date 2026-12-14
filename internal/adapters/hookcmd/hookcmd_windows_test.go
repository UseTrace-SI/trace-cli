package hookcmd

import (
	"encoding/json"
	"testing"
)

// A hook command as Trace writes it into an agent's JSON config on Windows:
// Command quotes the path, and the JSON encoding doubles its backslashes.
func TestReferencesWindows(t *testing.T) {
	exe := `C:\Users\a b\.local\bin\trace.exe`
	config, err := json.Marshal(map[string]string{"command": shellPath(exe) + " hook claude-code Stop"})
	if err != nil {
		t.Fatal(err)
	}
	got := References(config)
	if len(got) != 1 || got[0] != exe {
		t.Fatalf("References(%s) = %q, want [%q]", config, got, exe)
	}
	if !IsTraceHook(shellPath(exe)+" hook claude-code Stop", "claude-code") {
		t.Fatal("IsTraceHook does not recognize the command Command writes")
	}
}
