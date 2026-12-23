package engine

import (
	"crypto/sha256"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/UseTrace-SI/trace-cli/internal/event"
	"github.com/UseTrace-SI/trace-cli/internal/revert"
)

type revertRepo struct {
	t    *testing.T
	root string
	e    *Engine
	at   int64
	n    int
}

func newRevertRepo(t *testing.T, files map[string]string) *revertRepo {
	root, e := rewindRepo(t, files)
	r := &revertRepo{t: t, root: root, e: e, at: time.Now().UnixMilli() - 1_000_000}
	if _, err := e.DB.Exec("UPDATE keyframes SET created_at=?1; UPDATE ops SET at=?1", r.at); err != nil {
		t.Fatal(err)
	}
	r.git("add", "-A")
	r.git("commit", "-q", "-m", "base")
	return r
}

func (r *revertRepo) git(args ...string) string {
	r.t.Helper()
	cmd := exec.Command("git", append([]string{"-C", r.root, "-c", "user.name=t", "-c", "user.email=t@example.invalid"}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		r.t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return string(out)
}

func (r *revertRepo) write(files map[string]string) {
	r.t.Helper()
	for name, body := range files {
		if body == "" {
			if err := os.Remove(filepath.Join(r.root, name)); err != nil {
				r.t.Fatal(err)
			}
			delete(files, name)
		}
	}
	writeFiles(r.t, r.root, files)
}

func (r *revertRepo) read(name string) string {
	b, err := os.ReadFile(filepath.Join(r.root, name))
	if err != nil {
		return ""
	}
	return string(b)
}

// turn records one turn of agent that writes files; "" deletes one.
func (r *revertRepo) turn(agent string, files map[string]string) string {
	r.t.Helper()
	var paths []string
	for name := range files {
		paths = append(paths, filepath.Join(r.root, name))
	}
	return r.turnReporting(agent, files, paths)
}

func (r *revertRepo) turnReporting(agent string, files map[string]string, paths []string) string {
	r.t.Helper()
	if len(paths) == 0 {
		return r.record(agent, files)
	}
	return r.record(agent, files, event.Event{Kind: event.ToolEdit, Paths: paths})
}

// turnRunning records a turn that changes files with a tool that does not name
// them.
func (r *revertRepo) turnRunning(agent string, files map[string]string, tool string) string {
	r.t.Helper()
	return r.record(agent, files, event.Event{Kind: event.ToolEdit, ToolName: tool})
}

func (r *revertRepo) record(agent string, files map[string]string, reports ...event.Event) string {
	r.t.Helper()
	r.n++
	sid := fmt.Sprint(agent, "-", r.n)
	send := func(ev event.Event) {
		r.t.Helper()
		r.at += 5000
		ev.Agent, ev.AgentSessionID, ev.At = agent, sid, r.at
		if err := r.e.Process(ev); err != nil {
			r.t.Fatal(err)
		}
	}
	send(event.Event{Kind: event.TurnStart, Prompt: "change it"})
	r.write(files)
	for _, ev := range reports {
		send(ev)
	}
	send(event.Event{Kind: event.TurnEnd})
	var id string
	if err := r.e.DB.QueryRow("SELECT t.id FROM turns t JOIN sessions s ON s.id=t.session_id WHERE s.agent_sid=?", sid).Scan(&id); err != nil {
		r.t.Fatal(err)
	}
	return id
}

// person records an edit made outside any turn.
func (r *revertRepo) person(files map[string]string) {
	r.t.Helper()
	var changed []string
	for name := range files {
		changed = append(changed, name)
	}
	r.write(files)
	r.noticed(changed...)
}

// noticed reports changed files as the watcher does, five seconds later than
// the step before.
func (r *revertRepo) noticed(files ...string) {
	r.t.Helper()
	r.at += 5000
	changed := map[string]time.Time{}
	for _, name := range files {
		changed[name] = time.UnixMilli(r.at)
	}
	if err := r.e.RecordChangesAt(changed); err != nil {
		r.t.Fatal(err)
	}
}

// tree hashes every file outside .trace and .git, with its permissions, and
// Git's index and HEAD.
func (r *revertRepo) tree() string {
	r.t.Helper()
	h := sha256.New()
	err := filepath.WalkDir(r.root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if d.Name() == ".git" || d.Name() == ".trace" {
				return filepath.SkipDir
			}
			return nil
		}
		b, err := os.ReadFile(p)
		info, _ := d.Info()
		fmt.Fprintf(h, "%s %v %q\n", p, info.Mode(), b)
		return err
	})
	if err != nil {
		r.t.Fatal(err)
	}
	fmt.Fprint(h, r.git("ls-files", "--stage"), r.git("rev-parse", "HEAD"), r.git("symbolic-ref", "HEAD"))
	return fmt.Sprintf("%x", h.Sum(nil))
}

