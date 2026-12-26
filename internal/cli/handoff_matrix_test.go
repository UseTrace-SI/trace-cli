//go:build !windows

package cli

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/UseTrace-SI/trace-cli/internal/agenttest"
	"github.com/UseTrace-SI/trace-cli/internal/engine"
	"github.com/UseTrace-SI/trace-cli/internal/store"
)

// trouble is one thing that can happen while an agent works. play is one or
// more turns of a session, and returns the session that goes on.
type trouble struct {
	name string
	play func(w *world, s *session) *session
}

// during is what Trace can say about a file that somebody else saved while an
// agent worked: not who it was. An agent that does not report all of its calls
// can have done it itself.
func (s *session) during(turns ...*madeTurn) string {
	if s.complete() {
		return unreported(append(turns, s.turn)...)
	}
	return s.turn.by("inferred", "turn") + "|" + s.turn.by("inferred", "command")
}

// cutOff leaves a call without a result, and a file it had begun to write.
func (s *session) cutOff() *origin {
	s.w.t.Helper()
	s.between()
	name := s.w.newName()
	s.w.logf("  %s is cut off while a command writes %s", s.id, name)
	switch {
	case s.codex != nil:
		s.codex.Open("make")
	case s.claude != nil:
		s.claude.Call(s.id+"-cut", "Bash", map[string]any{"command": "make"})
	}
	from := &origin{s.turn.by("inferred", "turn") + "|" + s.turn.by("inferred", "command")}
	s.w.change(name, from)
	s.turn.files = append(s.turn.files, name)
	s.w.notice()
	s.w.scan()
	return from
}

