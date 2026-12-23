package engine

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/UseTrace-SI/trace-cli/internal/attribution"
	"github.com/UseTrace-SI/trace-cli/internal/event"
)

// step is something that happens at a time, in milliseconds after the start.
type step struct {
	at      int64
	agent   string // of the event
	ev      event.Event
	changed map[string]string // files written then and noticed by the watcher
}

func (r *revertRepo) play(steps ...step) {
	r.t.Helper()
	for _, s := range steps {
		at := r.at + s.at
		if s.changed != nil {
			seen := map[string]time.Time{}
			for name := range s.changed {
				seen[name] = time.UnixMilli(at)
			}
			r.write(s.changed)
			if err := r.e.RecordChangesAt(seen); err != nil {
				r.t.Fatal(err)
			}
		}
		if s.ev.Kind == "" {
			continue
		}
		ev := s.ev
		ev.Agent, ev.At = s.agent, at
		if ev.AgentSessionID == "" {
			ev.AgentSessionID = s.agent
		}
		for i, p := range ev.Paths {
			ev.Paths[i] = filepath.Join(r.root, p)
		}
		if err := r.e.Process(ev); err != nil {
			r.t.Fatal(err)
		}
	}
}

func prompt(at int64, agent, text string) step {
	return step{at: at, agent: agent, ev: event.Event{Kind: event.TurnStart, Prompt: text}}
}
func edit(at int64, agent string, paths ...string) step {
	return step{at: at, agent: agent, ev: event.Event{Kind: event.ToolEdit, ToolName: "Edit", Paths: paths}}
}
func command(at, took int64, agent string) step {
	return step{at: at, agent: agent, ev: event.Event{Kind: event.ToolEdit, ToolName: "Bash", DurationMS: took}}
}
func saved(at int64, name, text string) step {
	return step{at: at, changed: map[string]string{name: text}}
}
func done(at int64, agent string) step {
	return step{at: at, agent: agent, ev: event.Event{Kind: event.TurnEnd}}
}

// doneWithAll ends a turn whose agent reported each tool call and its time.
func doneWithAll(at int64, agent string) step {
	s := done(at, agent)
	s.ev.AllCalls = true
	return s
}

// origin describes who wrote the last line of a file: the agent, how sure that
// is, the evidence, and the prompts of the turns that could have done it.
func (r *revertRepo) origin(name string) string {
	r.t.Helper()
	text := r.read(name)
	line := strings.Count(text, "\n")
	origins, err := attribution.ExplainLines(r.e.DB, r.e.Blobs, r.root, name, text, []int{line}, false)
	if err != nil {
		r.t.Fatal(err)
	}
	o := origins[0][0]
	out := fmt.Sprintf("%s %s %s", o.Agent, o.Confidence, o.Evidence)
	for _, c := range o.Candidates {
		var prompt string
		if err := r.e.DB.QueryRow("SELECT prompt FROM turns WHERE id=?", c.TurnID).Scan(&prompt); err != nil {
			r.t.Fatal(err)
		}
		out += " ?" + prompt
	}
	return out
}