// revert previews, checks that the preview changed nothing, and applies it.
func (r *revertRepo) revert(turn string, files ...string) *RevertPlan {
	r.t.Helper()
	before := r.tree()
	preview, err := r.e.PreviewRevert(turn, files)
	if err != nil {
		r.t.Fatal(err)
	}
	if r.tree() != before {
		r.t.Fatal("the preview changed the working tree, the index or HEAD")
	}
	plan, safety, err := r.e.ApplyRevert(turn, files, preview.ID)
	if len(preview.Conflicts) > 0 {
		if err != ErrRevertConflict || r.tree() != before {
			r.t.Fatalf("applying a plan with conflicts: %v, tree changed %t", err, r.tree() != before)
		}
		return preview
	}
	if err != nil {
		r.t.Fatal(err)
	}
	after := r.tree()
	if safety > 0 {
		if _, _, _, err := r.e.UndoRewind(safety, false); err != nil {
			r.t.Fatal(err)
		}
		if r.tree() != before {
			r.t.Fatal("undo did not bring back the exact files")
		}
		if _, _, _, err := r.e.UndoRewind(0, false); err != nil {
			r.t.Fatal(err)
		}
		if r.tree() != after {
			r.t.Fatal("undoing the undo did not bring back the reversal")
		}
	}
	return plan
}

func (r *revertRepo) want(files map[string]string) {
	r.t.Helper()
	for name, body := range files {
		if got := r.read(name); got != body {
			r.t.Errorf("%s = %q, want %q", name, got, body)
		}
	}
}

func (r *revertRepo) refused(plan *RevertPlan, path, reason string) {
	r.t.Helper()
	if !slices.ContainsFunc(plan.Conflicts, func(c RevertConflict) bool { return c.Path == path && strings.Contains(c.Reason, reason) }) {
		r.t.Fatalf("conflicts = %+v, want %s: %s", plan.Conflicts, path, reason)
	}
}

func numbered(edits map[int]string) string {
	var s strings.Builder
	for i := 1; i <= 20; i++ {
		if line, ok := edits[i]; ok {
			s.WriteString(line)
		} else {
			fmt.Fprintf(&s, "line %d\n", i)
		}
	}
	return s.String()
}

func TestRevertKeepsLaterWork(t *testing.T) {
	r := newRevertRepo(t, map[string]string{"a.txt": numbered(nil), "b.txt": numbered(nil)})
	turn := r.turn("claude-code", map[string]string{"a.txt": numbered(map[int]string{3: "claude\n"}), "b.txt": numbered(map[int]string{3: "claude\n"})})
	r.turn("codex", map[string]string{"a.txt": numbered(map[int]string{3: "claude\n", 9: "codex\n"})})
	r.person(map[string]string{"a.txt": numbered(map[int]string{3: "claude\n", 9: "codex\n", 15: "person\n"})})
	// Staged, unstaged and untracked work that nothing recorded.
	r.write(map[string]string{"staged.txt": "staged\n", "a.txt": numbered(map[int]string{1: "unsaved\n", 3: "claude\n", 9: "codex\n", 15: "person\n"})})
	r.git("add", "staged.txt", "a.txt")
	r.write(map[string]string{"staged.txt": "staged, then edited\n", "untracked.txt": "untracked\n"})
	index := r.git("ls-files", "--stage")

	plan := r.revert(turn, "b.txt")
	if len(plan.Files) != 1 || plan.Files[0].Path != "b.txt" {
		t.Fatalf("files = %+v", plan.Files)
	}
	r.want(map[string]string{"a.txt": numbered(map[int]string{1: "unsaved\n", 3: "claude\n", 9: "codex\n", 15: "person\n"}), "b.txt": numbered(nil)})

	plan = r.revert(turn)
	if len(plan.Files) != 2 || plan.Files[1].Action != RevertNothing || !plan.Files[0].Reported || plan.Files[0].LinesRemoved != 1 || plan.Files[0].LinesRestored != 1 {
		t.Fatalf("files = %+v", plan.Files)
	}
	r.want(map[string]string{
		"a.txt": numbered(map[int]string{1: "unsaved\n", 9: "codex\n", 15: "person\n"}), "b.txt": numbered(nil),
		"staged.txt": "staged, then edited\n", "untracked.txt": "untracked\n",
	})
	if got := r.git("ls-files", "--stage"); got != index {
		t.Fatalf("the index changed:\n%s\n%s", index, got)
	}
}

