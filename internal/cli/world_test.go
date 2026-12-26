//go:build !windows

package cli

import (
	"cmp"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/UseTrace-SI/trace-cli/internal/adapters"
	"github.com/UseTrace-SI/trace-cli/internal/adapters/codex"
	"github.com/UseTrace-SI/trace-cli/internal/agenttest"
	"github.com/UseTrace-SI/trace-cli/internal/attribution"
	"github.com/UseTrace-SI/trace-cli/internal/daemon"
	"github.com/UseTrace-SI/trace-cli/internal/engine"
	"github.com/UseTrace-SI/trace-cli/internal/event"
	"github.com/UseTrace-SI/trace-cli/internal/gitx"
)

// world is a repository in which imitated agents and a person work while Trace
// records them. It knows who wrote every line, so what Trace says about it can
// be checked. Hooks, session files, the spool, the recorder's event sources
// and the engine are the real ones; the watcher's reports are made up, because
// its timing would make a run different every time.
type world struct {
	t       *testing.T
	rnd     *rand.Rand
	root    string
	codex   string // the folder of Codex session files
	e       *engine.Engine
	clock   []*sql.Stmt // shifts of recorded timestamps for this open database
	sources *sessionSources
	reader  *codex.Reader
	files   map[string][]*fileLine
	unseen  map[string]time.Time // changes the watcher has yet to report
	turns   []*madeTurn
	dead    []*madeTurn                      // whose agent was killed and never came back
	logs    []string                         // the transcripts written, for pass
	seq     int64                            // the latest step
	taken   map[int64]map[string][]*fileLine // the files at each step
	behind  bool                             // the recorder is slow to take the hooks' events
	n       int
	did     []string
}

// fileLine is a line and what Trace should say about its origin.
type fileLine struct {
	text string
	from *origin
}

// origin is what Trace should say about the lines of one change. Some depends
// on what happens later, so it can be corrected.
type origin struct {
	want string // alternatives are separated by "|"
}

// madeTurn is a turn that an agent really took.
type madeTurn struct {
	session            *session
	agent, prompt, tag string
	files              []string // changed by the agent
	tokens             int      // it wrote, as far as its session file says
}

const maxWorldFile = 200_000

// isolateWorld keeps simulated workspaces away from the user's own settings.
func isolateWorld(t *testing.T) {
	t.Helper()
	home := t.TempDir()
	for name, value := range map[string]string{"HOME": home, "TRACE_HOME": filepath.Join(home, "trace"), "TRACE_TEST_SPOOL": "1",
		"TRACE_MAX_FILE_BYTES": strconv.Itoa(maxWorldFile), "GIT_CONFIG_GLOBAL": os.DevNull, "GIT_CONFIG_NOSYSTEM": "1",
		"GIT_AUTHOR_NAME": "t", "GIT_AUTHOR_EMAIL": "t@example.invalid", "GIT_COMMITTER_NAME": "t", "GIT_COMMITTER_EMAIL": "t@example.invalid"} {
		t.Setenv(name, value)
	}
}

func newWorld(t *testing.T, seed uint64) *world {
	t.Helper()
	return newWorldWithDB(t, seed, nil)
}

func newWorldWithDB(t *testing.T, seed uint64, emptyDB []byte) *world {
	t.Helper()
	// Trace always works with the real path; the one of macOS is a link.
	tmp, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	w := &world{t: t, rnd: rand.New(rand.NewPCG(seed, 1)), root: filepath.Join(tmp, "repo"), codex: t.TempDir(),
		files: map[string][]*fileLine{}, unseen: map[string]time.Time{}, taken: map[int64]map[string][]*fileLine{}}
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("seed %d:\n%s", seed, strings.Join(w.did, "\n"))
		}
		if w.e != nil {
			w.e.Close()
		}
	})
	if err := os.Mkdir(w.root, 0700); err != nil {
		t.Fatal(err)
	}
	w.git("init", "-q", "-b", "main")
	known := &origin{"baseline exact "}
	for _, name := range []string{"main.go", "lib/util.go", "README.md", "AGENTS.md"} {
		w.put(name, w.lines(12, known))
	}
	w.git("add", "-A")
	w.git("commit", "-q", "-m", "base")
	if emptyDB != nil {
		dir := filepath.Join(w.root, ".trace")
		w.must(os.MkdirAll(dir, 0700))
		w.must(os.WriteFile(filepath.Join(dir, "trace.db"), emptyDB, 0600))
	}
	e, err := engine.Open(w.root)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.Baseline(); err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(e.Close(), addExclude(w.root), gitx.InstallHook(w.root)); err != nil {
		t.Fatal(err)
	}
	clear(w.unseen)
	w.up()
	return w
}

