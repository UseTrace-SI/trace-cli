package claudecode

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/UseTrace-SI/trace-cli/internal/event"
	"github.com/UseTrace-SI/trace-cli/internal/testpath"
)

func TestParse(t *testing.T) {
	for _, tc := range []struct {
		name, payload string
		want          event.Kind
		paths         int
	}{
		{"SessionStart", `{"session_id":"s","hook_event_name":"SessionStart"}`, event.SessionStart, 0},
		{"UserPromptSubmit", `{"session_id":"s","hook_event_name":"UserPromptSubmit","prompt":"hello"}`, event.TurnStart, 0},
		{"PostToolUse", `{"session_id":"s","hook_event_name":"PostToolUse","tool_name":"Write","tool_input":{"file_path":"/repo/a.go"}}`, event.ToolEdit, 1},
		{"Stop", `{"session_id":"s","hook_event_name":"Stop"}`, event.TurnEnd, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			events, err := Parse(tc.name, []byte(tc.payload), "/repo")
			if err != nil {
				t.Fatal(err)
			}
			if len(events) != 1 || events[0].Kind != tc.want || len(events[0].Paths) != tc.paths {
				t.Fatalf("events: %+v", events)
			}
		})
	}
}

func TestStopKeepsFinalAssistantMessage(t *testing.T) {
	events, err := Parse("Stop", []byte(`{"session_id":"s","hook_event_name":"Stop","last_assistant_message":"Finished the edit."}`), "/repo")
	if err != nil || len(events) != 1 || events[0].Kind != event.TurnEnd || events[0].Text != "Finished the edit." {
		t.Fatalf("events=%+v err=%v", events, err)
	}
}

func TestInstallUninstall(t *testing.T) {
	for _, original := range []string{"", "{\n  \"other\": true\n}\n", "{\"hooks\":{\"Stop\":[{\"hooks\":[{\"type\":\"command\",\"command\":\"echo keep\"}]}]}}\n"} {
		root := t.TempDir()
		if err := os.MkdirAll(filepath.Join(root, ".trace"), 0700); err != nil {
			t.Fatal(err)
		}
		p := settingsPath(root)
		if original != "" {
			if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, []byte(original), 0600); err != nil {
				t.Fatal(err)
			}
		}
		if err := Install(root); err != nil {
			t.Fatal(err)
		}
		first, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		if err := Install(root); err != nil {
			t.Fatal(err)
		}
		second, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		if string(first) != string(second) || strings.Count(string(first), " hook claude-code Stop\"") != 1 || !strings.Contains(string(first), " hook claude-code StopFailure") {
			t.Fatal("install not idempotent")
		}
		if err := Uninstall(root); err != nil {
			t.Fatal(err)
		}
		restored, err := os.ReadFile(p)
		if original == "" {
			if !os.IsNotExist(err) {
				t.Fatalf("expected settings removal, got %v", err)
			}
		} else if err != nil || !sameJSON(restored, []byte(original)) {
			t.Fatalf("settings changed: %q, %v", restored, err)
		}
	}
}

func TestLifecycleBoundaries(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		want       []event.Kind
	}{
		{"StopFailure", `{"session_id":"s","hook_event_name":"StopFailure"}`, []event.Kind{event.ToolEdit, event.TurnEnd}},
		{"Interrupt", `{"session_id":"s","hook_event_name":"Interrupt","source":"user","reason":"stop"}`, []event.Kind{event.ToolEdit, event.TurnEnd}},
		{"SubagentStart", `{"session_id":"s","agent_id":"child","agent_type":"Explore"}`, []event.Kind{event.SessionStart}},
		{"SubagentStop", `{"session_id":"s","agent_id":"child"}`, []event.Kind{event.ToolEdit, event.TurnEnd, event.SessionEnd}},
		{"PostToolUseFailure", `{"session_id":"s","tool_name":"Bash"}`, []event.Kind{event.ToolEdit}},
		{"PostToolUseFailure", `{"session_id":"s","tool_name":"Edit"}`, nil},
		{"PostToolUse", `{"session_id":"s","tool_name":"mcp__files__write"}`, []event.Kind{event.ToolEdit}},
		{"PostToolUse", `{"session_id":"s","tool_name":"Read"}`, nil},
		{"SessionEnd", `{"session_id":"s"}`, []event.Kind{event.ToolEdit, event.TurnEnd, event.SessionEnd}},
		{"StopFailure", `{"session_id":"s","agent_id":"child"}`, nil},
		{"Stop", `{"session_id":"s","agent_id":"child"}`, nil},
		{"PostToolUse", `{"session_id":"s","agent_id":"child","cwd":` + testpath.JSON("/repo/sub") + `,"tool_name":"Write","tool_input":{"file_path":"a.go"}}`, []event.Kind{event.ToolEdit}},
		{"SessionStart", `{}`, nil},
	} {
		t.Run(tc.name+tc.body, func(t *testing.T) {
			got, err := ParseEvents(tc.name, []byte(tc.body), testpath.Abs("/repo"))
			if err != nil || len(got) != len(tc.want) {
				t.Fatalf("events: %+v, %v", got, err)
			}
			for i, kind := range tc.want {
				if got[i].Kind != kind {
					t.Fatalf("events: %+v", got)
				}
			}
			if strings.Contains(tc.body, "a.go") && (len(got[0].Paths) != 1 || got[0].Paths[0] != testpath.Abs("/repo/sub/a.go")) {
				t.Fatalf("relative path: %+v", got)
			}
		})
	}
}