// kill stops the agent at once. It can be in the middle of writing a line.
func (s *session) kill() {
	s.w.t.Helper()
	half := s.logged && s.w.maybe()
	s.w.logf("  %s is killed (half a line: %t)", s.id, half)
	if !half {
		return
	}
	path := filepath.Join(s.w.codex, s.id+".jsonl")
	if s.claude != nil {
		path = s.claude.Path
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	s.w.must(err)
	_, err = f.WriteString(`{"timestamp":"2026-01-01T00:00:00.000Z","type":"assis`)
	s.w.must(errors.Join(err, f.Close()))
}

// restart is the user starting the agent again and going on with the session.
func (s *session) restart() {
	s.w.t.Helper()
	s.w.logf("%s is started again", s.id)
	if s.codex != nil {
		s.codex.Resume()
	}
	s.hook("SessionStart", map[string]any{"source": "resume"})
}

func (s *session) work() {
	s.w.t.Helper()
	s.ask("")
	s.edit(s.w.anyFile())
	if s.w.maybe() {
		s.generate(s.w.anyFile())
	}
	s.done("")
}

func losing(hook string) func(w *world, s *session) *session {
	return func(w *world, s *session) *session {
		s.lose[hook] = true
		turn := s.ask("")
		if hook == "UserPromptSubmit" && s.hooks && !s.logged {
			turn.prompt = "" // nothing else has it
		}
		from := s.edit(w.anyFile())
		if hook == "PostToolUse" && !s.complete() {
			from.want = turn.by("inferred", "turn")
		}
		if hook != "Stop" {
			delete(s.lose, hook)
			s.edit(w.anyFile())
			s.done("")
			return s
		}
		s.done("")
		w.pass(time.Minute)
		saved := w.person(w.anyFile(), w.nobody())
		if !s.logged {
			// Nothing says that the turn was over by then.
			turn.tag = engine.TagInterrupted
			saved.want = turn.by("inferred", "turn")
		}
		delete(s.lose, hook)
		s.work()
		return s
	}
}

var troubles = []trouble{
	{"nothing", func(w *world, s *session) *session {
		s.work()
		return s
	}},
	{"hooks that run twice", func(w *world, s *session) *session {
		s.twice = true
		s.work()
		s.twice = false
		return s
	}},
	{"a lost prompt hook", losing("UserPromptSubmit")},
	{"a lost tool hook", losing("PostToolUse")},
	{"a lost stop hook", losing("Stop")},
	{"a recorder that is behind", func(w *world, s *session) *session {
		w.behind = true
		s.work()
		s.work()
		w.behind = false
		w.pass(time.Minute)
		return s
	}},
	{"a cancelled turn", func(w *world, s *session) *session {
		s.ask("")
		s.edit(w.anyFile())
		if w.maybe() {
			s.cutOff()
		}
		s.cancel()
		return s
	}},
	{"an agent that is killed and started again", func(w *world, s *session) *session {
		turn := s.ask("")
		turn.tag = engine.TagInterrupted
		s.edit(w.anyFile())
		cut := w.maybe()
		if cut {
			s.cutOff()
		}
		s.kill()
		w.pass(5 * time.Minute)
		saved := w.person(w.newName(), w.nobody())
		if cut || !s.logged {
			// It can still have been at work.
			saved.want = unreported(append(w.dead, turn)...) + "|" + turn.by("inferred", "turn")
		}
		s.restart()
		s.work()
		return s
	}},
	{"an agent that is killed, and another session that goes on", func(w *world, s *session) *session {
		turn := s.ask("")
		turn.tag = "open"
		s.edit(w.anyFile()).want += "|" + turn.by("inferred", "turn")
		s.kill()
		w.dead = append(w.dead, turn)
		w.pass(20 * time.Minute)
		w.person(w.newName(), w.nobody())
		next := w.session(s.agent)
		next.work()
		return next
	}},
	{"Trace starts again during a turn", func(w *world, s *session) *session {
		s.ask("")
		s.edit(w.anyFile())
		w.pass(30 * time.Second)
		w.down()
		w.up()
		s.edit(w.anyFile())
		s.done("")
		return s
	}},
	{"Trace is not running when a turn ends", func(w *world, s *session) *session {
		s.ask("")
		s.edit(w.anyFile())
		w.pass(30 * time.Second)
		w.logf("Trace is stopped")
		w.down()
		s.edit(w.newName())
		s.done("")
		w.person(w.newName(), w.unwatched())
		w.logf("Trace is started")
		w.up()
		return s
	}},
	{"Trace is not running between two turns", func(w *world, s *session) *session {
		s.work()
		w.pass(time.Minute)
		w.logf("Trace is stopped")
		w.down()
		w.person(w.anyFile(), w.unwatched())
		w.logf("Trace is started")
		w.up()
		s.work()
		return s
	}},
	{"a person who saves a file during a turn", func(w *world, s *session) *session {
		s.ask("")
		mine := w.anyFile()
		s.edit(mine)
		w.pass(30 * time.Second)
		w.person(w.one(mine, w.anyFile()), s.during(w.dead...))
		s.edit(w.anyFile())
		s.done("")
		return s
	}},
	{"a person who commits during a turn", func(w *world, s *session) *session {
		s.ask("")
		name := w.anyFile()
		s.edit(name)
		w.commit(name)
		s.edit(w.anyFile())
		s.done("")
		w.commit("-A")
		return s
	}},
	{"an agent that commits", func(w *world, s *session) *session {
		s.ask("")
		s.edit(w.anyFile())
		s.run("git commit", func() { w.commit("-A") })
		s.done("")
		return s
	}},
	{"a git command that holds the index lock", func(w *world, s *session) *session {
		s.ask("")
		s.edit(w.anyFile())
		lock := strings.TrimSpace(w.git("rev-parse", "--path-format=absolute", "--git-path", "index.lock"))
		w.must(os.WriteFile(lock, nil, 0600))
		s.done("")
		w.must(os.Remove(lock))
		return s
	}},
	{"a stash that is taken back", func(w *world, s *session) *session {
		s.ask("")
		s.edit("main.go")
		s.run("git stash", func() {
			// A file that is only staged would come back with the stash.
			w.git("add", "-A")
			w.git("stash", "push", "-q")
			w.touched()
		})
		s.run("git stash pop", func() {
			w.git("stash", "pop", "-q")
			w.touched()
		})
		s.done("")
		return s
	}},
	{"a subagent", func(w *world, s *session) *session {
		s.ask("")
		s.edit(w.anyFile())
		s.subagent()
		s.edit(w.anyFile())
		s.done("")
		return s
	}},
	{"two agents at work", func(w *world, s *session) *session {
		other := w.session(w.one("claude-code", "codex", "cursor"))
		s.ask("")
		other.ask("")
		s.edit(w.newName())
		other.edit(w.newName())
		s.edit(w.newName())
		if w.maybe() {
			s.done("")
			other.edit(w.newName())
			other.done("")
		} else {
			other.done("")
			s.done("")
		}
		other.quit()
		return s
	}},
	{"two agents that edit one file at once", func(w *world, s *session) *session {
		other := w.session(w.one("claude-code", "codex", "cursor"))
		s.ask("")
		other.ask("")
		name := w.newName()
		one := s.edit(name)
		other.atOnce = true
		two := other.edit(name)
		other.atOnce = false
		prompts := []string{"?" + s.turn.prompt, "?" + other.turn.prompt}
		slices.Sort(prompts)
		contested := "|unknown uncertain contested " + strings.Join(prompts, " ")
		one.want += contested
		two.want += contested
		s.done("")
		other.done("")
		other.quit()
		return s
	}},
	{"a renamed file", func(w *world, s *session) *session {
		s.ask("")
		name := w.newName()
		s.edit(name)
		if w.maybe() {
			s.done("")
			w.person(name, w.nobody())
			s.ask("")
		}
		to := w.newName()
		s.run("mv "+name+" "+to, func() { w.rename(name, to) })
		if w.maybe() {
			s.edit(to)
		}
		s.done("")
		return s
	}},
	{"a file that is renamed and edited at once", func(w *world, s *session) *session {
		s.ask("")
		name := w.newName()
		s.edit(name)
		s.edit(name)
		to := w.newName()
		from := &origin{s.turn.by("inferred", "command")}
		s.run("refactor", func() {
			lines := w.files[name]
			w.rename(name, to)
			w.put(to, slices.Concat(guessed(lines), w.lines(1, from)))
		})
		s.done("")
		return s
	}},
	{"a file that is deleted and written again", func(w *world, s *session) *session {
		s.ask("")
		name := w.newName()
		s.edit(name)
		same := w.files[name]
		s.run("rm "+name, func() { w.put(name, nil) })
		if w.maybe() {
			s.run("restore "+name, func() { w.put(name, same) })
		} else {
			s.edit(name)
		}
		s.done("")
		return s
	}},
	{"a file that is too large for a while", func(w *world, s *session) *session {
		s.ask("")
		name := w.newName()
		s.edit(name)
		small := w.files[name]
		s.run("log to "+name, func() {
			w.put(name, slices.Concat(small, []*fileLine{{text: strings.Repeat("x", maxWorldFile), from: &origin{}}}))
		})
		if w.maybe() {
			s.done("")
			s.ask("")
		}
		s.run("clean "+name, func() { w.put(name, small) })
		s.edit(name)
		s.done("")
		return s
	}},
	{"a file that cannot be read for a while", func(w *world, s *session) *session {
		if os.Getuid() == 0 {
			return s
		}
		name := w.newName()
		s.ask("")
		s.edit(name)
		s.done("")
		path := filepath.Join(w.root, name)
		w.must(os.Chmod(path, 0))
		w.unseen[name] = time.Now()
		s.work()
		w.must(os.Chmod(path, 0600))
		w.unseen[name] = time.Now()
		s.work()
		return s
	}},
	{"a large change of a large file", func(w *world, s *session) *session {
		s.ask("")
		name := w.newName()
		long := &origin{s.turn.by("exact", "tool") + "|unknown uncertain "}
		s.editing([]string{name}, func() { w.put(name, w.lines(4000, long)) })
		next := &origin{s.turn.by("exact", "tool") + "|unknown uncertain "}
		s.editing([]string{name}, func() {
			lines := slices.Clone(w.files[name])
			for i := range lines {
				if i%3 == 0 {
					lines[i] = w.lines(1, next)[0]
				}
			}
			w.put(name, lines)
		})
		s.done("")
		return s
	}},
	{"a watcher that misses changes", func(w *world, s *session) *session {
		s.ask("")
		s.edit(w.anyFile())
		s.between()
		clear(w.unseen)
		s.atOnce = true
		name := w.newName()
		from := &origin{s.turn.by("inferred", "command")}
		s.run("generate "+name, func() {
			w.change(name, from)
			clear(w.unseen)
			w.must(os.WriteFile(filepath.Join(w.root, ".trace", "force-scan"), []byte("1\n"), 0600))
		})
		s.turn.files = append(s.turn.files, name)
		s.done("")
		s.atOnce = false
		return s
	}},
	{"a message during a turn", func(w *world, s *session) *session {
		if s.codex == nil {
			s.work() // the others do not say when that happens
			return s
		}
		turn := s.ask("")
		first := s.edit(w.anyFile())
		s.between()
		s.codex.User("And the tests")
		s.hook("UserPromptSubmit", map[string]any{"prompt": "And the tests"})
		w.scan()
		turn.prompt += "\n\nAnd the tests"
		first.want = turn.by("exact", "tool")
		s.edit(w.anyFile())
		s.done("")
		return s
	}},
	{"files that are staged, changed again and untracked", func(w *world, s *session) *session {
		w.pass(time.Minute)
		w.person("main.go", w.nobody())
		w.git("add", "main.go")
		w.pass(time.Minute)
		w.person("main.go", w.nobody())
		w.person(w.newName(), w.nobody())
		s.work()
		return s
	}},
}

// guessed is what Trace says about lines whose file was renamed and changed at
// the same time: the former name was found by content, unless Git knows it.
func guessed(lines []*fileLine) []*fileLine {
	weaker := map[*origin]*origin{}
	var out []*fileLine
	for _, line := range lines {
		if weaker[line.from] == nil {
			weaker[line.from] = &origin{line.from.want + "|" + strings.ReplaceAll(line.from.want, " exact ", " inferred ")}
		}
		out = append(out, &fileLine{line.text, weaker[line.from]})
	}
	return out
}

func (w *world) rename(from, to string) {
	w.t.Helper()
	w.must(os.MkdirAll(filepath.Dir(filepath.Join(w.root, to)), 0700))
	w.must(os.Rename(filepath.Join(w.root, from), filepath.Join(w.root, to)))
	w.files[to] = w.files[from]
	delete(w.files, from)
	w.unseen[from], w.unseen[to] = time.Now(), time.Now()
}

func (w *world) commit(what string) {
	w.t.Helper()
	w.notice()
	w.logf("git commit %s", what)
	w.git("add", what)
	w.git("commit", "-q", "--allow-empty", "-m", "work")
	w.drain()
}

// touched has the watcher look at every file, after Git changed some.
func (w *world) touched() {
	for name := range w.files {
		w.unseen[name] = time.Now()
	}
}

// subagent has part of the turn done by another agent.
func (s *session) subagent() {
	s.w.t.Helper()
	w := s.w
	w.n++
	id := fmt.Sprintf("helper-%d", w.n)
	w.logf("  %s starts %s", s.id, id)
	by := s.turn.by("exact", "tool")
	if s.cursor != nil {
		// Cursor says only that it is done and how long it took.
		s.between()
		from := time.Now()
		name := w.newName()
		w.change(name, &origin{s.turn.by("inferred", "command")})
		s.turn.files = append(s.turn.files, name)
		s.hook("SubagentStop", map[string]any{"duration_ms": time.Since(from).Milliseconds() + 1})
		w.notice()
		return
	}
	if s.codex != nil {
		child := *s
		log := ""
		if s.logged {
			log = filepath.Join(w.codex, id+".jsonl")
			w.logs = append(w.logs, log)
		}
		child.codex = &agenttest.Codex{T: w.t, Path: log, CWD: w.root, ID: id, Now: time.Now, Parent: s.codex, Copy: w.maybe()}
		child.codex.Start()
		child.codex.Begin("Help")
		from := child.edit(w.newName())
		from.want = by
		child.between()
		child.say("Helped.")
		child.codex.End()
		w.scan()
		s.calls = child.calls
		return
	}
	s.hook("SubagentStart", map[string]any{"agent_id": id, "agent_type": "general-purpose"})
	helper := *s.claude
	helper.Agent, helper.Path = id, filepath.Join(filepath.Dir(w.root), s.id+"-"+id+".jsonl")
	w.logs = append(w.logs, helper.Path)
	helper.User("Help")
	helper.Uses(100, 9)
	s.turn.tokens += 9
	s.between()
	name, from := w.newName(), &origin{by}
	returned := helper.Call(id+"-1", "Write", map[string]any{"file_path": filepath.Join(w.root, name)})
	w.change(name, from)
	s.turn.files = append(s.turn.files, name)
	returned(false)
	s.hook("PostToolUse", map[string]any{"tool_name": "Write", "tool_use_id": id + "-1", "agent_id": id, "agent_type": "general-purpose",
		"tool_input": map[string]any{"file_path": filepath.Join(w.root, name)}, "duration_ms": 3})
	w.notice()
	s.between()
	helper.Say("Helped.")
	s.hook("SubagentStop", map[string]any{"agent_id": id, "agent_transcript_path": helper.Path, "last_assistant_message": "Helped."})
}

// nobody is what Trace says about a file that a person saves while no agent
// works. An agent that was killed could still be at work, as far as is known.
func (w *world) nobody() string {
	if len(w.dead) > 0 {
		return unreported(w.dead...)
	}
	return outside
}

// unwatched is what it says about one that was saved while it was not running.
func (w *world) unwatched() string {
	return strings.TrimSuffix(strings.Replace(unreported(w.dead...), "unreported", "unwatched", 1), " ")
}

// emptyWorldDB performs the store's migrations once for the matrix. Close
// the last connection before copying so SQLite checkpoints its WAL. Each
// world gets a separate file before it records its own baseline.
func emptyWorldDB(t *testing.T) []byte {
	t.Helper()
	path := filepath.Join(t.TempDir(), "trace.db")
	db, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// TestHandoffMatrix passes work from one agent to the other and back, in all
// combinations and amid all the trouble above. Every run is the same each time
// its number is given in TRACE_MATRIX_SEED.
func TestHandoffMatrix(t *testing.T) {
	if testing.Short() {
		t.Skip("records many sessions")
	}
	runs := 20
	if n, err := strconv.Atoi(os.Getenv("TRACE_MATRIX_RUNS")); err == nil {
		runs = n
	}
	only := os.Getenv("TRACE_MATRIX_SEED")
	isolateWorld(t)
	emptyDB := emptyWorldDB(t)
	bin := t.TempDir()
	for _, program := range []string{"claude", "codex", "agent"} {
		// It leaves what it was started with in the worktree it works in.
		script := "#!/bin/sh\n[ \"$1\" = --version ] && { echo '2.1.355 (Claude Code)'; exit; }\nprintf '%s\\0' " + program + " \"$@\" > .trace/launched\n"
		if err := os.WriteFile(filepath.Join(bin, program), []byte(script), 0700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	next := 0
	agents := []string{"claude-code", "codex", "cursor"}
	for _, first := range agents {
		for _, second := range agents {
			t.Run(first+" to "+second, func(t *testing.T) {
				for range runs {
					run := next
					next++
					if only != "" && only != strconv.Itoa(run) {
						continue
					}
					t.Run(strconv.Itoa(run), func(t *testing.T) {
						t.Parallel()
						handOff(t, run, first, second, emptyDB)
					})
				}
			})
		}
	}
}

// handoffResult is what trace resume says.
type handoffResult struct {
	Step         int64    `json:"step"`
	SafetyStep   int64    `json:"safety_step"`
	SessionID    string   `json:"session_id"`
	Mode         string   `json:"mode"`
	Path         string   `json:"path"`
	Goal         string   `json:"goal"`
	Turns        int      `json:"turns"`
	Context      string   `json:"context"`
	ChangedSince []string `json:"changed_since"`
	Todos        []string `json:"todos"`
	NotStored    []string `json:"files_not_stored"`
	Interrupted  bool     `json:"interrupted"`
	Unfinished   *struct {
		Prompt   string `json:"prompt"`
		Finished bool   `json:"finished"`
	} `json:"unfinished_turn"`
}

func (w *world) resume(args ...string) handoffResult {
	w.t.Helper()
	out, err := runResumeCmd(w.t, w.root, true, args...)
	if err != nil {
		w.t.Fatalf("trace resume %v: %v\n%s", args, err, out)
	}
	var result handoffResult
	if err := json.Unmarshal([]byte(out), &result); err != nil {
		w.t.Fatalf("trace resume %v: %v\n%s", args, err, out)
	}
	return result
}

func (w *world) query(query string, args ...any) string {
	w.t.Helper()
	var out string
	w.must(w.e.DB.QueryRow(query, args...).Scan(&out))
	return out
}

func (s *session) traceID() string {
	s.w.t.Helper()
	return s.w.query("SELECT id FROM sessions WHERE agent_sid=? ORDER BY started_at DESC LIMIT 1", s.id)
}

func (w *world) onDisk() map[string]string { return worktreeFiles(w.t, w.root) }

func changed(before, after map[string]string) []string {
	keys := map[string]bool{}
	for key := range before {
		keys[key] = before[key] != after[key]
	}
	for key := range after {
		keys[key] = before[key] != after[key]
	}
	maps.DeleteFunc(keys, func(_ string, differs bool) bool { return !differs })
	return slices.Sorted(maps.Keys(keys))
}

// suffer plays a kind of trouble and checks all that was recorded so far.
func (w *world) suffer(s *session, what trouble) *session {
	w.t.Helper()
	w.logf("--- %s", what.name)
	s = what.play(w, s)
	w.checkLines()
	w.checkTurns()
	if w.t.Failed() {
		w.t.Fatalf("after %s", what.name)
	}
	return s
}

const (
	decision = "The cache stays a plain map, because it never grows."
	todo     = "handle the errors of the parser"
)

func handOff(t *testing.T, run int, first, second string, emptyDB []byte) {
	w := newWorldWithDB(t, uint64(run), emptyDB)
	s := w.session(first)
	s.ask(fmt.Sprintf("Build part %d. Keep the public API as it is.", run))
	s.edit("main.go")
	s.done(decision)
	// Each kind of trouble comes up in every combination of agents.
	for i := range 3 {
		s = w.suffer(s, troubles[(run*3+i)%len(troubles)])
	}

	// The last turn before the handoff.
	last := s.ask("")
	edited := s.edit(w.anyFile())
	how := w.one("finished", "cancelled", "killed", "finished without saying so")
	w.logf("--- the last turn is %s", how)
	said := decision + "\n\nNext steps:\n- " + todo + "\n- write docs"
	switch how {
	case "finished":
		s.done(said)
	case "cancelled":
		s.cancel()
	case "killed":
		last.tag = "open"
		if w.maybe() {
			s.cutOff()
		}
		s.kill()
	default:
		if !s.logged || s.agent == "claude-code" {
			last.tag = "open" // Codex says so in its session file
		}
		s.lose["Stop"] = true
		s.done(said)
	}
	open := last.tag == "open"
	if open {
		// What its agent reported is only sorted out when the turn is over.
		edited.want += "|" + last.by("inferred", "turn")
	}
	if w.maybe() {
		// What somebody changed after that has to survive, staged or not.
		w.pass(time.Minute)
		from := w.nobody()
		if open {
			from += "|" + unreported(append(w.dead, last)...) + "|" + last.by("inferred", "turn")
		}
		w.person(w.one("main.go", w.newName()), from)
		w.git("add", "-A")
		w.person("main.go", from)
	}
	w.pass(time.Minute)
	w.checkLines()
	w.checkTurns()

	mode := w.one("in-place", "fork", "rewind")
	step, err := strconv.ParseInt(w.query("SELECT MAX(k.seq) FROM keyframes k JOIN turns t ON t.id=k.turn_id WHERE t.session_id=?", s.traceID()), 10, 64)
	w.must(err)
	w.logf("--- %s goes on: %s, step %d", second, mode, step)
	args := []string{s.traceID(), "--session", "--agent", second}
	switch mode {
	case "fork":
		args = append(args, "--fork")
	case "rewind":
		args = []string{strconv.FormatInt(step, 10), "--step", "--agent", second}
	}
	files, before := w.onDisk(), w.state()
	preview := w.resume(append(args, "--preview")...)
	if after := w.state(); !maps.Equal(before, after) {
		t.Fatalf("the preview changed %v", changed(before, after))
	}
	w.checkHandoff(s, preview, mode, open, how)

	result := w.resume(args...)
	next := w
	switch {
	case mode == "fork":
		if diff := changed(files, w.onDisk()); len(diff) > 0 || w.state()[".git/index"] != before[".git/index"] {
			t.Errorf("a fork changed %v of the worktree it left", diff)
		}
		next = w.fork(result.Path)
	case mode == "rewind":
		if result.SafetyStep > 0 || len(changed(files, w.onDisk())) > 0 {
			w.wantStep(result.SafetyStep, w.files) // it can be undone
		}
		w.files = maps.Clone(w.taken[step])
		for _, name := range changed(files, w.onDisk()) {
			w.unseen[name] = time.Now()
		}
	default:
		if diff := changed(files, w.onDisk()); len(diff) > 0 || w.state()[".git/index"] != before[".git/index"] {
			t.Errorf("a handoff in place changed %v", diff)
		}
	}
	if open && mode != "fork" {
		last.tag = engine.TagInterrupted
		if how != "killed" && s.logged {
			last.tag = engine.TagTurn
		}
		if !s.hooks {
			last.tokens = 0 // only the reader of the session file knows them
		}
	}
	w.checkSteps()
	w.checkTurns()
	if t.Failed() {
		t.FailNow()
	}

	// The other agent goes on, and hands the work back.
	b, err := os.ReadFile(filepath.Join(next.root, ".trace", "launched"))
	w.must(err)
	command := strings.Split(strings.TrimSuffix(string(b), "\x00"), "\x00")
	if program := map[string]string{"claude-code": "claude", "codex": "codex", "cursor": "agent"}[second]; len(command) != 2 || command[0] != program {
		t.Fatalf("started %q", command)
	}
	n := next.session(second)
	n.goal = s.goal
	n.ask(command[1])
	n.edit("main.go")
	n.done("Handled the errors.")
	n = next.suffer(n, troubles[next.rnd.IntN(len(troubles))])
	next.pass(time.Minute)
	back := next.resume(n.traceID(), "--session", "--agent", first, "--preview")
	if back.Goal != n.goal || strings.Contains(back.Context, "(continued from step ") != (n.goal == s.goal) {
		t.Errorf("handed back with the goal %q, want %q\n%s", back.Goal, n.goal, back.Context)
	}
	next.checkSpool()
	if next != w {
		if diff := changed(files, w.onDisk()); len(diff) > 0 {
			t.Errorf("the work in the fork changed %v of the worktree it left", diff)
		}
		w.checkSpool()
	}
}

// checkHandoff checks what the next agent is told.
func (w *world) checkHandoff(s *session, h handoffResult, mode string, open bool, how string) {
	w.t.Helper()
	want := func(ok bool, format string, args ...any) {
		w.t.Helper()
		if !ok {
			w.t.Errorf(format+"\n%s", append(args, h.Context)...)
		}
	}
	want(h.Goal == s.goal, "goal %q, want %q", h.Goal, s.goal)
	want(strings.Contains(h.Context, "\n## Original goal\n\n"+s.goal+"\n"), "the goal is missing")
	want(strings.Contains(h.Context, "AGENTS.md"), "the project's instructions are not named")
	var turns int
	var latest *madeTurn
	for _, turn := range w.turns {
		if turn.session == s && turn.tag != "open" {
			turns++
			latest = turn
			line := cmp.Or(strings.Join(strings.Fields(turn.prompt), " "), "(no prompt recorded)")
			want(strings.Contains(h.Context, ": "+line+"\n"), "the turn %q is missing", line)
		}
	}
	want(h.Turns == turns, "%d turns, want %d", h.Turns, turns)
	knowsEnd := s.logged && how != "killed"
	want((h.Unfinished != nil) == (open && mode != "rewind"), "unfinished: %v", h.Unfinished)
	if h.Unfinished != nil {
		want(h.Unfinished.Prompt == s.turn.prompt && h.Unfinished.Finished == knowsEnd, "unfinished: %+v", h.Unfinished)
		want(strings.Contains(h.Context, "never finished") == !knowsEnd, "says the wrong thing about the end")
	}
	want(h.Interrupted == (latest.tag == engine.TagInterrupted), "interrupted: %t", h.Interrupted)
	if how == "finished" || how != "killed" && how != "cancelled" && s.logged && !(open && mode == "rewind") {
		want(slices.Equal(h.Todos, []string{todo, "write docs"}) && strings.Contains(h.Context, decision), "the decision or the open items %q are missing", h.Todos)
	}
	if mode == "rewind" {
		want(len(h.ChangedSince) == 0, "changed since: %v", h.ChangedSince)
		return
	}
	var since []string
	at := w.taken[h.Step]
	for name := range w.files {
		if content(at[name]) != content(w.files[name]) || at[name] == nil {
			since = append(since, name)
		}
	}
	for name := range at {
		if w.files[name] == nil {
			since = append(since, name)
		}
	}
	slices.Sort(since)
	slices.Sort(h.ChangedSince)
	want(slices.Equal(since, h.ChangedSince), "changed since step %d: %v, want %v", h.Step, h.ChangedSince, since)
}

// fork is the worktree that a handoff made, and what Trace knows in it.
func (w *world) fork(root string) *world {
	w.t.Helper()
	f := &world{t: w.t, rnd: w.rnd, root: root, codex: w.codex, n: w.n, files: map[string][]*fileLine{}, unseen: map[string]time.Time{}, taken: map[int64]map[string][]*fileLine{}}
	w.t.Cleanup(func() {
		if w.t.Failed() {
			w.t.Logf("in the fork:\n%s", strings.Join(f.did, "\n"))
		}
		if f.e != nil {
			f.e.Close()
		}
	})
	// Trace is set up for the agent there, and .git is a file in a worktree.
	setup := []string{".claude/settings.local.json", ".codex/hooks.json", ".cursor/hooks.json", ".cursor/mcp.json", ".git", ".mcp.json"}
	for _, name := range changed(w.onDisk(), f.onDisk()) {
		if !slices.Contains(setup, name) {
			w.t.Errorf("%s differs in the fork", name)
		}
	}
	known := &origin{"baseline exact "}
	for name, lines := range w.files {
		f.files[name] = []*fileLine{}
		for _, line := range lines {
			f.files[name] = append(f.files[name], &fileLine{line.text, known})
		}
	}
	if staged := f.git("diff", "--cached", "--name-only"); staged != "" {
		w.t.Errorf("staged in the fork: %s", staged)
	}
	f.up()
	return f
}