func TestWhoMadeAChange(t *testing.T) {
	for _, tc := range []struct {
		name  string
		steps []step
		want  map[string]string
	}{
		{"an edit the agent reported",
			[]step{prompt(0, "claude-code", "p"), saved(1000, "a", "1\n"), edit(1050, "claude-code", "a"), done(9000, "claude-code")},
			map[string]string{"a": "claude-code exact tool"}},
		{"a file written at once, dated and seen before the prompt",
			[]step{saved(997, "a", "1\n"), prompt(1000, "claude-code", "p"), edit(1060, "claude-code", "a"), done(9000, "claude-code")},
			map[string]string{"a": "claude-code exact tool"}},
		{"files somebody saved before the prompt",
			[]step{saved(900, "a", "1\n"), saved(997, "b", "1\n"), prompt(1000, "claude-code", "p"), edit(1060, "claude-code", "a"), done(9000, "claude-code")},
			map[string]string{"a": "human exact outside", "b": "human exact outside"}},
		{"a file somebody saved during the turn",
			[]step{prompt(0, "claude-code", "p"), saved(1000, "a", "1\n"), edit(1050, "claude-code", "a"), saved(5000, "b", "2\n"), done(9000, "claude-code")},
			map[string]string{"a": "claude-code exact tool", "b": "unknown uncertain unreported ?p"}},
		{"the agent's own file, saved again by somebody else",
			[]step{prompt(0, "claude-code", "p"), saved(1000, "a", "1\n"), edit(1050, "claude-code", "a"), saved(15000, "a", "1\n2\n"), done(20000, "claude-code")},
			map[string]string{"a": "unknown uncertain unreported ?p"}},
		{"a file a command wrote",
			[]step{prompt(0, "claude-code", "p"), saved(4000, "a", "1\n"), command(5000, 3000, "claude-code"), done(9000, "claude-code")},
			map[string]string{"a": "claude-code inferred command"}},
		{"a change long before a command",
			[]step{prompt(0, "claude-code", "p"), saved(1000, "a", "1\n"), command(30000, 3000, "claude-code"), done(40000, "claude-code")},
			map[string]string{"a": "unknown uncertain unreported ?p"}},
		{"a command that does not say how long it ran",
			[]step{prompt(0, "claude-code", "p"), edit(1000, "claude-code", "x"), saved(9000, "a", "1\n"), command(30000, 0, "claude-code"), done(40000, "claude-code")},
			map[string]string{"a": "claude-code inferred command"}},
		{"a formatter that runs after the edit",
			[]step{prompt(0, "claude-code", "p"), saved(1000, "a", "1 \n"), edit(1050, "claude-code", "a"), saved(1500, "a", "1 \n2\n"), done(9000, "claude-code")},
			map[string]string{"a": "claude-code inferred command"}},
		{"a hook that starts late",
			[]step{prompt(0, "claude-code", "p"), saved(1000, "a", "1\n"), edit(7000, "claude-code", "a"), done(9000, "claude-code")},
			map[string]string{"a": "claude-code exact tool"}},
		{"an agent that does not report every change",
			[]step{prompt(0, "codex", "p"), saved(1000, "a", "1\n"), edit(1050, "codex", "a"), saved(5000, "b", "2\n"), done(9000, "codex")},
			map[string]string{"a": "codex exact tool", "b": "codex inferred turn"}},
		{"a turn that is still running",
			[]step{prompt(0, "claude-code", "p"), saved(1000, "a", "1\n"), edit(1050, "claude-code", "a")},
			map[string]string{"a": "claude-code inferred turn"}},
		{"a change outside every turn",
			[]step{prompt(0, "claude-code", "p"), done(1000, "claude-code"), saved(5000, "a", "1\n")},
			map[string]string{"a": "human exact outside"}},
		{"two agents at work, the first one finishes first",
			[]step{prompt(0, "claude-code", "one"), prompt(100, "codex", "two"),
				saved(1000, "a", "1\n"), edit(1050, "claude-code", "a"), saved(5000, "b", "2\n"), edit(5050, "codex", "b"),
				done(9000, "claude-code"), done(9500, "codex")},
			map[string]string{"a": "claude-code exact tool", "b": "codex exact tool"}},
		{"two agents at work, the second one finishes first",
			[]step{prompt(0, "claude-code", "one"), prompt(100, "codex", "two"),
				saved(1000, "a", "1\n"), edit(1050, "claude-code", "a"), saved(5000, "b", "2\n"), edit(5050, "codex", "b"),
				done(9000, "codex"), done(9500, "claude-code")},
			map[string]string{"a": "claude-code exact tool", "b": "codex exact tool"}},
		{"two agents at work, whose hooks are faster than the watcher",
			[]step{prompt(0, "claude-code", "one"), prompt(100, "codex", "two"),
				edit(1000, "claude-code", "a"), saved(1150, "a", "1\n"), edit(5000, "codex", "b"), saved(5150, "b", "2\n"),
				done(9000, "claude-code"), done(9500, "codex")},
			map[string]string{"a": "claude-code exact tool", "b": "codex exact tool"}},
		{"two agents that take turns on one file",
			[]step{prompt(0, "claude-code", "one"), prompt(100, "codex", "two"),
				edit(1000, "claude-code", "a"), saved(1150, "a", "1\n"), edit(2500, "codex", "a"), saved(2650, "a", "1\n2\n"),
				done(9000, "claude-code"), done(9500, "codex")},
			map[string]string{"a": "codex exact tool"}},
		{"two agents that edit one file at once",
			[]step{prompt(0, "claude-code", "one"), prompt(100, "codex", "two"),
				saved(1000, "a", "1\n"), edit(1050, "claude-code", "a"), edit(1100, "codex", "a"),
				done(9000, "claude-code"), done(9500, "codex")},
			map[string]string{"a": "unknown uncertain contested ?one ?two"}},
		{"a turn cancelled in the middle of a tool call",
			[]step{prompt(0, "claude-code", "p"), saved(1000, "a", "1\n"), edit(1050, "claude-code", "a"), saved(9000, "b", "2\n"),
				{at: 9500, agent: "claude-code", ev: event.Event{Kind: event.TurnEnd, Interrupted: true}}},
			map[string]string{"a": "claude-code exact tool", "b": "claude-code inferred turn"}},
		{"an agent that reports every change this time",
			[]step{prompt(0, "codex", "p"), saved(1000, "a", "1\n"), edit(1050, "codex", "a"), saved(5000, "b", "2\n"), doneWithAll(9000, "codex")},
			map[string]string{"a": "codex exact tool", "b": "unknown uncertain unreported ?p"}},
		{"a command reported twice, once with the time it took",
			[]step{prompt(0, "codex", "p"), saved(9000, "a", "1\n"), command(29900, 500, "codex"), command(30000, 0, "codex"), doneWithAll(40000, "codex")},
			map[string]string{"a": "unknown uncertain unreported ?p"}},
		{"long after the last sign of an agent",
			[]step{prompt(0, "codex", "p"), saved(1000, "a", "1\n"), edit(1050, "codex", "a"), saved(800_000, "b", "2\n"), saved(950_000, "c", "3\n")},
			map[string]string{"a": "codex inferred turn", "b": "codex inferred turn", "c": "unknown uncertain unreported ?p"}},
		{"a very long command",
			[]step{prompt(0, "codex", "p"), edit(1050, "codex", "x"), saved(950_000, "a", "1\n"), command(951_000, 949_000, "codex"), done(960_000, "codex")},
			map[string]string{"a": "codex inferred command"}},
		{"a turn that ends after a long silence",
			[]step{prompt(0, "codex", "p"), edit(1050, "codex", "x"), saved(950_000, "a", "1\n"), done(960_000, "codex")},
			map[string]string{"a": "unknown uncertain unreported ?p"}},
		{"an end that is reported late",
			[]step{prompt(0, "codex", "p"), saved(1000, "a", "1\n"), edit(1050, "codex", "a"), saved(20_000, "b", "2\n"), saved(950_000, "c", "3\n"), done(9000, "codex")},
			map[string]string{"a": "codex exact tool", "b": "human exact outside", "c": "human exact outside"}},
		{"an end that is reported late, while another agent works",
			[]step{prompt(0, "claude-code", "one"), edit(100, "claude-code", "x"), prompt(500, "codex", "two"), edit(1050, "codex", "x"), saved(20_000, "b", "2\n"), done(9000, "codex")},
			map[string]string{"b": "unknown uncertain unreported ?one"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRevertRepo(t, map[string]string{"base": "base\n"})
			r.play(tc.steps...)
			for name, want := range tc.want {
				if got := r.origin(name); got != want {
					t.Errorf("%s: %s, want %s", name, got, want)
				}
			}
		})
	}
}