func sameJSON(a, b []byte) bool {
	var x, y any
	return json.Unmarshal(a, &x) == nil && json.Unmarshal(b, &y) == nil && reflect.DeepEqual(x, y)
}

func TestInstallPreservesHookFieldsAndSubsequentEdits(t *testing.T) {
	root := t.TempDir()
	p := settingsPath(root)
	if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
		t.Fatal(err)
	}
	original := []byte(`{"hooks":{"PostToolUse":[{"matcher":"Read","customGroup":{"enabled":true},"hooks":[{"type":"command","command":"echo keep","timeout":12,"async":true},{"type":"http","url":"https://example.invalid/hook","headers":{"X-Custom":"value"}}]}]},"permissions":{"allow":["Read"]}}`)
	if err := os.WriteFile(p, original, 0600); err != nil {
		t.Fatal(err)
	}
	if err := Install(root); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	var cfg map[string]any
	if err := json.Unmarshal(b, &cfg); err != nil {
		t.Fatal(err)
	}
	hooks := cfg["hooks"].(map[string]any)
	group := hooks["PostToolUse"].([]any)[0].(map[string]any)
	entries := group["hooks"].([]any)
	if group["customGroup"].(map[string]any)["enabled"] != true || entries[0].(map[string]any)["timeout"] != float64(12) || entries[0].(map[string]any)["async"] != true || entries[1].(map[string]any)["url"] != "https://example.invalid/hook" {
		t.Fatalf("lost existing fields: %s", b)
	}
	traceGroup := hooks["PostToolUse"].([]any)[1].(map[string]any)
	if traceGroup["matcher"] != matchers["PostToolUse"] {
		t.Fatalf("Trace tool matcher changed: %s", b)
	}
	cfg["later"] = "keep"
	b, err = json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, b, 0600); err != nil {
		t.Fatal(err)
	}
	if err := Uninstall(root); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	var expected map[string]any
	if err := json.Unmarshal(original, &expected); err != nil {
		t.Fatal(err)
	}
	expected["later"] = "keep"
	if err := json.Unmarshal(got, &cfg); err != nil || !reflect.DeepEqual(cfg, expected) {
		t.Fatalf("uninstall changed settings: %s %v", got, err)
	}
}

func TestReinstallDoesNotRestoreStaleSettings(t *testing.T) {
	root := t.TempDir()
	if err := Install(root); err != nil {
		t.Fatal(err)
	}
	if err := Uninstall(root); err != nil {
		t.Fatal(err)
	}
	p := settingsPath(root)
	original := []byte(`{"user_setting":"new value"}`)
	if err := os.WriteFile(p, original, 0600); err != nil {
		t.Fatal(err)
	}
	if err := Install(root); err != nil {
		t.Fatal(err)
	}
	if err := Uninstall(root); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(p)
	if err != nil || !sameJSON(got, original) {
		t.Fatalf("stale restore: %s %v", got, err)
	}
}

