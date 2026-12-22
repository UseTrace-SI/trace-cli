package engine

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"github.com/UseTrace-SI/trace-cli/internal/event"
)

type turnRow struct {
	Prompt, Tag string
	Files       string
}

func (r *revertRepo) turns() []turnRow {
	r.t.Helper()
	rows, err := r.e.DB.Query(`SELECT COALESCE(t.prompt,''),COALESCE(k.tag,'open'),
		COALESCE((SELECT GROUP_CONCAT(path) FROM (SELECT DISTINCT path FROM ops WHERE turn_id=t.id AND (before_hash IS NOT NULL OR after_hash IS NOT NULL) ORDER BY path)),'')
		FROM turns t LEFT JOIN keyframes k ON k.turn_id=t.id ORDER BY t.seq`)
	if err != nil {
		r.t.Fatal(err)
	}
	defer rows.Close()
	var out []turnRow
	for rows.Next() {
		var row turnRow
		if err := rows.Scan(&row.Prompt, &row.Tag, &row.Files); err != nil {
			r.t.Fatal(err)
		}
		out = append(out, row)
	}
	return out
}

func (r *revertRepo) send(session string, ev event.Event) {
	r.t.Helper()
	r.at += 15_000
	ev.Agent, ev.AgentSessionID, ev.At = "claude-code", session, r.at
	if err := r.e.Process(ev); err != nil {
		r.t.Fatal(err)
	}
}

// Claude Code sends no Stop hook when the user interrupts it. The next prompt
// must still be recorded, with its own edits.
func TestInterruptedTurns(t *testing.T) {
	r := newRevertRepo(t, map[string]string{"a.txt": "a\n", "b.txt": "b\n", "c.txt": "c\n", "d.txt": "d\n"})
	r.send("s", event.Event{Kind: event.TurnStart, Prompt: "first"})
	r.send("s", event.Event{Kind: event.TurnStart, Prompt: "  first "}) // the same prompt from a second source
	r.write(map[string]string{"a.txt": "agent\n"})
	r.send("s", event.Event{Kind: event.TurnStart, Prompt: "second"})
	r.write(map[string]string{"b.txt": "agent\n"})
	r.send("s", event.Event{Kind: event.ToolEdit, Paths: []string{r.root + "/b.txt"}})
	r.send("s", event.Event{Kind: event.TurnEnd})
	r.send("s", event.Event{Kind: event.TurnEnd}) // repeated
	r.send("s", event.Event{Kind: event.TurnStart, Prompt: "third"})
	r.write(map[string]string{"c.txt": "agent\n"})
	r.send("s", event.Event{Kind: event.SessionEnd})
	r.person(map[string]string{"d.txt": "person\n"})
	want := []turnRow{
		{"first", TagInterrupted, "a.txt"}, {"second", TagTurn, "b.txt"}, {"third", TagInterrupted, "c.txt"}}
	if got := r.turns(); !reflect.DeepEqual(got, want) {
		t.Fatalf("turns = %+v, want %+v", got, want)
	}
	var actor string
	if err := r.e.DB.QueryRow("SELECT actor FROM ops WHERE path='d.txt'").Scan(&actor); err != nil || actor != "human" {
		t.Fatalf("an edit after the session ended is credited to %q (%v)", actor, err)
	}
	var messages int
	if err := r.e.DB.QueryRow("SELECT COUNT(*) FROM messages WHERE role='user'").Scan(&messages); err != nil || messages != 3 {
		t.Fatalf("%d user messages, want 3 (%v)", messages, err)
	}
	h, err := r.e.Handoff(3, 0)
	if err != nil || !h.Interrupted || !strings.Contains(h.Text, "was interrupted") {
		t.Fatalf("handoff does not say the turn was interrupted: %v\n%s", err, h.Text)
	}
}

func TestStoppingASessionClosesItsTurn(t *testing.T) {
	r := newRevertRepo(t, map[string]string{"a.txt": "a\n"})
	r.send("killed", event.Event{Kind: event.TurnStart, Prompt: "work"})
	r.write(map[string]string{"a.txt": "agent\n"})
	if stopped, err := r.e.EndSessions(context.Background(), "", r.at+1); err != nil || len(stopped) != 1 {
		t.Fatalf("stopped %v %v", stopped, err)
	}
	if got := r.turns(); !reflect.DeepEqual(got, []turnRow{{"work", TagInterrupted, "a.txt"}}) {
		t.Fatalf("turns = %+v", got)
	}
}

func TestIsNextPrompt(t *testing.T) {
	for _, tc := range []struct {
		open, next string
		gap        int64
		want       bool
	}{
		{"fix it", "write tests", 1, true},
		{"fix it", "fix  it\n", 60_000, false},            // the same prompt, reported twice
		{"fix it", "<task>fix it</task>", 500, false},     // wrapped by a second hook
		{"continue", "continue with tests", 60_000, true}, // longer, but much later
		{"fix it", "", 60_000, false},
		{"", "fix it", 60_000, false},
		{"new", "old", -5, false}, // an older event read late
	} {
		if got := isNextPrompt(tc.open, 1_000_000, tc.next, 1_000_000+tc.gap); got != tc.want {
			t.Errorf("isNextPrompt(%q, %q, %d) = %t", tc.open, tc.next, tc.gap, got)
		}
	}
}