// The start of a turn can be lost. Its tool calls must not become somebody
// else's edits, and the next prompt must not be merged into it.
func TestTurnWithoutAStart(t *testing.T) {
	r := newRevertRepo(t, map[string]string{"base": "base\n"})
	r.play(saved(1000, "a", "1\n"), edit(1050, "claude-code", "a"), done(9000, "claude-code"),
		done(9500, "claude-code"),
		edit(10000, "claude-code", "a"), // a late report of the turn that just ended
		prompt(20000, "claude-code", "next"), saved(21000, "b", "2\n"), edit(21050, "claude-code", "b"),
		done(30000, "claude-code"),
		edit(60000, "claude-code", "c"), prompt(61000, "claude-code", "third"), done(70000, "claude-code"))
	want := []turnRow{{"", TagTurn, "a"}, {"next", TagTurn, "b"}, {"", TagInterrupted, ""}, {"third", TagTurn, ""}}
	if got := r.turns(); !slices.Equal(got, want) {
		t.Fatalf("turns = %+v, want %+v", got, want)
	}
	if got := r.origin("a"); got != "claude-code exact tool" {
		t.Errorf("a: %s", got)
	}
}

// A prompt that a second hook reports for a turn that started without one.
func TestPromptReportedAfterTheStart(t *testing.T) {
	r := newRevertRepo(t, map[string]string{"base": "base\n"})
	r.play(prompt(0, "codex", ""), prompt(500, "codex", "do it"), done(9000, "codex"))
	if got := r.turns(); !slices.Equal(got, []turnRow{{"do it", TagTurn, ""}}) {
		t.Fatalf("turns = %+v", got)
	}
	var messages int
	if err := r.e.DB.QueryRow("SELECT COUNT(*) FROM messages WHERE role='user' AND content='do it'").Scan(&messages); err != nil || messages != 1 {
		t.Fatalf("%d user messages, %v", messages, err)
	}
}

