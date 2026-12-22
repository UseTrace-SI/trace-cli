package codex

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/UseTrace-SI/trace-cli/internal/agenttest"
	"github.com/UseTrace-SI/trace-cli/internal/event"
)

// clock is the time in a test, in milliseconds after its start.
type clock int64

var testStart = time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)

func (c *clock) now() time.Time           { return testStart.Add(time.Duration(*c) * time.Millisecond) }
func (c *clock) at(ms int64) time.Time    { *c = clock(ms); return c.now() }
func (c *clock) since(at int64) (n int64) { return at - testStart.UnixMilli() }

func newThread(t *testing.T, c *clock, id string) *agenttest.Codex {
	t.Helper()
	dir := t.TempDir()
	return &agenttest.Codex{T: t, Path: filepath.Join(dir, id+".jsonl"), CWD: filepath.Join(dir, "repo"), ID: id, Now: c.now}
}

// describe is an event in short: when, what and, for a tool call, how long.
func describe(c *clock, root string, ev event.Event) string {
	out := fmt.Sprintf("%d %s", c.since(ev.At), ev.Kind)
	if ev.SubagentID != "" {
		out += " by " + ev.SubagentID
	}
	if ev.ToolName != "" {
		out += " " + ev.ToolName
	}
	for _, p := range ev.Paths {
		rel, _ := filepath.Rel(root, p)
		out += " " + rel
	}
	if ev.DurationMS > 0 {
		out += fmt.Sprintf(" took %d", ev.DurationMS)
	}
	if text := ev.Prompt + ev.Text; text != "" {
		out += fmt.Sprintf(" %q", text)
	}
	if ev.Kind == event.TurnEnd {
		out += fmt.Sprintf(" %s in=%d cached=%d out=%d", ev.Model, ev.TokensIn, ev.CacheReadTokens, ev.TokensOut)
	}
	if ev.Interrupted {
		out += " interrupted"
	}
	if ev.AllCalls {
		out += " all calls"
	}
	return out
}