func TestRevertLatestTurn(t *testing.T) {
	r := newRevertRepo(t, map[string]string{"a.txt": numbered(nil)})
	r.turn("claude-code", map[string]string{"a.txt": numbered(map[int]string{3: "first\n"})})
	r.revert(r.turn("claude-code", map[string]string{"a.txt": numbered(map[int]string{3: "second\n"})}))
	r.want(map[string]string{"a.txt": numbered(map[int]string{3: "first\n"})})
}

func TestRevertRefusesOverlap(t *testing.T) {
	r := newRevertRepo(t, map[string]string{"a.txt": numbered(nil), "b.txt": "b\n"})
	turn := r.turn("claude-code", map[string]string{"a.txt": numbered(map[int]string{3: "claude\n"}), "b.txt": "claude\n"})
	codex := r.turn("codex", map[string]string{"a.txt": numbered(map[int]string{3: "claude and codex\n"})})
	plan := r.revert(turn)
	r.refused(plan, "a.txt", revert.ReasonOverlap)
	c := plan.Conflicts[0]
	if c.Start != 3 || c.End != 3 || len(c.Later) != 1 || c.Later[0] != (RevertEditor{TurnID: codex, Agent: "codex"}) {
		t.Fatalf("conflict = %+v", c)
	}
	r.want(map[string]string{"b.txt": "claude\n"}) // all or nothing
	r.revert(turn, "b.txt")
	r.want(map[string]string{"b.txt": "b\n", "a.txt": numbered(map[int]string{3: "claude and codex\n"})})
}

func TestRevertRepeatedLines(t *testing.T) {
	r := newRevertRepo(t, map[string]string{"a.txt": "start\n"})
	turn := r.turn("claude-code", map[string]string{"a.txt": "start\nretry()\n"})
	r.person(map[string]string{"a.txt": "start\nretry()\nlog()\n"})
	r.person(map[string]string{"a.txt": "start\nretry()\nlog()\nretry()\n"})
	r.revert(turn)
	r.want(map[string]string{"a.txt": "start\nlog()\nretry()\n"}) // the recorded steps tell the two apart

	r = newRevertRepo(t, map[string]string{"a.txt": "start\n"})
	turn = r.turn("claude-code", map[string]string{"a.txt": "start\nretry()\n"})
	r.person(map[string]string{"a.txt": "start\nretry()\nlog()\nretry()\n"})
	r.refused(r.revert(turn), "a.txt", revert.ReasonAmbiguous)
}

