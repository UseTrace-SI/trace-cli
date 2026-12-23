package engine

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/UseTrace-SI/trace-cli/internal/adapters"
	"github.com/UseTrace-SI/trace-cli/internal/agenttest"
	"github.com/UseTrace-SI/trace-cli/internal/event"
)

// A message sent while the agent works does not begin another turn.
func TestMessagesDuringATurn(t *testing.T) {
	r := newRevertRepo(t, map[string]string{"base": "base\n"})
	message := func(at int64, turn, text string) step {
		s := prompt(at, "codex", text)
		s.ev.AgentTurnID = turn
		return s
	}
	r.play(message(0, "t1", "build it"), saved(1000, "a", "1\n"), edit(1050, "codex", "a"))
	r.reopen()
	r.play(message(20_000, "t1", "with tests"), message(20_100, "t1", "with tests"), // from two sources
		saved(21_000, "b", "2\n"), edit(21_050, "codex", "b"), done(30_000, "codex"),
		message(40_000, "t2", "build it"), done(50_000, "codex"))
	want := []turnRow{{"build it\n\nwith tests", TagTurn, "a,b"}, {"build it", TagTurn, ""}}
	if got := r.turns(); !slices.Equal(got, want) {
		t.Fatalf("turns = %+v, want %+v", got, want)
	}
	var messages int
	if err := r.e.DB.QueryRow("SELECT COUNT(*) FROM messages WHERE role='user'").Scan(&messages); err != nil || messages != 3 {
		t.Fatalf("%d user messages, want 3 (%v)", messages, err)
	}
}

// Codex's hooks report neither tokens nor how long a command ran. Both come
// from its session file when a hook reports the end of the turn.
func TestCodexTurnFromItsSessionFile(t *testing.T) {
	r := newRevertRepo(t, map[string]string{"base": "base\n"})
	now := r.at
	at := func(ms int64) int64 { now = r.at + ms; return now }
	codex := &agenttest.Codex{T: t, Path: filepath.Join(t.TempDir(), "rollout.jsonl"), CWD: r.root, ID: "codex",
		Now: func() time.Time { return time.UnixMilli(now) }}
	hook := func(ms int64, name string, fields map[string]any) {
		t.Helper()
		adapter, _ := adapters.Lookup("codex")
		body := codex.Hook(name, fields)
		events, err := adapters.DecodeHook(adapter, adapters.NewHookCall("codex", "codex", name, true, nil), body, r.root)
		if err != nil {
			t.Fatal(err)
		}
		for _, ev := range events {
			r.play(step{at: ms, agent: "codex", ev: ev})
		}
	}
	at(0)
	codex.Start()
	codex.Begin("build it")
	hook(0, "UserPromptSubmit", map[string]any{"prompt": "build it"})
	at(5000)
	codex.Say("Looking.")
	codex.Ran(time.UnixMilli(r.at+4900), "cat base", "base")
	r.play(saved(10_000, "person", "1\n"))
	at(30_000)
	r.play(saved(29_000, "made", "1\n"))
	codex.Ran(time.UnixMilli(r.at+28_000), "make")
	hook(30_100, "PostToolUse", map[string]any{"tool_name": "Bash", "tool_use_id": "call-1", "tool_input": map[string]any{"command": "make"}})
	at(40_000)
	codex.Patched(time.UnixMilli(now), filepath.Join(r.root, "patched"))
	r.play(saved(40_000, "patched", "1\n")) // its hook was lost
	codex.Used(2_000_000, 1_000_000, 100_000)
	codex.Say("Built it.")
	hook(41_000, "Stop", map[string]any{"last_assistant_message": "Built it."})
	at(41_100)
	codex.End()

	want := []turnRow{{"build it", TagTurn, "made,patched"}}
	if got := r.turns(); !slices.Equal(got, want) {
		t.Fatalf("turns = %+v, want %+v", got, want)
	}
	for name, want := range map[string]string{"made": "codex inferred command", "patched": "codex exact tool",
		"person": "unknown uncertain unreported ?build it"} {
		if got := r.origin(name); got != want {
			t.Errorf("%s: %s, want %s", name, got, want)
		}
	}
	var model, reasoning, tools, read, pricing string
	var in, cached, out int
	var cost float64
	if err := r.e.DB.QueryRow(`SELECT model,reasoning,tool_calls,files_read,tokens_in,cache_read_tokens,tokens_out,cost_usd,pricing_source FROM turns`).
		Scan(&model, &reasoning, &tools, &read, &in, &cached, &out, &cost, &pricing); err != nil {
		t.Fatal(err)
	}
	if model != "gpt-5.2-codex" || in != 1_000_000 || cached != 1_000_000 || out != 100_000 || cost < 3.3 || cost > 3.4 || pricing == "" {
		t.Errorf("model %q, tokens %d/%d/%d, cost %v (%s)", model, in, cached, out, cost, pricing)
	}
	if reasoning != "Assistant response: Looking.\n\nAssistant response: Built it." {
		t.Errorf("reasoning = %q", reasoning)
	}
	if tools != `[{"name":"exec_command"},{"name":"apply_patch","path":"patched"}]` || read != `["base"]` {
		t.Errorf("tools = %s, read = %s", tools, read)
	}
}

