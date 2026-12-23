package codexhook

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/UseTrace-SI/trace-cli/internal/event"
)

func TestParse(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		kind       event.Kind
	}{
		{"SessionStart", `{"session_id":"s"}`, event.SessionStart},
		{"UserPromptSubmit", `{"session_id":"s","prompt":"do it"}`, event.TurnStart},
		{"PostToolUse", `{"session_id":"s","tool_name":"Edit","tool_input":{"file_path":"x.go"}}`, event.ToolEdit},
		{"SessionEnd", `{"session_id":"s"}`, event.SessionEnd},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := Parse(tc.name, []byte(tc.body), "/repo")
			if err != nil || len(got) != 1 || got[0].Kind != tc.kind {
				t.Fatalf("Parse = %+v, %v", got, err)
			}
		})
	}
	got, err := Parse("Stop", []byte(`{"session_id":"s","last_assistant_message":"done"}`), "/repo")
	if err != nil || len(got) != 3 || got[0].Kind != event.ToolEdit || got[1].Text != "done" || got[2].Kind != event.TurnEnd {
		t.Fatalf("Stop = %+v, %v", got, err)
	}
	got, err = Parse("Stop", []byte(`{"session_id":"s"}`), "/repo")
	if err != nil || len(got) != 2 || got[0].Kind != event.ToolEdit || got[1].Kind != event.TurnEnd {
		t.Fatalf("Stop without response = %+v, %v", got, err)
	}
	got, err = Parse("Interrupt", []byte(`{"session_id":"s"}`), "/repo")
	if err != nil || len(got) != 2 || got[0].Kind != event.ToolEdit || got[1].Kind != event.TurnEnd || !got[1].Interrupted {
		t.Fatalf("Interrupt = %+v, %v", got, err)
	}
}

func TestPatchNamesItsFiles(t *testing.T) {
	gone := "/repo/gone.go"
	if runtime.GOOS == "windows" {
		gone = "C:/repo/gone.go" // a path without a drive is not absolute there
	}
	patch := `*** Begin Patch\n*** Add File: new.go\n+package a\n+*** Add File: text.go\n*** Update File: old.go\n*** Move to: sub/moved.go\n@@\n-a\n+b\n*** Delete File: ` + gone + `\n*** End Patch`
	for body, want := range map[string][]string{
		`{"session_id":"s","cwd":"/repo/dir","tool_name":"apply_patch","tool_input":{"command":"` + patch + `"}}`:    {"/repo/dir/new.go", "/repo/dir/old.go", "/repo/dir/sub/moved.go", gone},
		`{"session_id":"s","tool_name":"apply_patch","tool_input":{"command":"*** Update File: a.go\r\n"}}`:          {"/repo/a.go"},
		`{"session_id":"s","cwd":"/repo","tool_name":"Bash","tool_input":{"command":"echo '\n*** Add File: a.go'"}}`: nil,
		`{"session_id":"s","cwd":"/repo","tool_name":"apply_patch","tool_input":{"command":["odd"]}}`:                nil,
	} {
		got, err := Parse("PostToolUse", []byte(body), "/repo")
		if err != nil || len(got) != 1 || got[0].Kind != event.ToolEdit {
			t.Fatalf("%s: %+v, %v", body, got, err)
		}
		for i := range want {
			want[i] = filepath.FromSlash(want[i])
		}
		for i := range got[0].Paths {
			got[0].Paths[i] = filepath.FromSlash(got[0].Paths[i])
		}
		if !slices.Equal(got[0].Paths, want) {
			t.Errorf("paths = %q, want %q", got[0].Paths, want)
		}
	}
}

func TestInstallUninstall(t *testing.T) {
	t.Setenv("CODEX_HOME", "")
	home := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, ".trace"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := Install(home); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(home, configPath)
	b, err := os.ReadFile(path)
	if err != nil || !strings.Contains(string(b), " hook codex Stop") || !strings.Contains(string(b), " hook codex Interrupt") {
		t.Fatalf("hooks = %s, %v", b, err)
	}
	if err := Uninstall(home); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("hooks remain: %v", err)
	}
}

func TestSelectedCodexHome(t *testing.T) {
	home, selected := t.TempDir(), t.TempDir()
	t.Setenv("CODEX_HOME", selected)
	p := filepath.Join(selected, "hooks.json")
	original := []byte(`{"hooks":{"Stop":[{"hooks":[{"type":"command","command":"echo keep"}]}]}}`)
	if err := os.WriteFile(p, original, 0600); err != nil {
		t.Fatal(err)
	}
	if err := Install(home); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(p)
	if err != nil || !strings.Contains(string(b), "echo keep") || !strings.Contains(string(b), " hook codex Stop") {
		t.Fatalf("hooks: %s %v", b, err)
	}
	if _, err := os.Stat(filepath.Join(home, configPath)); !os.IsNotExist(err) {
		t.Fatalf("default profile changed: %v", err)
	}
	if err := Uninstall(home); err != nil {
		t.Fatal(err)
	}
	b, err = os.ReadFile(p)
	if err != nil || !strings.Contains(string(b), "echo keep") || strings.Contains(string(b), " hook codex ") {
		t.Fatalf("uninstall: %s %v", b, err)
	}
	for _, invalid := range []string{filepath.Join(t.TempDir(), "missing")} {
		t.Setenv("CODEX_HOME", invalid)
		if err := Install(home); err == nil {
			t.Fatalf("accepted invalid home %q", invalid)
		}
	}
}

func TestToolCalls(t *testing.T) {
	for tool, want := range map[string]event.Kind{
		"Bash": event.ToolEdit, "write_stdin": event.ToolEdit, "mcp__files__write": event.ToolEdit, "Read": event.FileRead, "update_plan": "",
	} {
		got, err := Parse("PostToolUse", []byte(`{"session_id":"s","turn_id":"t","model":"m","tool_use_id":"c","tool_name":"`+tool+`","tool_input":{"path":"a"}}`), "/repo")
		if err != nil {
			t.Fatal(err)
		}
		if want == "" {
			if len(got) != 0 {
				t.Errorf("%s: %+v, want nothing", tool, got)
			}
			continue
		}
		if len(got) != 1 || got[0].Kind != want || got[0].AgentTurnID != "t" || got[0].Model != "m" || got[0].ToolUseID != "c" {
			t.Errorf("%s: %+v, want %s", tool, got, want)
		}
	}
}