func TestInstallRetainsLargeNumbers(t *testing.T) {
	root := t.TempDir()
	p := settingsPath(root)
	if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(`{"large":9007199254740993}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := Install(root); err != nil {
		t.Fatal(err)
	}
	if err := Uninstall(root); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(p)
	if err != nil || !strings.Contains(string(got), "9007199254740993") {
		t.Fatalf("number changed: %s %v", got, err)
	}
}

// The tool call ID lets the daemon drop a call that two hook sources (project
// and user settings) both report.
func TestParseKeepsToolUseIDForDedupe(t *testing.T) {
	events, err := Parse("PostToolUse", []byte(`{"session_id":"s","hook_event_name":"PostToolUse","tool_name":"Edit","tool_use_id":"toolu_01ABC","tool_input":{"file_path":"/repo/a.go"}}`), "/repo")
	if err != nil || len(events) != 1 || events[0].ToolUseID != "toolu_01ABC" {
		t.Fatalf("events=%+v err=%v", events, err)
	}
	events, err = Parse("Stop", []byte(`{"session_id":"s","hook_event_name":"Stop","tool_use_id":"ignored"}`), "/repo")
	if err != nil || len(events) != 1 || events[0].ToolUseID != "" {
		t.Fatalf("Stop carries a tool call ID: %+v %v", events, err)
	}
}

func TestParseTurnEnds(t *testing.T) {
	for _, tc := range []struct {
		name, body  string
		interrupted bool
	}{
		{"Stop", `{"session_id":"s"}`, false},
		{"StopFailure", `{"session_id":"s"}`, true},
		{"Interrupt", `{"session_id":"s"}`, true},
		{"SessionEnd", `{"session_id":"s"}`, true}, // the turn is still open: no Stop came
		{"SubagentStop", `{"session_id":"s","agent_id":"child"}`, false},
	} {
		got, err := ParseEvents(tc.name, []byte(tc.body), testpath.Abs("/repo"))
		if err != nil {
			t.Fatal(err)
		}
		i := slices.IndexFunc(got, func(ev event.Event) bool { return ev.Kind == event.TurnEnd })
		if i < 0 || got[i].Interrupted != tc.interrupted {
			t.Errorf("%s: interrupted turn end = %+v, want %v", tc.name, got, tc.interrupted)
		}
	}
}

func TestParseSubagents(t *testing.T) {
	const body = `{"session_id":"s","agent_id":"child","transcript_path":"main.jsonl","agent_transcript_path":"child.jsonl",
		"last_assistant_message":"done","tool_name":"Bash","tool_use_id":"t1","duration_ms":1500}`
	for name, want := range map[string]event.Event{
		"SubagentStart": {Kind: event.SessionStart, AgentSessionID: "s:child", ParentSessionID: "s", SubagentID: "child", TranscriptPath: "main.jsonl"},
		"SubagentStop":  {Kind: event.SessionEnd, AgentSessionID: "s:child", ParentSessionID: "s", SubagentID: "child", TranscriptPath: "child.jsonl", Text: "done"},
		// Its tool calls name the main session; the engine finds the turn.
		"PostToolUse": {Kind: event.ToolEdit, AgentSessionID: "s", SubagentID: "child", TranscriptPath: "main.jsonl", ToolName: "Bash", ToolUseID: "t1", DurationMS: 1500},
	} {
		got, err := Parse(name, []byte(body), testpath.Abs("/repo"))
		if err != nil || len(got) != 1 {
			t.Fatalf("%s: %+v, %v", name, got, err)
		}
		want.Agent, want.Worktree, want.At, want.Paths = "claude-code", testpath.Abs("/repo"), got[0].At, got[0].Paths
		if len(got[0].Paths) != 0 || !reflect.DeepEqual(got[0], want) {
			t.Errorf("%s:\n got %+v\nwant %+v", name, got[0], want)
		}
	}
}

func TestInterruptHookNeedsANewEnoughVersion(t *testing.T) {
	for version, want := range map[string]bool{
		"2.1.335 (Claude Code)\n": true, "2.1.336": true, "2.2.0": true, "3.0.0-beta.1": true,
		"2.1.334 (Claude Code)\n": false, "2.0.400": false, "1.9.999": false, "": false, "unknown": false, "2.1": false,
	} {
		if got := slices.Contains(hookEvents(version), "Interrupt"); got != want {
			t.Errorf("Interrupt hook for version %q = %v, want %v", version, got, want)
		}
	}
	if slices.Contains(events, "Interrupt") {
		t.Error("the version check changed the common event list")
	}
}

// An older release's hook gets the current matcher; the user's own is kept.
func TestInstallUpdatesSupersededMatchers(t *testing.T) {
	setVersion(t, "2.1.335")
	exe := "/old/trace"
	if runtime.GOOS == "windows" {
		exe = "C:/old/trace.exe"
	}
	for _, tc := range []struct{ installed, want string }{
		{`"matcher":"Edit|Write|MultiEdit|NotebookEdit|Bash",`, matchers["PostToolUse"]},
		{"", matchers["PostToolUse"]},
		{`"matcher":"Edit",`, "Edit"},
	} {
		root := t.TempDir()
		p := settingsPath(root)
		if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
			t.Fatal(err)
		}
		old := `{"hooks":{"PostToolUse":[{` + tc.installed + `"hooks":[{"type":"command","command":"` + exe + ` hook claude-code PostToolUse"}]}]}}`
		if err := os.WriteFile(p, []byte(old), 0600); err != nil {
			t.Fatal(err)
		}
		if err := Install(root); err != nil {
			t.Fatal(err)
		}
		var settings struct {
			Hooks map[string][]struct {
				Matcher string `json:"matcher"`
			} `json:"hooks"`
		}
		b, err := os.ReadFile(p)
		if err != nil || json.Unmarshal(b, &settings) != nil {
			t.Fatalf("reading settings: %v\n%s", err, b)
		}
		if groups := settings.Hooks["PostToolUse"]; len(groups) != 1 || groups[0].Matcher != tc.want {
			t.Errorf("installed over %q: %+v, want matcher %q", tc.installed, groups, tc.want)
		}
		if len(settings.Hooks["Interrupt"]) != 1 || len(settings.Hooks["SubagentStart"]) != 1 {
			t.Errorf("hooks = %+v", settings.Hooks)
		}
	}
}

func setVersion(t *testing.T, version string) {
	t.Helper()
	previous := installedVersion
	installedVersion = func() string { return version }
	t.Cleanup(func() { installedVersion = previous })
}
