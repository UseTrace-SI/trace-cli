package engine

import (
	"context"
	"reflect"
	"strings"
	"testing"
	"time"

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
	r.send("s", event.Event{Kind: event.ToolEdit, Paths: []string{r.root + "/a.txt"}})
	r.send("s", event.Event{Kind: event.TurnStart, Prompt: "second"})
	r.write(map[string]string{"b.txt": "agent\n"})
	r.send("s", event.Event{Kind: event.ToolEdit, Paths: []string{r.root + "/b.txt"}})
	r.send("s", event.Event{Kind: event.TurnEnd})
	r.send("s", event.Event{Kind: event.TurnEnd}) // repeated
	r.send("s", event.Event{Kind: event.TurnStart, Prompt: "third"})
	r.write(map[string]string{"c.txt": "agent\n"})
	r.send("s", event.Event{Kind: event.ToolEdit, Paths: []string{r.root + "/c.txt"}})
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
	send := func(ev event.Event) {
		t.Helper()
		ev.Agent, ev.AgentSessionID, ev.At = "claude-code", "killed", time.Now().UnixMilli()
		if err := r.e.Process(ev); err != nil {
			t.Fatal(err)
		}
	}
	send(turnStart("work"))
	r.write(map[string]string{"a.txt": "agent\n"})
	send(event.Event{Kind: event.ToolEdit, Paths: []string{r.root + "/a.txt"}})
	if stopped, err := r.e.EndSessions(context.Background(), "", time.Now().UnixMilli()); err != nil || len(stopped) != 1 {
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
		{"", "fix it", 60_000, true}, // the start of the open turn was lost
		{"new", "old", -5, false},    // an older event read late
	} {
		if got := isNextPrompt(tc.open, 1_000_000, tc.next, 1_000_000+tc.gap); got != tc.want {
			t.Errorf("isNextPrompt(%q, %q, %d) = %t", tc.open, tc.next, tc.gap, got)
		}
	}
}

func turnStart(prompt string) event.Event { return event.Event{Kind: event.TurnStart, Prompt: prompt} }
func turnEnd() event.Event                { return event.Event{Kind: event.TurnEnd} }

// An agent that is killed leaves a turn without an end. Its request and what
// it changed must not be missing from a handoff.
func TestHandoffOfAnUnfinishedTurn(t *testing.T) {
	r := newRevertRepo(t, map[string]string{"a.txt": "a\n", "b.txt": "b\n"})
	resume := func() (ResumePoint, Handoff) {
		t.Helper()
		point, err := r.e.ResolveResumeTarget("s", ResumeAuto)
		if err != nil {
			t.Fatal(err)
		}
		tree, err := r.e.WorkingTree()
		if err != nil {
			t.Fatal(err)
		}
		h, err := r.e.HandoffFrom(point, HandoffOptions{Tree: &tree})
		if err != nil {
			t.Fatal(err)
		}
		return point, h
	}
	contains := func(h Handoff, parts ...string) {
		t.Helper()
		for _, part := range parts {
			if !strings.Contains(h.Text, part) {
				t.Errorf("the handoff lacks %q:\n%s", part, h.Text)
			}
		}
	}

	r.send("s", turnStart("first request"))
	r.person(map[string]string{"a.txt": "agent\n"})
	r.send("s", event.Event{Kind: event.ToolEdit, Paths: []string{r.root + "/a.txt"}})
	point, h := resume()
	if point.Step != 0 || h.Turns != 0 || h.Unfinished == nil || h.Unfinished.Prompt != "first request" || h.Agent != "claude-code" {
		t.Fatalf("point %+v, handoff %+v", point, h)
	}
	contains(h, "in a claude-code session", "The last request never finished", "## Original goal\n\nfirst request\n", "- not finished: first request",
		"## Changed after step 0 (1)", "- M a.txt (the unfinished request)")

	r.send("s", turnEnd())
	if _, h := resume(); h.Unfinished != nil || strings.Contains(h.Text, "never finished") || len(h.ChangedSince) != 0 {
		t.Fatalf("a finished turn is called unfinished:\n%s", h.Text)
	}

	r.send("s", turnStart("second request"))
	r.person(map[string]string{"b.txt": "someone\n"}) // no tool call names it
	r.turn("codex", map[string]string{"c.txt": "codex\n"})
	point, h = resume()
	if point.Step != 1 || h.Turns != 1 || h.Unfinished == nil {
		t.Fatalf("point %+v, handoff %+v", point, h)
	}
	contains(h, "- step 1: first request\n- not finished: second request\n", "- M b.txt (changed while the unfinished request was open)", "- A c.txt (codex in step 2)")

	// A step that was asked for by number is not about what came after it.
	if h, err := r.e.Handoff(1, 0); err != nil || h.Unfinished != nil || strings.Contains(h.Text, "second request") {
		t.Fatalf("%v\n%s", err, h.Text)
	}
}