func TestRevertCreatedAndDeletedFiles(t *testing.T) {
	r := newRevertRepo(t, map[string]string{"old.txt": numbered(nil), "keep.txt": "keep\n"})
	if runtime.GOOS != "windows" {
		if err := os.Chmod(filepath.Join(r.root, "old.txt"), 0755); err != nil {
			t.Fatal(err)
		}
		r.person(map[string]string{"keep.txt": "keep 2\n"})
		r.noticed("old.txt")
		r.turn("codex", map[string]string{"keep.txt": "keep 3\n"})
	}
	turn := r.turn("claude-code", map[string]string{"dir/new.txt": "new\n", "old.txt": ""})
	plan := r.revert(turn)
	if len(plan.Files) != 2 || plan.Files[0].Action != RevertDelete || plan.Files[1].Action != RevertRestore {
		t.Fatalf("files = %+v", plan.Files)
	}
	r.want(map[string]string{"dir/new.txt": "", "old.txt": numbered(nil)})
	if info, err := os.Stat(filepath.Join(r.root, "old.txt")); err != nil || (runtime.GOOS != "windows" && info.Mode().Perm() != 0755) {
		t.Fatalf("restored mode: %v %v", info, err)
	}

	// Later work in a file the turn created, or in place of one it deleted.
	turn = r.turn("claude-code", map[string]string{"dir/new.txt": "new\n", "old.txt": ""})
	r.person(map[string]string{"dir/new.txt": "new\nperson\n", "old.txt": "different\n"})
	plan = r.revert(turn)
	r.refused(plan, "dir/new.txt", "would be lost")
	r.refused(plan, "old.txt", "created there later")
}

func TestRevertRenamedAndMovedFiles(t *testing.T) {
	r := newRevertRepo(t, map[string]string{"old.go": numbered(nil), "stay.go": numbered(map[int]string{1: "package stay\n"})})
	// The turn renames and edits a file; a person edits it under its new name.
	turn := r.turn("claude-code", map[string]string{"old.go": "", "pkg/new.go": numbered(map[int]string{3: "claude\n"})})
	r.person(map[string]string{"pkg/new.go": numbered(map[int]string{3: "claude\n", 15: "person\n"})})
	plan := r.revert(turn)
	if len(plan.Files) != 1 || plan.Files[0].Action != RevertRename || plan.Files[0].From != "pkg/new.go" {
		t.Fatalf("files = %+v", plan.Files)
	}
	r.want(map[string]string{"old.go": numbered(map[int]string{15: "person\n"}), "pkg/new.go": ""})

	// A person moves the file after the turn, and edits it again.
	turn = r.turn("codex", map[string]string{"stay.go": numbered(map[int]string{1: "package stay\n", 5: "codex\n"})})
	r.person(map[string]string{"stay.go": "", "moved/stay.go": numbered(map[int]string{1: "package stay\n", 5: "codex\n"})})
	r.person(map[string]string{"moved/stay.go": numbered(map[int]string{1: "package moved\n", 5: "codex\n"})})
	plan = r.revert(turn)
	if len(plan.Files) != 1 || plan.Files[0].From != "moved/stay.go" {
		t.Fatalf("files = %+v, conflicts %+v", plan.Files, plan.Conflicts)
	}
	r.want(map[string]string{"stay.go": "", "moved/stay.go": numbered(map[int]string{1: "package moved\n"})})

	// It was deleted: nothing says where its lines went.
	turn = r.turn("codex", map[string]string{"moved/stay.go": numbered(map[int]string{1: "package moved\n", 5: "codex\n"})})
	r.person(map[string]string{"moved/stay.go": ""})
	r.refused(r.revert(turn), "moved/stay.go", "deleted or moved later")
}

func TestRevertBinaryFiles(t *testing.T) {
	r := newRevertRepo(t, map[string]string{"logo.png": "\x00one"})
	turn := r.turn("claude-code", map[string]string{"logo.png": "\x00two"})
	r.revert(turn)
	r.want(map[string]string{"logo.png": "\x00one"})
	r.person(map[string]string{"logo.png": "\x00two"})
	r.person(map[string]string{"logo.png": "\x00three"})
	r.refused(r.revert(turn), "logo.png", "binary")
}

