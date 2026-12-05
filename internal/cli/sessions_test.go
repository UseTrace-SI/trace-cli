package cli

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/spf13/cobra"
)

func TestSessionsAndTurnsExposeRecordedCheckpoints(t *testing.T) {
	r := newRewriteRepo(t, map[string]string{"app.go": baseGo})
	r.agentTurn("Describe the change", map[string]string{"app.go": baseGo + "\nfunc NewSymbol() {}\n"})

	jsonOutput := true
	run := func(cmd *cobra.Command, result any, args ...string) {
		t.Helper()
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetArgs(args)
		if err := cmd.Execute(); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(out.Bytes(), result); err != nil {
			t.Fatal(err)
		}
	}
	var sessions struct{ Sessions []sessionSummary }
	run(sessionsCommand(&r.root, &jsonOutput), &sessions, "--limit", "1")
	if len(sessions.Sessions) != 1 || sessions.Sessions[0].Agent != "codex" {
		t.Fatalf("unexpected sessions: %+v", sessions)
	}
	var turns struct{ Turns []turnSummary }
	run(turnsCommand(&r.root, &jsonOutput), &turns, "--session", sessions.Sessions[0].ID)
	if len(turns.Turns) != 1 || turns.Turns[0].Step < 1 || turns.Turns[0].Prompt != "Describe the change" || turns.Turns[0].ToolCalls != 1 {
		t.Fatalf("unexpected turns: %+v", turns)
	}
	run(turnsCommand(&r.root, &jsonOutput), &turns, "--session", "unknown")
	if len(turns.Turns) != 0 {
		t.Fatalf("another session leaked turns: %+v", turns)
	}
}