// A subagent has its own session, but its work and its cost belong to the turn
// it works for.
func TestCodexSubagentUsage(t *testing.T) {
	r := newRevertRepo(t, map[string]string{"base": "base\n"})
	child := func(at int64, ev event.Event) step {
		ev.AgentSessionID, ev.ParentSessionID, ev.SubagentID = "codex:child", "codex", "child"
		return step{at: at, agent: "codex", ev: ev}
	}
	usage := func(ev event.Event, in, out int64) event.Event {
		ev.Kind, ev.Model, ev.TokensIn, ev.TokensOut = event.TurnEnd, "gpt-5.2-codex", in, out
		return ev
	}
	r.play(prompt(0, "codex", "one"), child(100, event.Event{Kind: event.SessionStart}),
		child(200, event.Event{Kind: event.FileRead, ToolName: "exec_command", Paths: []string{"base"}}),
		saved(1000, "a", "1\n"), child(1050, event.Event{Kind: event.ToolEdit, ToolName: "apply_patch", Paths: []string{"a"}}),
		child(2000, usage(event.Event{}, 1000, 100)),
		step{at: 3000, agent: "codex", ev: usage(event.Event{}, 10, 1)},
		// The same subagent works for a later turn too.
		prompt(20_000, "codex", "two"), child(20_100, event.Event{Kind: event.SessionStart}),
		saved(21_000, "b", "1\n"), child(21_050, event.Event{Kind: event.ToolEdit, ToolName: "apply_patch", Paths: []string{"b"}}),
		child(22_000, usage(event.Event{}, 2000, 200)),
		step{at: 23_000, agent: "codex", ev: usage(event.Event{}, 20, 2)})
	want := []turnRow{{"one", TagTurn, "a"}, {"two", TagTurn, "b"}}
	if got := r.turns(); !slices.Equal(got, want) {
		t.Fatalf("turns = %+v, want %+v", got, want)
	}
	var tokens, read []string
	rows, err := r.e.DB.Query("SELECT tokens_in||'/'||tokens_out||' '||(cost_usd>0),COALESCE(files_read,'') FROM turns ORDER BY started_at")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var used, files string
		if err := rows.Scan(&used, &files); err != nil {
			t.Fatal(err)
		}
		tokens, read = append(tokens, used), append(read, files)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(tokens, []string{"1010/101 1", "2020/202 1"}) || !slices.Equal(read, []string{`["base"]`, ""}) {
		t.Errorf("tokens = %q, read = %q", tokens, read)
	}
	if gaps, err := r.e.Gaps(0); err != nil || gaps.Prompts != 0 {
		t.Errorf("gaps = %+v, %v", gaps, err)
	}
}

// With hooks and the session file both in use, either can report the end of a
// turn first.
func TestEndOfATurnReportedTwice(t *testing.T) {
	r := newRevertRepo(t, map[string]string{"base": "base\n"})
	path := filepath.Join(t.TempDir(), "rollout.jsonl")
	now := r.at
	codex := &agenttest.Codex{T: t, Path: path, CWD: r.root, ID: "codex", Now: func() time.Time { return time.UnixMilli(now) }}
	codex.Start()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	start := prompt(0, "codex", "only once")
	start.ev.TranscriptPath = path
	r.play(start)
	if err := r.e.startTranscript(r.session("codex"), path, info.Size()); err != nil {
		t.Fatal(err)
	}
	codex.Begin("only once")
	now += 5000
	codex.Say("Done.")
	codex.End()
	end := done(5100, "codex")
	end.ev.TranscriptPath = path
	r.play(done(5000, "codex"), end)
	if got := r.turns(); len(got) != 1 {
		t.Fatalf("turns = %+v, want one", got)
	}
}

// reopen stops the engine and starts another one.
func (r *revertRepo) reopen() {
	r.t.Helper()
	if err := r.e.Close(); err != nil {
		r.t.Fatal(err)
	}
	e, err := Open(r.root)
	if err != nil {
		r.t.Fatal(err)
	}
	r.t.Cleanup(func() { e.Close() })
	r.e = e
}

func (r *revertRepo) session(agent string) (id string) {
	r.t.Helper()
	if err := r.e.DB.QueryRow("SELECT id FROM sessions WHERE agent=? AND parent_session_id IS NULL", agent).Scan(&id); err != nil {
		r.t.Fatal(err)
	}
	return strings.TrimSpace(id)
}
