package adapters

import (
	"strings"
	"testing"

	"github.com/UseTrace-SI/trace-cli/internal/adapters/copilot"
	"github.com/UseTrace-SI/trace-cli/internal/testpath"
)

// Copilot CLI runs .claude/settings*.json hooks too. Its calls are dropped
// when Trace's own Copilot hook records the same event.
func TestClaudeCodeSkipsCopilotDuplicates(t *testing.T) {
	home, root := t.TempDir(), t.TempDir()
	testpath.SetHome(t, home)
	t.Setenv("COPILOT_HOME", "")
	t.Setenv("TRACE_HOME", t.TempDir())
	call := func(event, body string) *HookCall {
		return NewHookCall("claude-code", "claude-code", event, false, strings.NewReader(body))
	}
	const cp = `{"sessionId":"s","timestamp":1,"cwd":"/r"}`
	const cc = `{"session_id":"s","cwd":"/r","transcript_path":"/t"}`
	a := claudeCode{}
	if a.SkipHook(call("Stop", cp), root) || a.SkipHook(call("Stop", cc), root) {
		t.Fatal("skipped without a Copilot hook")
	}
	if !a.SkipHook(call("StopFailure", cp), root) {
		t.Fatal("kept a Copilot event Trace does not record")
	}
	if err := copilot.Install(root); err != nil {
		t.Fatal(err)
	}
	if !a.SkipHook(call("Stop", cp), root) || a.SkipHook(call("Stop", cc), root) {
		t.Fatal("project Copilot hook dedupe is wrong")
	}
	if err := copilot.Uninstall(root); err != nil {
		t.Fatal(err)
	}
	if err := copilot.InstallGlobal(home); err != nil {
		t.Fatal(err)
	}
	if !a.SkipHook(call("UserPromptSubmit", cp), root) {
		t.Fatal("global Copilot hook dedupe is wrong")
	}
}

func TestClaudeSessionContext(t *testing.T) {
	a, _ := ForHook("claude-code")
	sc, ok := a.(SessionContexter)
	if !ok {
		t.Fatal("Claude Code cannot add session context")
	}
	call := NewHookCall("claude-code", "claude-code", "SessionStart", false, strings.NewReader(`{"session_id":"s","source":"startup"}`))
	out, ok := sc.SessionContext(call, "# brief\n\"quoted\" <b>\n")
	if !ok || out != `{"hookSpecificOutput":{"additionalContext":"# brief\n\"quoted\" \u003cb\u003e\n","hookEventName":"SessionStart"}}` {
		t.Fatalf("SessionContext = %q, %t", out, ok)
	}
	if _, ok := sc.SessionContext(NewHookCall("claude-code", "claude-code", "UserPromptSubmit", false, strings.NewReader(`{}`)), "x"); ok {
		t.Fatal("context on a prompt")
	}
	if _, ok := sc.SessionContext(NewHookCall("claude-code", "claude-code", "SessionStart", false, strings.NewReader(`{"sessionId":"c","timestamp":1}`)), "x"); ok {
		t.Fatal("context for a Copilot payload")
	}
	// Codex reads the same reply as Claude Code; agents without a
	// documented session context get none. Antigravity uses its own
	// injectSteps shape, checked below.
	for name, wants := range map[string]bool{"codex": true, "cursor": false, "kimi": false} {
		a, _ := ForHook(name)
		sc, ok := a.(SessionContexter)
		if ok != wants {
			t.Fatalf("%s session context = %t", name, ok)
		}
		if !ok {
			continue
		}
		got, ok := sc.SessionContext(NewHookCall(name, name, "SessionStart", false, strings.NewReader(`{}`)), "b")
		if !ok || got != `{"hookSpecificOutput":{"additionalContext":"b","hookEventName":"SessionStart"}}` {
			t.Fatalf("%s: %s %t", name, got, ok)
		}
		if _, ok := sc.SessionContext(NewHookCall(name, name, "Stop", false, strings.NewReader(`{}`)), "b"); ok {
			t.Fatalf("%s: context on Stop", name)
		}
	}
	// Antigravity injects the brief as a systemMessage step.
	a, _ = ForHook("agy")
	sc, ok = a.(SessionContexter)
	if !ok {
		t.Fatal("agy is not a SessionContexter")
	}
	got, ok := sc.SessionContext(NewHookCall("agy", "agy", "SessionStart", false, strings.NewReader(`{}`)), "b")
	if !ok || got != `{"injectSteps":[{"systemMessage":{"systemMessage":"b"}}]}` {
		t.Fatalf("agy: %s %t", got, ok)
	}
	if _, ok := sc.SessionContext(NewHookCall("agy", "agy", "Stop", false, strings.NewReader(`{}`)), "b"); ok {
		t.Fatal("agy: context on Stop")
	}
}