// Claude Code runs subagents in the background by default. Their work belongs
// to the turn that started them, also when they outlive it.
func TestSubagents(t *testing.T) {
	r := newRevertRepo(t, map[string]string{"base": "base\n"})
	child := func(at int64, kind event.Kind) step {
		return step{at: at, agent: "claude-code", ev: event.Event{Kind: kind, AgentSessionID: "claude-code:sub", ParentSessionID: "claude-code", SubagentID: "sub"}}
	}
	report := func(at int64, path string) step {
		s := edit(at, "claude-code", path)
		s.ev.SubagentID = "sub"
		return s
	}
	r.play(prompt(0, "claude-code", "split the work"), child(500, event.SessionStart),
		saved(1000, "during", "1\n"), report(1050, "during"), done(5000, "claude-code"),
		saved(8000, "after", "2\n"), report(8050, "after"),
		saved(15000, "person", "3\n"),
		child(20000, event.TurnEnd), child(20000, event.SessionEnd),
		saved(30000, "later", "4\n"))
	want := []turnRow{{"split the work", TagTurn, "during"}, {"[background subagent] split the work", TagTurn, "after"}}
	if got := r.turns(); !slices.Equal(got, want) {
		t.Fatalf("turns = %+v, want %+v", got, want)
	}
	for name, want := range map[string]string{
		"during": "claude-code exact tool", "after": "claude-code exact tool",
		"person": "unknown uncertain unreported ?[background subagent] split the work", "later": "human exact outside"} {
		if got := r.origin(name); got != want {
			t.Errorf("%s: %s, want %s", name, got, want)
		}
	}
	// It never gets more than one unfinished turn, and it stops with its session.
	r.play(prompt(100_000, "claude-code", "again"), child(100_500, event.SessionStart), done(101_000, "claude-code"),
		report(110_000, "during"), step{at: 120_000, agent: "claude-code", ev: event.Event{Kind: event.SessionEnd}})
	var open int
	if err := r.e.DB.QueryRow("SELECT (SELECT COUNT(*) FROM turns WHERE ended_at IS NULL)+(SELECT COUNT(*) FROM sessions WHERE ended_at IS NULL)").Scan(&open); err != nil || open != 0 {
		t.Fatalf("%d turns and sessions still open, %v", open, err)
	}
}

