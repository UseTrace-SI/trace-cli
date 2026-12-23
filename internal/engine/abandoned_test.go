package engine

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/UseTrace-SI/trace-cli/internal/agenttest"
	"github.com/UseTrace-SI/trace-cli/internal/event"
)

// An agent that is closed or killed reports nothing. Its turn must not stay
// open for ever: what people change from then on would never be theirs.
func TestAbandonedTurn(t *testing.T) {
	const hour = 60 * 60_000
	for _, tc := range []struct {
		name string
		// transcript is what the agent's session file says after its edit, if
		// it writes one.
		transcript func(c *agenttest.Claude)
		tag        string
		want       map[string]string
	}{
		{"without a session file", nil, TagInterrupted, map[string]string{
			"agent": "claude-code exact tool", "soon": "unknown uncertain unreported ?p", "later": "unknown uncertain unreported ?p", "after": "human exact outside"}},
		{"that had finished", func(c *agenttest.Claude) { c.Say("Done.") }, TagTurn, map[string]string{
			"agent": "claude-code exact tool", "soon": "human exact outside", "later": "human exact outside", "after": "human exact outside"}},
		{"that was stopped", func(c *agenttest.Claude) { c.User("[Request interrupted by user]") }, TagInterrupted, map[string]string{
			"agent": "claude-code exact tool", "soon": "human exact outside", "later": "human exact outside", "after": "human exact outside"}},
		{"while a command ran", func(c *agenttest.Claude) { c.Call("2", "Bash", map[string]any{"command": "make"}) }, TagInterrupted, map[string]string{
			"agent": "claude-code exact tool", "soon": "unknown uncertain unreported ?p", "later": "unknown uncertain unreported ?p", "after": "human exact outside"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRevertRepo(t, map[string]string{"a.txt": "a\n"})
			var clock int64
			claude := &agenttest.Claude{T: t, CWD: r.root, ID: "killed", Now: func() time.Time { return time.UnixMilli(r.at + clock) }}
			if tc.transcript != nil {
				claude.Path = filepath.Join(t.TempDir(), "killed.jsonl")
			}
			hook := func(at int64, ev event.Event) step {
				ev.AgentSessionID, ev.TranscriptPath = "killed", claude.Path
				return step{at: at, agent: "claude-code", ev: ev}
			}
			claude.User("p")
			r.play(hook(0, event.Event{Kind: event.TurnStart, Prompt: "p"}))
			clock = 1_000
			claude.Call("1", "Edit", map[string]any{"file_path": filepath.Join(r.root, "agent")})(false)
			r.play(saved(1_000, "agent", "x\n"), hook(1_100, event.Event{Kind: event.ToolEdit, ToolName: "Edit", Paths: []string{"agent"}}))
			clock = 60_000
			if tc.transcript != nil {
				tc.transcript(claude)
			}
			r.play(saved(5*60_000, "soon", "x\n"), saved(3*hour, "later", "x\n"))

			r.play(prompt(20*hour, "codex", "other"), done(20*hour+1_000, "codex"))
			if got := r.turns(); got[0].Tag != "open" {
				t.Fatalf("ended after 20 hours: %+v", got)
			}
			r.play(prompt(25*hour, "codex", "another"), done(25*hour+1_000, "codex"), saved(26*hour, "after", "x\n"))
			if got := r.turns(); got[0].Tag != tc.tag {
				t.Errorf("tagged %q, want %q", got[0].Tag, tc.tag)
			}
			for name, want := range tc.want {
				if got := r.origin(name); got != want {
					t.Errorf("%s: %s, want %s", name, got, want)
				}
			}
			if err := r.e.EndUnfinishedTurn(context.Background(), "no such session"); err != nil {
				t.Error(err)
			}
		})
	}
}