func TestRevertRefusesIncompleteCaptures(t *testing.T) {
	r := newRevertRepo(t, map[string]string{"a.txt": "a\n", ".gitignore": "*.gen\n"})
	r.at += 5000
	if err := r.e.Process(event.Event{Kind: event.TurnStart, Agent: "claude-code", AgentSessionID: "open", Prompt: "x", At: r.at}); err != nil {
		t.Fatal(err)
	}
	var open string
	if err := r.e.DB.QueryRow("SELECT id FROM turns WHERE ended_at IS NULL").Scan(&open); err != nil {
		t.Fatal(err)
	}
	if _, err := r.e.PreviewRevert(open, nil); err == nil || !strings.Contains(err.Error(), "interrupted") {
		t.Fatalf("open turn: %v", err)
	}
	if err := r.e.Process(event.Event{Kind: event.TurnEnd, Agent: "claude-code", AgentSessionID: "open", At: r.at + 1}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.e.PreviewRevert(open, nil); err == nil || !strings.Contains(err.Error(), "changed no files") {
		t.Fatalf("turn without changes: %v", err)
	}
	if _, err := r.e.PreviewRevert("01ARZ3NDEKTSV4RRFFQ69G5FAV", nil); err == nil || !strings.Contains(err.Error(), "not in this checkout") {
		t.Fatalf("unknown turn: %v", err)
	}

	// The agent also edited a file Trace does not capture.
	turn := r.turn("claude-code", map[string]string{"a.txt": "claude\n", "out.gen": "x\n"})
	r.refused(r.revert(turn), "out.gen", "no copy of the change")
	r.revert(turn, "a.txt")
	r.want(map[string]string{"a.txt": "a\n", "out.gen": "x\n"})
	if _, err := r.e.PreviewRevert(turn, []string{"other.txt"}); err == nil || !strings.Contains(err.Error(), "did not change other.txt") {
		t.Fatalf("a file the turn did not touch: %v", err)
	}

	// A file seen changing that the agent never mentioned is said to be so.
	turn = r.turnRunning("claude-code", map[string]string{"a.txt": "from a command\n"}, "Bash")
	if plan := r.revert(turn); len(plan.Files) != 1 || plan.Files[0].Reported {
		t.Fatalf("files = %+v", plan.Files)
	}

	// Nothing the agent did accounts for this change, so it is not taken back.
	turn = r.turnReporting("claude-code", map[string]string{"a.txt": "saved in an editor\n"}, nil)
	if _, err := r.e.PreviewRevert(turn, nil); err == nil || !strings.Contains(err.Error(), "no tool call of the agent accounts for it") {
		t.Fatalf("change by someone else: %v", err)
	}
	if _, err := r.e.PreviewRevert(turn, []string{"a.txt"}); err == nil || !strings.Contains(err.Error(), "no tool call of the agent accounts for it") {
		t.Fatalf("change by someone else, by name: %v", err)
	}

	// The earlier contents were removed from the store.
	turn = r.turn("claude-code", map[string]string{"a.txt": "claude again\n"})
	r.person(map[string]string{"a.txt": "claude again\nperson\n"})
	var hash string
	if err := r.e.DB.QueryRow("SELECT before_hash FROM ops WHERE turn_id=? AND before_hash IS NOT NULL", turn).Scan(&hash); err != nil {
		t.Fatal(err)
	}
	removed := false
	_ = filepath.WalkDir(filepath.Join(r.root, ".trace"), func(p string, d fs.DirEntry, _ error) error {
		if !d.IsDir() && strings.HasSuffix(strings.ReplaceAll(filepath.ToSlash(p), "/", ""), hash) {
			removed = os.Remove(p) == nil
		}
		return nil
	})
	if !removed {
		t.Fatal("did not find the stored object to remove")
	}
	r.refused(r.revert(turn), "a.txt", "no longer stored")
}

func TestRevertRefusesSimultaneousEdits(t *testing.T) {
	r := newRevertRepo(t, map[string]string{"a.txt": numbered(nil), "b.txt": "b\n"})
	// Both agents write a.txt so shortly after each other that the watcher
	// sees one change.
	r.play(prompt(0, "codex", "one"), prompt(100, "claude-code", "two"), saved(500, "b.txt", "b\nclaude\n"), edit(550, "claude-code", "b.txt"),
		edit(1000, "codex", "a.txt"), edit(1040, "claude-code", "a.txt"),
		saved(1100, "a.txt", numbered(map[int]string{3: "claude\n", 9: "codex\n"})), done(9000, "claude-code"), done(9500, "codex"))
	for _, agent := range []string{"codex", "claude-code"} {
		var turn string
		if err := r.e.DB.QueryRow("SELECT t.id FROM turns t JOIN sessions s ON s.id=t.session_id WHERE s.agent=?", agent).Scan(&turn); err != nil {
			t.Fatal(err)
		}
		r.refused(r.revert(turn), "a.txt", "another session")
		if _, err := r.e.PlanRevert(turn, []string{"a.txt"}, nil); err != nil {
			t.Errorf("%s: choosing the file: %v", agent, err)
		}
	}
	var turn string
	if err := r.e.DB.QueryRow("SELECT t.id FROM turns t JOIN sessions s ON s.id=t.session_id WHERE s.agent='claude-code'").Scan(&turn); err != nil {
		t.Fatal(err)
	}
	if _, _, err := r.e.ApplyRevert(turn, []string{"b.txt"}, ""); err != nil { // the other file is certain
		t.Fatal(err)
	}
	r.want(map[string]string{"b.txt": "b\n"})
}

func TestRevertRefusesAStalePreview(t *testing.T) {
	r := newRevertRepo(t, map[string]string{"a.txt": numbered(nil), "b.txt": "b\n"})
	turn := r.turn("claude-code", map[string]string{"a.txt": numbered(map[int]string{3: "claude\n"})})
	stale := func(change func()) {
		t.Helper()
		preview, err := r.e.PreviewRevert(turn, nil)
		if err != nil {
			t.Fatal(err)
		}
		change()
		before := r.tree()
		if _, _, err := r.e.ApplyRevert(turn, nil, preview.ID); err == nil || !strings.Contains(err.Error(), "out of date") {
			t.Fatalf("a stale preview was accepted: %v", err)
		}
		if r.tree() != before {
			t.Fatal("a refused preview changed files")
		}
	}
	stale(func() { r.write(map[string]string{"a.txt": numbered(map[int]string{3: "claude\n", 15: "person\n"})}) })
	stale(func() { r.git("commit", "-q", "-am", "a new commit") })
	stale(func() { r.git("checkout", "-q", "-b", "other") })
	r.revert(turn)
	r.want(map[string]string{"a.txt": numbered(map[int]string{15: "person\n"})})
}

func TestRevertSurvivesRewrittenHistory(t *testing.T) {
	r := newRevertRepo(t, map[string]string{"a.txt": numbered(nil)})
	turn := r.turn("claude-code", map[string]string{"a.txt": numbered(map[int]string{3: "claude\n"})})
	r.git("commit", "-q", "-am", "claude")
	r.person(map[string]string{"a.txt": numbered(map[int]string{3: "claude\n", 15: "person\n"})})
	r.git("commit", "-q", "-am", "person")
	r.git("reset", "-q", "--soft", "HEAD~2")
	r.git("commit", "-q", "-m", "squashed")
	r.git("commit", "-q", "--amend", "-m", "squashed again")
	r.revert(turn)
	r.want(map[string]string{"a.txt": numbered(map[int]string{15: "person\n"})})
}

func TestRevertPutsFilesBackWhenWritingFails(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs directory permissions")
	}
	r := newRevertRepo(t, map[string]string{"a.txt": "a\n", "locked/b.txt": "b\n"})
	turn := r.turn("claude-code", map[string]string{"a.txt": "claude\n", "locked/b.txt": "claude\n"})
	preview, err := r.e.PreviewRevert(turn, nil)
	if err != nil {
		t.Fatal(err)
	}
	before := r.tree()
	locked := filepath.Join(r.root, "locked")
	if err := os.Chmod(locked, 0500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0700) })
	if _, _, err := r.e.ApplyRevert(turn, nil, preview.ID); err == nil || !strings.Contains(err.Error(), "put back") {
		t.Fatalf("err = %v", err)
	}
	if err := os.Chmod(locked, 0700); err != nil {
		t.Fatal(err)
	}
	if r.tree() != before {
		t.Fatal("a failed reversal left files changed")
	}
}