// The recorder can stop and start again in the middle of a turn. What it
// already recorded must not be recorded twice, and what changed meanwhile must
// not be credited to anyone without a report.
func TestCatchUpAfterARestart(t *testing.T) {
	r := newRevertRepo(t, map[string]string{"base": "base\n", "gone": "gone\n", "tool.sh": "#!/bin/sh\n"})
	now := func() int64 { return time.Now().UnixMilli() }
	send := func(ev event.Event) {
		t.Helper()
		ev.Agent, ev.AgentSessionID = "claude-code", "s"
		if err := r.e.Process(ev); err != nil {
			t.Fatal(err)
		}
	}
	restart := func() {
		t.Helper()
		r.reopen()
		for range 2 { // nothing is left to record the second time
			if err := r.e.CatchUp(); err != nil {
				t.Fatal(err)
			}
		}
	}
	changes := func(path string) (n int) {
		t.Helper()
		if err := r.e.DB.QueryRow("SELECT COUNT(DISTINCT COALESCE(before_hash,'')||':'||COALESCE(after_hash,'')) FROM ops WHERE path=? AND (before_hash IS NOT NULL OR after_hash IS NOT NULL)", path).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	r.write(map[string]string{"before": "1\n"}) // nothing was running
	restart()
	send(event.Event{Kind: event.TurnStart, Prompt: "p", At: now()})
	r.write(map[string]string{"seen": "1\n"})
	if err := r.e.RecordChanges([]string{"seen"}); err != nil {
		t.Fatal(err)
	}
	send(event.Event{Kind: event.ToolEdit, ToolName: "Write", Paths: []string{filepath.Join(r.root, "seen")}, At: now()})
	if err := r.e.Close(); err != nil { // stopped in the middle of the turn
		t.Fatal(err)
	}
	r.write(map[string]string{"missed": "1\n", "person": "1\n", "gone": ""})
	reported := now()
	restart()
	if err := os.WriteFile(filepath.Join(r.root, "after"), []byte("1\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := r.e.RecordChanges([]string{"after"}); err != nil {
		t.Fatal(err)
	}
	send(event.Event{Kind: event.ToolEdit, ToolName: "Write", Paths: []string{filepath.Join(r.root, "missed")}, At: reported}) // from the queue
	send(event.Event{Kind: event.ToolEdit, ToolName: "Write", Paths: []string{filepath.Join(r.root, "after")}, At: now()})
	send(event.Event{Kind: event.TurnEnd, At: now()})
	for _, name := range []string{"before", "seen", "missed", "person", "gone", "after"} {
		if n := changes(name); n != 1 {
			t.Errorf("%s was recorded as changed %d times, want 1", name, n)
		}
	}
	for name, want := range map[string]string{"before": "unknown uncertain unwatched", "seen": "claude-code exact tool",
		"missed": "claude-code exact tool", "person": "unknown uncertain unwatched ?p", "after": "claude-code exact tool"} {
		if got := r.origin(name); got != want {
			t.Errorf("%s: %s, want %s", name, got, want)
		}
	}
}

// A full scan at the end of a turn also finds changes that were missed before
// the turn began.
func TestChangeMissedBeforeTheTurn(t *testing.T) {
	r := newRevertRepo(t, map[string]string{"base": "base\n"})
	r.write(map[string]string{"early": "1\n"})
	time.Sleep(30 * time.Millisecond)
	send := func(ev event.Event) {
		t.Helper()
		ev.Agent, ev.AgentSessionID, ev.At = "claude-code", "s", time.Now().UnixMilli()
		if err := r.e.Process(ev); err != nil {
			t.Fatal(err)
		}
	}
	send(event.Event{Kind: event.TurnStart, Prompt: "p"})
	time.Sleep(30 * time.Millisecond)
	r.write(map[string]string{"late": "1\n"})
	send(event.Event{Kind: event.ToolEdit, ToolName: "Bash", DurationMS: 25})
	send(event.Event{Kind: event.TurnEnd})
	want := map[string]string{"early": "unknown uncertain unwatched", "late": "claude-code inferred command"}
	if !renameSetsChangeTime {
		want["early"] = "claude-code inferred command" // the file could have been moved there
	}
	for name, want := range want {
		if got := r.origin(name); got != want {
			t.Errorf("%s: %s, want %s", name, got, want)
		}
	}
}

// An agent often commits before it finishes. The commit is described with what
// is known then, and again when the turn ends.
func TestCommitDuringATurn(t *testing.T) {
	r := newRevertRepo(t, map[string]string{"base": "base\n"})
	r.at = time.Now().UnixMilli() // older commits predate the recording
	r.play(prompt(0, "claude-code", "p"), saved(1000, "a", "1\n"), edit(1050, "claude-code", "a"), saved(5000, "b", "2\n"))
	r.git("add", "-A")
	r.git("commit", "-q", "-m", "work")
	sha := strings.TrimSpace(r.git("rev-parse", "HEAD"))
	r.play(step{at: 6000, ev: event.Event{Kind: event.GitCommit, GitSHA: sha, GitAction: "commit"}})
	committed := func() string {
		t.Helper()
		var out []string
		for _, name := range []string{"a", "b"} {
			origins, err := attribution.ExplainCommitLines(r.e.DB, r.e.Blobs, r.root, sha, name, []int{1})
			if err != nil {
				t.Fatal(err)
			}
			out = append(out, fmt.Sprint(origins[0].Agent, " ", origins[0].Confidence, " ", origins[0].Evidence))
		}
		return strings.Join(out, ", ")
	}
	if got := committed(); got != "claude-code exact tool, claude-code inferred turn" {
		t.Errorf("during the turn: %s", got)
	}
	if shas := r.e.RedescribedCommits(); len(shas) != 0 {
		t.Errorf("corrected before the turn ended: %v", shas)
	}
	r.play(done(9000, "claude-code"))
	if got := committed(); got != "claude-code exact tool, unknown uncertain unreported" {
		t.Errorf("after the turn: %s", got)
	}
	if shas := r.e.RedescribedCommits(); !slices.Equal(shas, []string{sha}) {
		t.Errorf("corrected commits %v, want %s", shas, sha)
	}
}

// A commit can follow an edit so quickly that the watcher has not reported it.
func TestCommitRightAfterAnEdit(t *testing.T) {
	r := newRevertRepo(t, map[string]string{"base": "base\n"})
	r.at = time.Now().UnixMilli()
	commit := func(at int64, action string) {
		t.Helper()
		r.git("add", "-A")
		r.git("commit", "-q", "-m", "work")
		r.play(step{at: at, ev: event.Event{Kind: event.GitCommit, GitSHA: strings.TrimSpace(r.git("rev-parse", "HEAD")), GitAction: action}})
	}
	r.play(prompt(0, "claude-code", "p"))
	r.write(map[string]string{"agent": "1\n"})
	r.play(edit(1000, "claude-code", "agent"))
	commit(1100, "commit")
	r.play(done(2000, "claude-code"))

	// Outside a turn it is a person's edit only if somebody would have seen
	// an agent make it, and never when Git copied the commit from elsewhere.
	r.write(map[string]string{"stopped": "1\n"})
	commit(10_000, "commit")
	if err := r.e.CatchUp(); err != nil {
		t.Fatal(err)
	}
	r.write(map[string]string{"person": "1\n"})
	commit(20_000, "commit")
	r.write(map[string]string{"picked": "1\n"})
	commit(30_000, "cherry-pick")
	for name, want := range map[string]string{"agent": "claude-code exact tool", "stopped": "unknown uncertain unwatched",
		"person": "human exact outside", "picked": "unknown uncertain "} {
		if got := r.origin(name); !strings.HasPrefix(got, want) {
			t.Errorf("%s: %s, want %s", name, got, want)
		}
	}
}