func compare(t *testing.T, got, want []string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Fatalf("events:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// readAll follows the files of the given threads the way the recorder does.
// step writes more to them before each scan and returns false when it is over.
func readAll(t *testing.T, c *clock, root string, threads []*agenttest.Codex, step func(scan int) bool) []string {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(root, ".trace"), 0700); err != nil {
		t.Fatal(err)
	}
	sessions := t.TempDir()
	for _, thread := range threads {
		thread.Path = filepath.Join(sessions, thread.ID+".jsonl")
	}
	if err := os.WriteFile(filepath.Join(root, ".trace", "codex-offsets.json"), []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	var got []string
	for scan := 0; step(scan); scan++ {
		// Every scan starts from the saved state, as after a restart.
		reader, err := NewReader(root, sessions, nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := reader.Scan(context.Background(), func(ev event.Event) error {
			got = append(got, describe(c, root, ev))
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	return got
}

// The lines of one turn are written over minutes and read in many scans.
func TestTurnReadInManyScans(t *testing.T) {
	var c clock
	thread := newThread(t, &c, "main")
	file := func(name string) string { return filepath.Join(thread.CWD, name) }
	var returned func()
	var began time.Time
	steps := []func(){
		func() { thread.Start(); c.at(1000); thread.Begin("do it") },
		func() { c.at(2000); thread.Used(1500, 1000, 100) },
		func() { began = c.at(3000); returned = thread.Open("look around") },
		func() { c.at(3500); thread.Ran(began, "cat a.go", "a.go"); c.at(5000); thread.Ran(began, "make") },
		func() {
			returned()
			c.at(6000)
			thread.Patched(c.now().Add(-40*time.Millisecond), file("a.go"), file("b.go"))
		},
		func() { c.at(7000); thread.User("and the tests") }, // sent while it works
		func() { c.at(8000); thread.Say("Done."); thread.Used(2000, 1800, 50) },
		func() { c.at(9000); thread.End() },
		func() { c.at(9500); thread.Ran(began, "sleep 5") }, // left running by the turn
		func() { c.at(20_000); thread.Begin("next"); c.at(21_000); returned = thread.Open("sleep 60") },
		func() { c.at(25_000); thread.Abort() },
	}
	got := readAll(t, &c, thread.CWD, []*agenttest.Codex{thread}, func(scan int) bool {
		if scan == len(steps) {
			return false
		}
		steps[scan]()
		return true
	})
	compare(t, got, []string{
		`0 session_start`,
		`1000 turn_start "do it"`,
		`3500 file_read exec_command a.go took 500`,
		`5000 tool_edit exec_command took 2000`,
		`6000 tool_edit apply_patch a.go b.go took 40`,
		`7000 turn_start "and the tests"`,
		`8000 turn_context "Done."`,
		`9000 turn_end gpt-5.2-codex in=700 cached=2800 out=150 all calls`,
		`20000 turn_start "next"`,
		`25000 tool_edit exec took 4000`,
		`25000 turn_end gpt-5.2-codex in=0 cached=0 out=0 interrupted all calls`,
	})
}

// A message sent while the agent works belongs to its turn.
func TestMessagesNameTheirTurn(t *testing.T) {
	var c clock
	thread := newThread(t, &c, "main")
	thread.Start()
	thread.Begin("one")
	thread.User("more")
	thread.End()
	thread.Begin("two")
	var turns []string
	p := Parser{Root: thread.CWD}
	for _, line := range lines(t, thread.Path) {
		events, err := p.Feed(line)
		if err != nil {
			t.Fatal(err)
		}
		for _, ev := range events {
			if ev.Kind == event.TurnStart {
				turns = append(turns, ev.Prompt+" "+ev.AgentTurnID)
			}
		}
	}
	compare(t, turns, []string{"one main-turn-1", "more main-turn-1", "two main-turn-2"})
}

func lines(t *testing.T, path string) (out [][]byte) {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for line := range strings.Lines(string(b)) {
		out = append(out, []byte(line))
	}
	return out
}

// Nothing says that Codex was killed until the thread is used again.
func TestTurnOfAKilledCodex(t *testing.T) {
	var c clock
	thread := newThread(t, &c, "main")
	got := readAll(t, &c, thread.CWD, []*agenttest.Codex{thread}, func(scan int) bool {
		switch scan {
		case 0:
			thread.Start()
			c.at(1000)
			thread.Begin("first")
			c.at(2000)
			thread.Used(100, 0, 10)
			thread.Open("sleep 60")
		case 1:
			c.at(3_600_000)
			thread.Resume()
			thread.Begin("second")
		}
		return scan < 2
	})
	compare(t, got, []string{
		`0 session_start`,
		`1000 turn_start "first"`,
		`2000 tool_edit exec took 1`,
		// How long the command went on is not known.
		`3600000 turn_end gpt-5.2-codex in=100 cached=0 out=10 interrupted all calls`,
		`3600000 turn_start "second"`,
	})
}

// A subagent has its own file, which can begin with a copy of its parent's.
func TestSubagentFiles(t *testing.T) {
	for _, copied := range []bool{true, false} {
		t.Run(fmt.Sprintf("copied=%v", copied), func(t *testing.T) {
			var c clock
			main := newThread(t, &c, "main")
			child := &agenttest.Codex{T: t, CWD: main.CWD, ID: "child", Now: c.now, Parent: main, Copy: copied}
			grandchild := &agenttest.Codex{T: t, CWD: main.CWD, ID: "grandchild", Now: c.now, Parent: child, Copy: copied}
			file := func(name string) string { return filepath.Join(main.CWD, name) }
			got := readAll(t, &c, main.CWD, []*agenttest.Codex{main, child, grandchild}, func(scan int) bool {
				if scan > 0 {
					return false
				}
				main.Start()
				c.at(1000)
				main.Begin("split it")
				c.at(2000)
				main.Patched(c.now(), file("before"))
				main.Used(100, 0, 10)
				c.at(3000)
				child.Start()
				c.at(3100)
				child.Begin("your part")
				c.at(4000)
				child.Patched(c.now(), file("by-child"))
				grandchild.Start()
				c.at(4100)
				grandchild.Begin("a smaller part")
				c.at(4500)
				grandchild.Patched(c.now(), file("by-grandchild"))
				grandchild.Used(5, 0, 1)
				grandchild.End()
				c.at(5000)
				child.Used(50, 20, 5)
				child.End()
				c.at(6000)
				main.Say("All done.")
				main.End()
				return true
			})
			compare(t, got, []string{
				`0 session_start`,
				`1000 turn_start "split it"`,
				`2000 tool_edit apply_patch before took 1`,
				`3000 session_start by child`,
				`3100 session_start by child`,
				`4000 tool_edit by child apply_patch by-child took 1`,
				`4000 session_start by grandchild`,
				`4100 session_start by grandchild`,
				`4500 tool_edit by grandchild apply_patch by-grandchild took 1`,
				`4500 turn_end by grandchild gpt-5.2-codex in=5 cached=0 out=1 all calls`,
				`5000 turn_end by child gpt-5.2-codex in=30 cached=20 out=5`,
				`6000 turn_context "All done."`,
				`6000 turn_end gpt-5.2-codex in=100 cached=0 out=10`,
			})
		})
	}
}

// Hooks do not report tokens or how long a command took. When one reports the
// end of a turn, the turn is read from the session file.
func TestReadTurn(t *testing.T) {
	var c clock
	thread := newThread(t, &c, "main")
	file := func(name string) string { return filepath.Join(thread.CWD, name) }
	size := func() int64 {
		info, err := os.Stat(thread.Path)
		if err != nil {
			t.Fatal(err)
		}
		return info.Size()
	}
	read := func(offset int64, state string, over, running bool) ([]string, int64, string) {
		t.Helper()
		turn, next, state, err := ReadTurn(thread.Path, offset, state, thread.CWD)
		if err != nil {
			t.Fatal(err)
		}
		if turn.Over != over || turn.Running != running {
			t.Errorf("over %t, running %t", turn.Over, turn.Running)
		}
		var got []string
		for _, ev := range turn.Events {
			got = append(got, describe(&c, thread.CWD, ev))
		}
		return got, next, state
	}
	thread.Start()
	thread.Begin("one")
	offset := size() // the hook runs after the first lines were written
	began := c.at(1000)
	c.at(4000)
	thread.Ran(began, "make")
	thread.Used(100, 0, 10)
	thread.Say("Done.")
	// The hook runs before the file says that the turn is over.
	got, next, state := read(offset, "", false, false)
	compare(t, got, []string{`4000 tool_edit exec_command took 3000`, `4000 turn_context "Done."`,
		`4000 turn_end  in=100 cached=0 out=10 all calls`})
	if next != size() {
		t.Fatalf("read up to %d of %d", next, size())
	}
	c.at(5000)
	thread.End()
	c.at(9000)
	thread.Begin("two")
	c.at(10_000)
	thread.Patched(c.now(), file("a"))
	thread.Used(200, 50, 20)
	c.at(11_000)
	thread.End()
	thread.Begin("three")
	// The rest of the first turn is not a turn, and the next one is read later.
	got, next, state = read(next, state, true, false)
	compare(t, got, []string{`9000 turn_start "two"`, `10000 tool_edit apply_patch a took 1`,
		`11000 turn_end gpt-5.2-codex in=150 cached=50 out=20 all calls`})
	if next >= size() {
		t.Fatal("read into the next turn")
	}
	c.at(12_000)
	thread.Open("make")
	got, _, _ = read(next, state, false, true)
	compare(t, got, []string{`11000 turn_start "three"`, `12000 tool_edit exec took 1`,
		`12000 turn_end gpt-5.2-codex in=0 cached=0 out=0 all calls`})

	// A file that is no session file, or is gone, has no turn.
	for _, path := range []string{"", filepath.Join(t.TempDir(), "gone.jsonl"), file("a")} {
		if turn, _, _, _ := ReadTurn(path, 0, "", thread.CWD); len(turn.Events) > 0 {
			t.Errorf("%q: %v", path, turn.Events)
		}
	}
}

// Trace 0.0.3 saved less about each file.
func TestStateOfAnOlderVersion(t *testing.T) {
	var saved map[string]cursor
	if err := json.Unmarshal([]byte(`{"/s.jsonl":{"offset":12,"session_id":"s","active":true}}`), &saved); err != nil {
		t.Fatal(err)
	}
	want := cursor{Offset: 12, State: State{SessionID: "s", Active: true}}
	if got := saved["/s.jsonl"]; got.Offset != want.Offset || got.SessionID != want.SessionID || !got.Active {
		t.Fatalf("cursor = %+v", got)
	}
	// It goes on in the middle of a turn.
	var c clock
	thread := newThread(t, &c, "s")
	thread.Start()
	thread.Begin("p")
	skipped := len(lines(t, thread.Path))
	c.at(2000)
	thread.Ran(testStart, "make")
	thread.End()
	p := Parser{Root: thread.CWD, State: saved["/s.jsonl"].State}
	var got []string
	for _, line := range lines(t, thread.Path)[skipped:] {
		events, err := p.Feed(line)
		if err != nil {
			t.Fatal(err)
		}
		for _, ev := range events {
			got = append(got, describe(&c, thread.CWD, ev))
		}
	}
	compare(t, got, []string{`2000 tool_edit exec_command took 2000`, `2000 turn_end  in=0 cached=0 out=0 all calls`})
}