func (w *world) logf(format string, args ...any) {
	w.did = append(w.did, fmt.Sprintf(format, args...))
}

func (w *world) must(err error) {
	w.t.Helper()
	if err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) one(of ...string) string { return of[w.rnd.IntN(len(of))] }
func (w *world) maybe() bool             { return w.rnd.IntN(2) == 0 }

func (w *world) git(args ...string) string {
	w.t.Helper()
	cmd := exec.Command("git", append([]string{"-C", w.root, "-c", "user.name=t", "-c", "user.email=t@example.invalid"}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		w.t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return string(out)
}

// The recorder.

func (w *world) up() {
	w.t.Helper()
	e, err := engine.Open(w.root)
	w.must(err)
	w.e = e
	w.sources = newSessionSources(e.Process)
	w.sources.settle = w.drain
	w.openReader()
	w.must(e.CatchUp())
	clear(w.unseen)
	w.drain()
	w.scan()
}

func (w *world) openReader() {
	w.t.Helper()
	reader, err := codex.NewReader(w.root, w.codex, nil)
	w.must(err)
	w.reader = reader
}

func (w *world) down() {
	w.t.Helper()
	w.must(w.e.Close())
	w.clock = nil // the prepared statements belonged to the closed database
	w.e = nil
}

// drain has the recorder take the events that hooks left in the spool.
func (w *world) drain() {
	w.t.Helper()
	if w.e == nil {
		return
	}
	done, cancel := context.WithCancel(context.Background())
	cancel()
	w.must(daemon.ServeCheckedWithLogger(done, filepath.Join(w.root, ".trace"), slog.New(slog.DiscardHandler), func(ev event.Event) error {
		err := w.sources.hook(ev)
		if err != nil {
			w.t.Errorf("a hook event was not recorded: %v", err)
		}
		return err
	}))
	w.checkSteps()
}

// scan has the recorder read what Codex added to its session files.
func (w *world) scan() {
	w.t.Helper()
	if w.e == nil {
		return
	}
	w.must(w.reader.Scan(context.Background(), func(ev event.Event) error {
		err := w.sources.transcript(ev)
		if err != nil {
			w.t.Errorf("an event of a session file was not recorded: %v", err)
		}
		return err
	}))
	w.checkSteps()
}

// notice has the watcher report the changes it has not reported yet.
func (w *world) notice() {
	w.t.Helper()
	if w.e == nil || len(w.unseen) == 0 {
		return
	}
	changed := map[string]time.Time{}
	for name, at := range w.unseen {
		changed[filepath.Join(w.root, name)] = at
	}
	clear(w.unseen)
	w.must(w.e.RecordChangesAt(changed))
}

func (w *world) steps() string {
	w.t.Helper()
	rows, err := w.e.DB.Query("SELECT k.seq,COALESCE(k.tag,''),COALESCE(t.prompt,''),substr(k.manifest_hash,1,6),k.created_at FROM keyframes k LEFT JOIN turns t ON t.id=k.turn_id ORDER BY k.seq")
	w.must(err)
	defer rows.Close()
	var out strings.Builder
	for rows.Next() {
		var seq, at int64
		var tag, prompt, files string
		w.must(rows.Scan(&seq, &tag, &prompt, &files, &at))
		fmt.Fprintf(&out, "%d %s %.30q %s %d\n", seq, tag, prompt, files, at-time.Now().UnixMilli())
	}
	w.must(rows.Err())
	return out.String()
}

// checkSteps compares each new step with the files as they are: it is taken at
// this moment.
func (w *world) checkSteps() {
	w.t.Helper()
	latest := w.lastStep()
	if latest == w.seq {
		return
	}
	w.seq = latest
	w.taken[latest] = maps.Clone(w.files)
	w.wantStep(latest, w.files)
}

func (w *world) lastStep() (latest int64) {
	w.t.Helper()
	w.must(w.e.DB.QueryRow("SELECT MAX(seq) FROM keyframes").Scan(&latest))
	return latest
}

func (w *world) wantStep(step int64, lines map[string][]*fileLine) {
	w.t.Helper()
	files, err := w.e.ManifestAt(step)
	w.must(err)
	unstored := map[string]bool{}
	gone, err := w.e.UnstoredAt(step)
	w.must(err)
	for _, file := range gone {
		unstored[file.Path] = true
	}
	want := map[string]string{}
	for name, text := range lines {
		if !unstored[name] {
			sum := sha256.Sum256([]byte(content(text)))
			want[name] = hex.EncodeToString(sum[:])
		}
	}
	got := map[string]string{}
	for name, entry := range files {
		if !unstored[name] {
			got[name] = string(entry.Hash)
		}
	}
	if !maps.Equal(got, want) {
		w.t.Errorf("step %d does not hold the files of that moment: %v\n%s", step, changed(got, want), w.steps())
	}
}

var (
	milliseconds = regexp.MustCompile(`\b1[0-9]{12}\b`)
	seconds      = regexp.MustCompile(`("(?:started_at|completed_at)":)(1[0-9]{9})\b`)
	timestamps   = regexp.MustCompile(`"timestamp":"([^"]+)"`)
)

// shiftHistory moves the recorded past in one transaction. The schema is
// fixed while the recorder is up, so discover the columns and prepare their
// updates once per open database, not once per simulated tool call.
func (w *world) shiftHistory(d time.Duration) {
	w.t.Helper()
	if w.clock == nil {
		rows, err := w.e.DB.Query(`SELECT m.name,c.name FROM sqlite_master m JOIN pragma_table_info(m.name) c
			WHERE m.type='table' AND c.type='INTEGER' AND (c.name='at' OR c.name LIKE '%\_at' ESCAPE '\' OR (c.name LIKE '%\_ms' ESCAPE '\' AND c.name<>'duration_ms'))`)
		w.must(err)
		var updates []string
		for rows.Next() {
			var table, column string
			w.must(rows.Scan(&table, &column))
			updates = append(updates, fmt.Sprintf("UPDATE %s SET %s=%s-? WHERE %s>1000000000000", table, column, column, column))
		}
		w.must(rows.Err())
		w.must(rows.Close())
		for _, update := range updates {
			stmt, err := w.e.DB.Prepare(update)
			w.must(err)
			w.clock = append(w.clock, stmt)
		}
	}
	tx, err := w.e.DB.Begin()
	w.must(err)
	defer tx.Rollback()
	for _, stmt := range w.clock {
		_, err := tx.Stmt(stmt).Exec(d.Milliseconds())
		w.must(err)
	}
	w.must(tx.Commit())
}

// pass lets time go by. Everything happens at the real time, so it is the
// recorded past that moves away.
func (w *world) pass(d time.Duration) {
	w.t.Helper()
	if w.e == nil {
		w.t.Fatal("time cannot pass while Trace is not running")
	}
	w.notice()
	if !w.behind {
		w.drain()
	}
	w.scan()
	w.shiftHistory(d)
	for _, path := range append(slices.Clone(w.logs), filepath.Join(w.root, ".trace", "codex-offsets.json"), filepath.Join(w.root, ".trace", "spool.jsonl")) {
		b, err := os.ReadFile(path)
		if os.IsNotExist(err) {
			continue
		}
		w.must(err)
		text := milliseconds.ReplaceAllStringFunc(string(b), func(s string) string {
			ms, _ := strconv.ParseInt(s, 10, 64)
			return strconv.FormatInt(ms-d.Milliseconds(), 10)
		})
		text = seconds.ReplaceAllStringFunc(text, func(s string) string {
			m := seconds.FindStringSubmatch(s)
			at, _ := strconv.ParseInt(m[2], 10, 64)
			return m[1] + strconv.FormatInt(at-int64(d/time.Second), 10)
		})
		text = timestamps.ReplaceAllStringFunc(text, func(s string) string {
			at, err := time.Parse(time.RFC3339Nano, timestamps.FindStringSubmatch(s)[1])
			if err != nil {
				return s
			}
			return `"timestamp":"` + at.Add(-d).UTC().Format("2006-01-02T15:04:05.000Z") + `"`
		})
		w.must(os.WriteFile(path, []byte(text), 0600))
	}
	w.openReader()
}

// The files.

func (w *world) lines(n int, from *origin) []*fileLine {
	out := make([]*fileLine, n)
	for i := range out {
		w.n++
		out[i] = &fileLine{fmt.Sprintf("line %d of the text", w.n), from}
	}
	return out
}

func content(lines []*fileLine) string {
	var b strings.Builder
	for _, line := range lines {
		b.WriteString(line.text + "\n")
	}
	return b.String()
}

// put writes a file; nil deletes it.
func (w *world) put(name string, lines []*fileLine) {
	w.t.Helper()
	path := filepath.Join(w.root, name)
	if lines == nil {
		w.must(os.Remove(path))
		delete(w.files, name)
	} else {
		w.must(os.MkdirAll(filepath.Dir(path), 0700))
		w.must(os.WriteFile(path, []byte(content(lines)), 0600))
		w.files[name] = lines
	}
	w.unseen[name] = time.Now()
}

// change edits a file somewhere: it adds lines, replaces some or, now and
// then, only removes some. A file that does not exist is created.
func (w *world) change(name string, from *origin) {
	w.t.Helper()
	old := w.files[name]
	if len(old) == 0 {
		w.put(name, w.lines(3+w.rnd.IntN(5), from))
		return
	}
	at := w.rnd.IntN(len(old) + 1)
	added := w.lines(1+w.rnd.IntN(4), from)
	gone := 0
	if at < len(old) {
		gone = w.rnd.IntN(min(3, len(old)-at) + 1)
	}
	if len(old) > 8 && w.rnd.IntN(6) == 0 {
		added = nil
		at, gone = min(at, len(old)-2), 2
	}
	w.put(name, slices.Concat(old[:at:at], added, old[at+gone:]))
}

func (w *world) newName() string {
	w.n++
	return fmt.Sprintf("%s%d.go", w.one("pkg/new", "added", "lib/part"), w.n)
}

func (w *world) anyFile() string {
	return w.one("main.go", "lib/util.go", "README.md", w.newName())
}

// person saves a file.
func (w *world) person(name, want string) *origin {
	w.t.Helper()
	from := &origin{want}
	w.logf("a person saves %s (%s)", name, want)
	if w.e == nil {
		time.Sleep(20 * time.Millisecond) // the clock of the file system is coarse
	}
	w.change(name, from)
	return from
}

const (
	outside   = "human exact outside"
	unwatched = "unknown uncertain unwatched"
)

func unreported(during ...*madeTurn) string {
	var names []string
	for _, turn := range during {
		names = append(names, "?"+turn.prompt)
	}
	slices.Sort(names)
	return "unknown uncertain unreported " + strings.Join(names, " ")
}

func (m *madeTurn) by(confidence, evidence string) string {
	return fmt.Sprintf("%s %s %s @%s", m.agent, confidence, evidence, m.prompt)
}

// The agents.

// session is a conversation with an agent.
type session struct {
	w     *world
	agent string
	id    string
	turn  *madeTurn
	goal  string // the first thing it was asked for

	claude *agenttest.Claude
	codex  *agenttest.Codex
	cursor *agenttest.Cursor
	// hooks is unset for a Codex whose user has not trusted Trace's hooks, and
	// logged for an agent that writes no session file.
	hooks, logged bool
	lose          map[string]bool // hooks that never arrive
	atOnce        bool            // no time passes before its next call
	twice         bool            // hooks run twice: installed for the user and the project
	calls         int
}

func (w *world) session(agent string) *session {
	w.t.Helper()
	w.n++
	s := &session{w: w, agent: agent, id: fmt.Sprintf("%s-%d", agent, w.n), hooks: true, logged: true, lose: map[string]bool{}}
	log := filepath.Join(w.codex, s.id+".jsonl")
	switch agent {
	case "codex":
		switch w.rnd.IntN(6) {
		case 0, 1:
			s.hooks = false
		case 2:
			s.logged, log = false, ""
		}
		s.codex = &agenttest.Codex{T: w.t, Path: log, CWD: w.root, ID: s.id, Now: time.Now}
	case "cursor":
		s.logged, log = false, ""
		s.cursor = &agenttest.Cursor{T: w.t, CWD: w.root, ID: s.id}
	default:
		log = filepath.Join(filepath.Dir(w.root), s.id+".jsonl")
		s.claude = &agenttest.Claude{T: w.t, Path: log, CWD: w.root, ID: s.id, Now: time.Now}
	}
	if log != "" {
		w.logs = append(w.logs, log)
	}
	w.logf("%s starts (hooks %t, session file %t)", s.id, s.hooks, s.logged)
	if s.codex != nil {
		s.codex.Start()
	}
	s.hook("SessionStart", map[string]any{"source": "startup"})
	return s
}

// complete reports whether Trace learns of all tool calls of the agent.
func (s *session) complete() bool { return s.agent == "claude-code" || s.logged }

// hook runs one of the agent's hooks as Trace's hook command does.
func (s *session) hook(name string, fields map[string]any) {
	s.w.t.Helper()
	if !s.hooks {
		return
	}
	if s.lose[name] {
		s.w.logf("  %s hook is lost", name)
		return
	}
	adapter, ok := adapters.Lookup(s.agent)
	if !ok {
		s.w.t.Fatal(s.agent)
	}
	var body []byte
	switch {
	case s.codex != nil:
		body = s.codex.Hook(name, fields)
	case s.cursor != nil:
		if name, fields = s.cursorHook(name, fields); name == "" {
			return
		}
		body = s.cursor.Hook(name, fields)
	default:
		body = s.claude.Hook(name, fields)
	}
	for range map[bool]int{false: 1, true: 2}[s.twice] {
		events, err := adapters.DecodeHook(adapter, adapters.NewHookCall(s.agent, s.agent, name, true, nil), body, s.w.root)
		s.w.must(err)
		s.w.must(daemon.SendBatch(filepath.Join(s.w.root, ".trace"), events))
	}
	if !s.w.behind {
		s.w.drain()
	}
}

// cursorHook is what Cursor calls a hook, and what it tells it.
func (s *session) cursorHook(name string, fields map[string]any) (string, map[string]any) {
	switch name {
	case "SessionStart":
		return "sessionStart", map[string]any{"is_background_agent": false}
	case "UserPromptSubmit":
		return "beforeSubmitPrompt", map[string]any{"prompt": fields["prompt"], "attachments": []any{}}
	case "PostToolUse":
		input := fields["tool_input"].(map[string]any)
		if path := input["file_path"]; path != nil {
			return "afterFileEdit", map[string]any{"file_path": path, "edits": []any{}}
		}
		return "afterShellExecution", map[string]any{"command": input["command"], "output": "", "duration": fields["duration_ms"], "sandbox": false}
	case "Stop":
		return "stop", map[string]any{"status": "completed", "loop_count": 0}
	case "Interrupt":
		return "stop", map[string]any{"status": "aborted", "loop_count": 0}
	case "SessionEnd":
		return "sessionEnd", map[string]any{"reason": "user_close", "duration_ms": 1, "is_background_agent": false}
	case "SubagentStop":
		return "subagentStop", map[string]any{"subagent_type": "generalPurpose", "status": "completed", "summary": "Helped.", "duration_ms": fields["duration_ms"], "modified_files": []string{}}
	case "Response":
		return "afterAgentResponse", map[string]any{"text": fields["text"]}
	}
	return "", nil
}

// ask begins a turn.
func (s *session) ask(prompt string) *madeTurn {
	s.w.t.Helper()
	if s.w.e != nil {
		s.w.pass(time.Minute)
	}
	if prompt == "" {
		s.w.n++
		prompt = fmt.Sprintf("Do task %d", s.w.n)
	}
	s.turn = &madeTurn{session: s, agent: s.agent, prompt: prompt, tag: engine.TagTurn}
	s.goal = cmp.Or(s.goal, prompt)
	s.w.turns = append(s.w.turns, s.turn)
	s.w.logf("%s is asked: %s", s.id, strings.SplitN(prompt, "\n", 2)[0])
	switch {
	case s.codex != nil:
		s.codex.Begin(prompt)
	case s.cursor != nil:
		s.cursor.Begin()
	default:
		s.claude.User(prompt)
	}
	s.hook("UserPromptSubmit", map[string]any{"prompt": prompt})
	return s.turn
}

// between is the time between two tool calls. Without it, a person's change
// and an agent's could not be told apart.
func (s *session) between() {
	s.w.t.Helper()
	if s.w.e != nil && !s.atOnce {
		s.w.pass(30 * time.Second)
	}
}

// call is one tool call: work is done, and the watcher, the hook and the
// session file report it in any order.
func (s *session) call(tool string, input map[string]any, paths []string, work func()) {
	s.w.t.Helper()
	s.between()
	s.calls++
	id := fmt.Sprintf("%s-call-%d", s.id, s.calls)
	before, from := s.w.unseen, time.Now()
	s.w.unseen = map[string]time.Time{}
	const wrote = 7
	if s.logged {
		s.turn.tokens += wrote
	}
	switch {
	case s.cursor != nil:
		work()
	case s.codex != nil:
		s.codex.Used(100, 10, wrote)
		s.codex.Call(tool, func() {
			work()
			if paths != nil {
				s.codex.Patched(from, paths...)
			} else {
				s.codex.Ran(from, fmt.Sprint(input["command"]))
			}
		})
	default:
		s.claude.Uses(100, wrote)
		returned := s.claude.Call(id, tool, input)
		work()
		returned(false)
	}
	for _, name := range slices.Sorted(maps.Keys(s.w.unseen)) {
		if !slices.Contains(s.turn.files, name) {
			s.turn.files = append(s.turn.files, name)
		}
	}
	maps.Copy(s.w.unseen, before)
	report := []func(){s.w.notice, s.w.scan, func() {
		s.hook("PostToolUse", map[string]any{"tool_name": tool, "tool_use_id": id, "tool_input": input, "duration_ms": time.Since(from).Milliseconds() + 1})
	}}
	s.w.rnd.Shuffle(len(report), func(i, j int) { report[i], report[j] = report[j], report[i] })
	for _, f := range report {
		f()
	}
}

// edit changes files with a tool that names them.
func (s *session) edit(names ...string) *origin {
	s.w.t.Helper()
	from := &origin{s.turn.by("exact", "tool")}
	s.w.logf("  %s edits %v", s.id, names)
	s.editing(names, func() {
		for _, name := range names {
			s.w.change(name, from)
		}
	})
	return from
}

func (s *session) editing(names []string, work func()) {
	s.w.t.Helper()
	if s.codex != nil {
		var patch strings.Builder
		patch.WriteString("*** Begin Patch\n")
		var paths []string
		for _, name := range names {
			patch.WriteString("*** Update File: " + name + "\n")
			paths = append(paths, filepath.Join(s.w.root, name))
		}
		s.call("apply_patch", map[string]any{"command": patch.String() + "*** End Patch"}, paths, work)
		return
	}
	if len(names) != 1 {
		s.w.t.Fatal("this agent edits one file at a time")
	}
	s.call("Edit", map[string]any{"file_path": filepath.Join(s.w.root, names[0])}, names, work)
}

// run changes files with a command, whose effects nobody names.
func (s *session) run(command string, work func()) {
	s.w.t.Helper()
	s.w.logf("  %s runs %s", s.id, command)
	s.call("Bash", map[string]any{"command": command}, nil, work)
}

func (s *session) generate(names ...string) *origin {
	s.w.t.Helper()
	from := &origin{s.turn.by("inferred", "command")}
	s.run("generate "+strings.Join(names, " "), func() {
		for _, name := range names {
			s.w.change(name, from)
		}
	})
	return from
}

func (s *session) say(text string) {
	const wrote = 50
	if s.logged {
		s.turn.tokens += wrote
	}
	switch {
	case s.codex != nil:
		s.codex.Used(1000, 100, wrote)
		s.codex.Say(text)
	case s.cursor != nil:
		s.hook("Response", map[string]any{"text": text})
	default:
		s.claude.Uses(1000, wrote)
		s.claude.Say(text)
	}
}

// done finishes the turn.
func (s *session) done(last string) {
	s.w.t.Helper()
	s.between()
	last = cmp.Or(last, "Done.")
	s.w.logf("  %s has finished", s.id)
	s.say(last)
	stop := func() { s.hook("Stop", map[string]any{"last_assistant_message": last}) }
	if s.codex == nil {
		stop()
		return
	}
	// Codex runs the hook before it writes the end into its session file.
	if s.w.maybe() {
		s.w.scan()
	}
	stop()
	s.codex.End()
	s.w.scan()
}

// cancel is the user pressing Escape.
func (s *session) cancel() {
	s.w.t.Helper()
	s.between()
	s.turn.tag = engine.TagInterrupted
	s.w.logf("  %s is cancelled", s.id)
	switch {
	case s.codex != nil:
		s.codex.Abort()
	case s.claude != nil:
		s.claude.User("[Request interrupted by user]")
	}
	s.hook("Interrupt", nil)
	s.w.scan()
}

// quit closes the agent.
func (s *session) quit() {
	s.w.t.Helper()
	s.w.logf("%s is closed", s.id)
	s.hook("SessionEnd", map[string]any{"reason": "other"})
}

// What Trace recorded.

// checkLines compares what Trace says about every line with who wrote it.
func (w *world) checkLines() {
	w.t.Helper()
	w.notice()
	// Thousands of lines can refer to the same turn. Look it up once per
	// check, and read it again on the next check in case it has changed.
	prompts := map[string]string{}
	promptOf := func(turn string) string {
		prompt, ok := prompts[turn]
		if !ok {
			w.must(w.e.DB.QueryRow("SELECT COALESCE(prompt,'') FROM turns WHERE id=?", turn).Scan(&prompt))
			prompts[turn] = prompt
		}
		return prompt
	}
	for _, name := range slices.Sorted(maps.Keys(w.files)) {
		lines := w.files[name]
		numbers := make([]int, len(lines))
		for i := range numbers {
			numbers[i] = i + 1
		}
		explained, err := attribution.ExplainLines(w.e.DB, w.e.Blobs, w.root, name, content(lines), numbers, false)
		w.must(err)
		wrong := map[string]int{}
		for i, line := range lines {
			o := explained[i][len(explained[i])-1]
			got := fmt.Sprintf("%s %s %s", o.Agent, o.Confidence, o.Evidence)
			if o.TurnID != "" {
				got += " @" + promptOf(o.TurnID)
			}
			var candidates []string
			for _, c := range o.Candidates {
				candidates = append(candidates, "?"+promptOf(c.TurnID))
			}
			slices.Sort(candidates)
			got = strings.TrimSuffix(got+" "+strings.Join(candidates, " "), " ")
			if !slices.Contains(strings.Split(line.from.want, "|"), got) && got+" " != line.from.want {
				wrong[fmt.Sprintf("got  %s\nwant %s", got, line.from.want)]++
			}
		}
		for problem, n := range wrong {
			w.t.Errorf("%s, %d of %d lines:\n%s", name, n, len(lines), problem)
		}
		if len(wrong) > 0 {
			w.history(name)
		}
	}
}

// history logs what was recorded about a file.
func (w *world) history(name string) {
	w.t.Helper()
	rows, err := w.e.DB.Query(`SELECT o.at,o.path,o.kind,o.source,COALESCE(substr(o.before_hash,1,6),'-'),COALESCE(substr(o.after_hash,1,6),'-'),COALESCE(t.prompt,'-'),COALESCE(t.started_at,0),COALESCE(t.ended_at,0)
		FROM ops o LEFT JOIN turns t ON t.id=o.turn_id WHERE o.path=?1 OR COALESCE(o.after_hash,'')='' AND o.before_hash<>'' ORDER BY o.at,o.id`, name)
	w.must(err)
	defer rows.Close()
	var out strings.Builder
	now := time.Now().UnixMilli()
	for rows.Next() {
		var at, from, to int64
		var path, kind, source, before, after, prompt string
		w.must(rows.Scan(&at, &path, &kind, &source, &before, &after, &prompt, &from, &to))
		fmt.Fprintf(&out, "%8d %-16s %-9s %-10s %s>%s %.30q %d..%d\n", at-now, path, kind, source, before, after, prompt, from-now, max(to-now, -now))
	}
	w.must(rows.Err())
	w.t.Logf("recorded about %s:\n%s", name, out.String())
}

// checkTurns compares the recorded turns with those that were taken.
func (w *world) checkTurns() {
	w.t.Helper()
	rows, err := w.e.DB.Query(`SELECT s.agent,COALESCE(t.prompt,''),COALESCE(k.tag,'open'),COALESCE(t.tokens_out,0) FROM turns t JOIN sessions s ON s.id=t.session_id
		LEFT JOIN keyframes k ON k.turn_id=t.id WHERE COALESCE(s.parent_session_id,'')='' ORDER BY t.started_at,t.id`)
	w.must(err)
	defer rows.Close()
	var got, want []string
	for rows.Next() {
		var agent, prompt, tag string
		var tokens int
		w.must(rows.Scan(&agent, &prompt, &tag, &tokens))
		got = append(got, fmt.Sprintf("%s %s, %d tokens: %.60q", agent, tag, tokens, prompt))
	}
	w.must(rows.Err())
	for _, turn := range w.turns {
		tokens := turn.tokens
		if turn.tag == "open" {
			tokens = 0 // counted when it ends
		}
		want = append(want, fmt.Sprintf("%s %s, %d tokens: %.60q", turn.agent, turn.tag, tokens, turn.prompt))
	}
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		w.t.Errorf("recorded turns:\n%s\nreal turns:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// checkSpool makes sure that no event was dropped or refused.
func (w *world) checkSpool() {
	w.t.Helper()
	dir := filepath.Join(w.root, ".trace")
	for _, pattern := range []string{"events-*", "quarantine/*", "test-hook-errors"} {
		found, err := filepath.Glob(filepath.Join(dir, pattern))
		w.must(err)
		for _, path := range found {
			b, _ := os.ReadFile(path)
			w.t.Errorf("%s: %s", filepath.Base(path), strings.TrimSpace(string(b)))
		}
	}
}

// state is everything in and around the repository that a preview could
// change: files, the index, refs, and every row of Trace's database.
func (w *world) state() map[string]string {
	w.t.Helper()
	out := worktreeFiles(w.t, w.root)
	for name, args := range map[string][]string{"refs": {"for-each-ref"}, "staged": {"ls-files", "--stage"}, "worktrees": {"worktree", "list", "--porcelain"}} {
		out["git "+name] = w.git(args...)
	}
	for _, name := range []string{".git/index", ".git/HEAD", ".trace/context.md", ".trace/codex-offsets.json"} {
		b, err := os.ReadFile(filepath.Join(w.root, name))
		out[name] = fmt.Sprint(err == nil, string(b))
	}
	tables, err := w.e.DB.Query("SELECT name FROM sqlite_master WHERE type='table'")
	w.must(err)
	var names []string
	for tables.Next() {
		var name string
		w.must(tables.Scan(&name))
		names = append(names, name)
	}
	w.must(tables.Err())
	w.must(tables.Close())
	for _, name := range names {
		out["table "+name] = w.dump(name)
	}
	return out
}

func (w *world) dump(table string) string {
	w.t.Helper()
	rows, err := w.e.DB.Query("SELECT * FROM " + table)
	if err != nil {
		return "" // the internals of a virtual table
	}
	defer rows.Close()
	columns, err := rows.Columns()
	w.must(err)
	hash := sha256.New()
	n := 0
	for rows.Next() {
		values := make([]any, len(columns))
		for i := range values {
			values[i] = new(any)
		}
		w.must(rows.Scan(values...))
		for _, v := range values {
			fmt.Fprintf(hash, "%v\x00", *v.(*any))
		}
		n++
	}
	w.must(rows.Err())
	return fmt.Sprintf("%d rows %x", n, hash.Sum(nil))
}
