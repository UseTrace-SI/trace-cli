package cli

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/UseTrace-SI/trace-cli/internal/engine"
	"github.com/UseTrace-SI/trace-cli/internal/event"
	"github.com/UseTrace-SI/trace-cli/internal/gitx"
	"github.com/UseTrace-SI/trace-cli/internal/interop"
)

// notesRepo commits two lines that a recorded claude-code turn wrote.
func notesRepo(t *testing.T) (root, sha string) {
	t.Helper()
	for _, kv := range [][2]string{{"GIT_AUTHOR_NAME", "t"}, {"GIT_AUTHOR_EMAIL", "t@example.invalid"},
		{"GIT_COMMITTER_NAME", "t"}, {"GIT_COMMITTER_EMAIL", "t@example.invalid"}, {"GIT_CONFIG_GLOBAL", os.DevNull}} {
		t.Setenv(kv[0], kv[1])
	}
	root, db, bs := initTestRepoWithTrace(t)
	before, err := bs.PutBytes([]byte("header\n"))
	if err != nil {
		t.Fatal(err)
	}
	after, err := bs.PutBytes([]byte("header\nagent line\n"))
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		"INSERT INTO sessions(id,agent,worktree,started_at) VALUES('s1','claude-code','.',1)",
		"INSERT INTO turns(id,session_id,seq,prompt,started_at,model) VALUES('t1','s1',1,'secret plan',1,'claude-opus-5-5')",
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.Exec("INSERT INTO ops(id,turn_id,session_id,path,kind,before_hash,after_hash,source,at) VALUES('o1','t1','s1','f.txt','modify',?,?,'tool',2)", string(before), string(after)); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "f.txt"), []byte("header\nagent line\n"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"add", "f.txt"}, {"commit", "-q", "-m", "work"}} {
		if out, err := exec.Command("git", append([]string{"-C", root}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %s: %v", args, out, err)
		}
	}
	out, err := exec.Command("git", "-C", root, "rev-parse", "HEAD").Output()
	if err != nil {
		t.Fatal(err)
	}
	return root, strings.TrimSpace(string(out))
}

func TestNotesWriteShowAndConfig(t *testing.T) {
	root, sha := notesRepo(t)
	jsonOut := false

	out, err := runTestCommand(t, notesCommand(&root, &jsonOut), "write", "--dry-run")
	if err != nil || !strings.Contains(out, "would-write") || !strings.Contains(out, `"model_id":"anthropic/claude-opus-5-5"`) {
		t.Fatalf("dry run: %v\n%s", err, out)
	}
	if _, ok, _ := gitx.ReadNote(root, sha); ok {
		t.Fatal("dry run wrote a note")
	}

	if out, err = runTestCommand(t, notesCommand(&root, &jsonOut), "write"); err != nil || !strings.Contains(out, "written") {
		t.Fatalf("write: %v\n%s", err, out)
	}
	if out, err = runTestCommand(t, notesCommand(&root, &jsonOut), "write"); err != nil || !strings.Contains(out, "exists") {
		t.Fatalf("second write: %v\n%s", err, out)
	}
	out, err = runTestCommand(t, notesCommand(&root, &jsonOut), "show")
	if err != nil || !strings.Contains(out, `"schema":"trace.notes/v1"`) || strings.Contains(out, "secret plan") {
		t.Fatalf("show: %v\n%s", err, out)
	}

	jsonOut = true
	out, err = runTestCommand(t, notesCommand(&root, &jsonOut), "write", "--force")
	var report struct {
		Ref     string `json:"ref"`
		Commits []struct {
			Commit, Status string
		} `json:"commits"`
	}
	if err != nil || json.Unmarshal([]byte(out), &report) != nil || report.Ref != gitx.NotesRef ||
		len(report.Commits) != 1 || report.Commits[0].Commit != sha || report.Commits[0].Status != "written" {
		t.Fatalf("json write: %v\n%s", err, out)
	}
	jsonOut = false

	if _, err := runTestCommand(t, configCommand(&root, &jsonOut), "set", "notes", "on"); err != nil || !gitx.NotesEnabled(root) {
		t.Fatalf("config set notes on: %v", err)
	}
	if out, err := runTestCommand(t, configCommand(&root, &jsonOut), "get", "notes"); err != nil || strings.TrimSpace(out) != "notes on" {
		t.Fatalf("config get notes: %v %q", err, out)
	}
	if _, err := runTestCommand(t, undoCommand(&root, &jsonOut)); err != nil || gitx.NotesEnabled(root) {
		t.Fatalf("undo did not turn notes off: %v", err)
	}
	if _, err := runTestCommand(t, configCommand(&root, &jsonOut), "set", "nope", "on"); err == nil {
		t.Fatal("unknown setting accepted")
	}
}

func TestNotesShowWithoutNote(t *testing.T) {
	root, _ := notesRepo(t)
	jsonOut := false
	if out, err := runTestCommand(t, notesCommand(&root, &jsonOut), "show"); err == nil || !strings.Contains(err.Error(), "has no Trace note") {
		t.Fatalf("show without a note: %v\n%s", err, out)
	}
}

func TestBlameAndWhyReadNotesInACloneWithoutHistory(t *testing.T) {
	root, sha := notesRepo(t)
	jsonOut := false
	if _, err := runTestCommand(t, notesCommand(&root, &jsonOut), "write"); err != nil {
		t.Fatal(err)
	}
	git := func(dir string, args ...string) {
		t.Helper()
		if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %s: %v", args, out, err)
		}
	}
	type blameJSON struct {
		Lines []struct {
			Agent      string `json:"agent"`
			Confidence string `json:"confidence"`
			Imported   *struct {
				Source, Commit, Contributor, Tool, Model string
			} `json:"imported"`
		} `json:"lines"`
	}

	// The recording machine keeps answering from its own history.
	jsonOut = true
	out, err := runTestCommand(t, blameCommand(&root, &jsonOut), "f.txt")
	var local blameJSON
	if err != nil || json.Unmarshal([]byte(out), &local) != nil || len(local.Lines) != 2 ||
		local.Lines[1].Agent != "claude-code" || local.Lines[1].Imported != nil {
		t.Fatalf("local blame: %v\n%s", err, out)
	}

	clone := filepath.Join(t.TempDir(), "clone")
	git(filepath.Dir(clone), "clone", "-q", root, clone)
	if _, err := runTestCommand(t, blameCommand(&clone, &jsonOut), "f.txt"); err == nil || !strings.Contains(err.Error(), "fetch Trace notes") {
		t.Fatalf("a clone without notes or history: %v", err)
	}
	git(clone, "fetch", "-q", "origin", gitx.NotesRef+":"+gitx.NotesRef)
	out, err = runTestCommand(t, blameCommand(&clone, &jsonOut), "f.txt")
	var cloned blameJSON
	if err != nil || json.Unmarshal([]byte(out), &cloned) != nil || len(cloned.Lines) != 2 {
		t.Fatalf("clone blame: %v\n%s", err, out)
	}
	if l := cloned.Lines[0]; l.Agent != "unknown" || l.Confidence != "uncertain" || l.Imported != nil {
		t.Fatalf("a line no note covers must be uncertain in a clone: %s", out)
	}
	h := cloned.Lines[1].Imported
	if h == nil || h.Source != "trace-notes" || h.Commit != sha || h.Contributor != "ai" || h.Tool != "claude-code" || h.Model != "anthropic/claude-opus-5-5" {
		t.Fatalf("clone blame did not use the note: %s", out)
	}
	if _, err := os.Stat(filepath.Join(clone, ".trace")); !os.IsNotExist(err) {
		t.Fatalf("reading notes created .trace in the clone: %v", err)
	}
	jsonOut = false
	out, err = runTestCommand(t, whyCommand(&clone, &jsonOut), "f.txt:2")
	if err != nil || !strings.Contains(out, "Imported Trace note (signed by trusted key ed25519:") ||
		!strings.Contains(out, "): ai · claude-code · anthropic/claude-opus-5-5") || strings.Contains(out, "secret plan") {
		t.Fatalf("clone why: %v\n%s", err, out)
	}
	out, err = runTestCommand(t, blameCommand(&clone, &jsonOut), "f.txt")
	if err != nil || !strings.Contains(out, "trace note") {
		t.Fatalf("clone blame text: %v\n%s", err, out)
	}

}

func TestNotesPushSetupAndPlainFetchReachAReviewer(t *testing.T) {
	root, sha := notesRepo(t)
	jsonOut := false
	git := func(dir string, args ...string) string {
		t.Helper()
		out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %s: %v", args, out, err)
		}
		return strings.TrimSpace(string(out))
	}
	dir := t.TempDir()
	bare := filepath.Join(dir, "remote.git")
	git(dir, "init", "-q", "--bare", "-b", "main", bare)
	git(root, "remote", "add", "origin", bare)
	git(root, "push", "-q", "origin", "HEAD:refs/heads/main")
	if _, err := runTestCommand(t, notesCommand(&root, &jsonOut), "write"); err != nil {
		t.Fatal(err)
	}
	out, err := runTestCommand(t, notesCommand(&root, &jsonOut), "push")
	if err != nil || !strings.Contains(out, "pushed refs/notes/trace to origin") {
		t.Fatalf("push: %v\n%s", err, out)
	}

	reviewer := filepath.Join(dir, "reviewer")
	git(dir, "clone", "-q", bare, reviewer)
	out, err = runTestCommand(t, notesCommand(&reviewer, &jsonOut), "setup", "--dry-run")
	if err != nil || !strings.Contains(out, "would add remote.origin.fetch = +refs/notes/trace*:refs/notes/remotes/origin/trace*") {
		t.Fatalf("setup dry run: %v\n%s", err, out)
	}
	if out, err = runTestCommand(t, notesCommand(&reviewer, &jsonOut), "setup"); err != nil || !strings.Contains(out, "added notes.rewriteRef = refs/notes/trace") {
		t.Fatalf("setup: %v\n%s", err, out)
	}
	git(reviewer, "fetch", "-q")
	// Only the fetched copy has the note: show and verify must find it there.
	out, err = runTestCommand(t, notesCommand(&reviewer, &jsonOut), "verify")
	if err != nil || !strings.Contains(out, "from refs/notes/remotes/origin/trace") || strings.Contains(out, " none") {
		t.Fatalf("verify after a plain fetch: %v\n%s", err, out)
	}
	if out, err = runTestCommand(t, notesCommand(&reviewer, &jsonOut), "show"); err != nil || !strings.Contains(out, `"schema":"trace.notes/v1"`) {
		t.Fatalf("show after a plain fetch: %v\n%s", err, out)
	}
	jsonOut = true
	out, err = runTestCommand(t, blameCommand(&reviewer, &jsonOut), "f.txt")
	if err != nil || !strings.Contains(out, `"source":"trace-notes"`) || !strings.Contains(out, sha) {
		t.Fatalf("blame from fetched notes: %v\n%s", err, out)
	}
	out, err = runTestCommand(t, notesCommand(&reviewer, &jsonOut), "fetch")
	if err != nil || !strings.Contains(out, `"status":"created"`) {
		t.Fatalf("notes fetch: %v\n%s", err, out)
	}
	jsonOut = false
	if _, err := runTestCommand(t, uninstallCommand(&reviewer, &jsonOut)); err != nil {
		t.Fatal(err)
	}
	if fetch := git(reviewer, "config", "--get-all", "remote.origin.fetch"); strings.Contains(fetch, "notes") {
		t.Fatalf("uninstall left the notes refspec: %s", fetch)
	}
}

func TestSignedNotesAreTrustedOnlyThroughTraceKeys(t *testing.T) {
	root, sha := notesRepo(t)
	authorHome := os.Getenv("TRACE_HOME")
	jsonOut := false
	if _, err := runTestCommand(t, notesCommand(&root, &jsonOut), "write"); err != nil {
		t.Fatal(err)
	}
	authorLine, err := runTestCommand(t, keysCommand(&jsonOut), "export")
	if err != nil || !strings.HasPrefix(authorLine, "ed25519 ") {
		t.Fatalf("keys export: %v %q", err, authorLine)
	}
	if out, err := runTestCommand(t, notesCommand(&root, &jsonOut), "verify"); err != nil || !strings.Contains(out, " valid ed25519:") {
		t.Fatalf("the author's own note: %v\n%s", err, out)
	}

	git := func(dir string, args ...string) string {
		t.Helper()
		out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %s: %v", args, out, err)
		}
		return strings.TrimSpace(string(out))
	}
	reviewer := filepath.Join(t.TempDir(), "reviewer")
	git(filepath.Dir(reviewer), "clone", "-q", root, reviewer)
	git(reviewer, "fetch", "-q", "origin", gitx.NotesRef+":"+gitx.NotesRef)
	t.Setenv("TRACE_HOME", t.TempDir()) // the reviewer's own install

	blameLine2 := func() string {
		t.Helper()
		out, err := runTestCommand(t, blameCommand(&reviewer, &jsonOut), "f.txt")
		if err != nil {
			t.Fatalf("blame: %v\n%s", err, out)
		}
		return strings.Split(strings.TrimSpace(out), "\n")[1]
	}
	if line := blameLine2(); !strings.Contains(line, "unverified") {
		t.Fatalf("a note from an untrusted key read as verified: %s", line)
	}
	out, err := runTestCommand(t, notesCommand(&reviewer, &jsonOut), "verify")
	if err != nil || !strings.Contains(out, "unknown-key") {
		t.Fatalf("verify with an unknown key: %v\n%s", err, out)
	}
	if _, err := runTestCommand(t, notesCommand(&reviewer, &jsonOut), "verify", "--strict"); err == nil {
		t.Fatal("--strict accepted an untrusted key")
	}

	if err := os.WriteFile(filepath.Join(reviewer, ".trace-keys"), []byte("# author\n"+authorLine), 0600); err != nil {
		t.Fatal(err)
	}
	if line := blameLine2(); !strings.Contains(line, "trace note") {
		t.Fatalf("a note from a listed key was not trusted: %s", line)
	}
	if out, err := runTestCommand(t, notesCommand(&reviewer, &jsonOut), "verify", "--strict"); err != nil || !strings.Contains(out, " valid ") {
		t.Fatalf("strict verify of a trusted note: %v\n%s", err, out)
	}

	// Someone rewrites the note's model but keeps the signature.
	body, _, err := gitx.ReadNote(reviewer, sha)
	if err != nil {
		t.Fatal(err)
	}
	forged := strings.Replace(string(body), "anthropic/claude-opus-5-5", "openai/gpt-5", 1)
	if err := gitx.WriteNote(reviewer, sha, []byte(forged), true); err != nil {
		t.Fatal(err)
	}
	out, err = runTestCommand(t, notesCommand(&reviewer, &jsonOut), "verify")
	if err == nil || !strings.Contains(out, "invalid") {
		t.Fatalf("verify accepted a forged note: %v\n%s", err, out)
	}
	jsonOut = true
	out, err = runTestCommand(t, blameCommand(&reviewer, &jsonOut), "f.txt")
	if err != nil || strings.Contains(out, "gpt-5") || strings.Contains(out, `"source":"trace-notes"`) {
		t.Fatalf("blame used a forged note: %v\n%s", err, out)
	}
	t.Setenv("TRACE_HOME", authorHome)
}

// End-to-end test proving that daemon note refresh keeps signed Trace notes
// accurate across both `git commit --amend` and `git rebase` (even when
// `notes.rewriteRef=refs/notes/trace` copies the old commit's note first), so
// a fresh clone passes `trace notes verify --strict`, `trace policy check`, and
// `trace blame`.
func TestDaemonRefreshesNotesOnAmendAndRebase(t *testing.T) {
	for _, kv := range [][2]string{{"GIT_AUTHOR_NAME", "t"}, {"GIT_AUTHOR_EMAIL", "t@example.invalid"},
		{"GIT_COMMITTER_NAME", "t"}, {"GIT_COMMITTER_EMAIL", "t@example.invalid"},
		{"GIT_CONFIG_GLOBAL", os.DevNull}, {"GIT_CONFIG_NOSYSTEM", "1"}} {
		t.Setenv(kv[0], kv[1])
	}
	t.Setenv("TRACE_HOME", t.TempDir())
	root := t.TempDir()
	git := func(dir string, args ...string) string {
		t.Helper()
		out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %s: %v", args, out, err)
		}
		return strings.TrimSpace(string(out))
	}
	jsonOut := false
	keyLine, err := runTestCommand(t, keysCommand(&jsonOut), "export")
	if err != nil {
		t.Fatal(err)
	}

	git(root, "init", "-q", "-b", "main")
	git(root, "config", "commit.gpgsign", "false")
	git(root, "config", "notes.rewriteRef", gitx.NotesRef)
	if err := os.WriteFile(filepath.Join(root, ".trace-policy"), []byte("require-signed-notes\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".trace-keys"), []byte(keyLine), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "f.txt"), []byte("header\n"), 0600); err != nil {
		t.Fatal(err)
	}
	git(root, "add", ".trace-policy", ".trace-keys", "f.txt")
	git(root, "commit", "-q", "-m", "base")
	base := git(root, "rev-parse", "HEAD")

	if err := os.MkdirAll(filepath.Join(root, ".trace"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := addExclude(root); err != nil {
		t.Fatal(err)
	}
	if err := gitx.EnableNotes(root); err != nil {
		t.Fatal(err)
	}
	e, err := engine.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	if err := e.Baseline(); err != nil {
		t.Fatal(err)
	}
	var logBuf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logBuf, nil))
	processEvent := func(ev event.Event) {
		t.Helper()
		if err := e.Process(ev); err != nil {
			t.Fatalf("e.Process(%s): %v", ev.Kind, err)
		}
		if gitx.NotesEnabled(root) {
			writeDaemonNotes(e, root, ev, logger)
		}
		if logBuf.Len() > 0 {
			t.Fatalf("daemon logged unexpected error on %s: %s", ev.Kind, logBuf.String())
		}
	}

	// 1. Agent writes a line on a feature branch and commits.
	git(root, "checkout", "-q", "-b", "feature")
	processEvent(event.Event{Kind: event.SessionStart, Agent: "claude-code", AgentSessionID: "s1", Worktree: root, At: time.Now().UnixMilli()})
	processEvent(event.Event{Kind: event.TurnStart, Agent: "claude-code", AgentSessionID: "s1", Worktree: root, Prompt: "add agent line", At: time.Now().UnixMilli()})
	if err := os.WriteFile(filepath.Join(root, "f.txt"), []byte("header\nagent line\n"), 0600); err != nil {
		t.Fatal(err)
	}
	processEvent(event.Event{Kind: event.ToolEdit, Agent: "claude-code", AgentSessionID: "s1", Worktree: root, ToolName: "Edit", Paths: []string{filepath.Join(root, "f.txt")}, At: time.Now().UnixMilli()})
	processEvent(event.Event{Kind: event.TurnEnd, Agent: "claude-code", AgentSessionID: "s1", Worktree: root, Model: "claude-opus-5-5", At: time.Now().UnixMilli()})
	git(root, "add", "f.txt")
	git(root, "commit", "-q", "-m", "agent commit")
	orig := git(root, "rev-parse", "HEAD")
	processEvent(event.Event{Kind: event.GitCommit, Agent: "git", Worktree: root, GitSHA: orig, At: time.Now().UnixMilli()})

	// 2. Human adds a line and amends the commit. Git's notes.rewriteRef
	// copies orig's note onto amended, post-commit runs before post-rewrite,
	// and post-rewrite must refresh the note to describe `amended`.
	if err := os.WriteFile(filepath.Join(root, "f.txt"), []byte("header\nagent line\nhuman line\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := e.RecordChanges([]string{filepath.Join(root, "f.txt")}); err != nil {
		t.Fatal(err)
	}
	git(root, "add", "f.txt")
	git(root, "commit", "-q", "--amend", "-m", "agent + human amended")
	amended := git(root, "rev-parse", "HEAD")
	processEvent(event.Event{Kind: event.GitCommit, Agent: "git", Worktree: root, GitSHA: amended, At: time.Now().UnixMilli()})
	processEvent(event.Event{Kind: event.GitRewrite, Agent: "git", Worktree: root, GitAction: "amend",
		GitRewrites: []event.Rewrite{{Old: orig, New: amended}}, At: time.Now().UnixMilli()})

	amendedBody, ok, err := gitx.ReadNote(root, amended)
	if err != nil || !ok {
		t.Fatalf("amended note missing: ok=%v err=%v", ok, err)
	}
	if hints, err := interop.ParseTraceNote(amended, amendedBody); err != nil || len(hints) == 0 {
		t.Fatalf("amended note stale after post-rewrite: err=%v body=%s", err, amendedBody)
	}

	// 3. Advance main with a pure-human commit (attested because .trace-policy
	// has require-signed-notes), then rebase feature onto main (no post-commit
	// fires on rebase — only post-rewrite).
	git(root, "checkout", "-q", "main")
	if err := os.WriteFile(filepath.Join(root, "upstream.txt"), []byte("upstream\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := e.RecordChanges([]string{filepath.Join(root, "upstream.txt")}); err != nil {
		t.Fatal(err)
	}
	git(root, "add", "upstream.txt")
	git(root, "commit", "-q", "-m", "upstream human")
	upstream := git(root, "rev-parse", "HEAD")
	processEvent(event.Event{Kind: event.GitCommit, Agent: "git", Worktree: root, GitSHA: upstream, At: time.Now().UnixMilli()})

	git(root, "checkout", "-q", "feature")
	git(root, "rebase", "-q", "main")
	rebased := git(root, "rev-parse", "HEAD")
	if rebased == amended {
		t.Fatal("rebase did not create a new commit")
	}
	processEvent(event.Event{Kind: event.GitRewrite, Agent: "git", Worktree: root, GitAction: "rebase",
		GitRewrites: []event.Rewrite{{Old: amended, New: rebased}}, At: time.Now().UnixMilli()})

	rebasedBody, ok, err := gitx.ReadNote(root, rebased)
	if err != nil || !ok {
		t.Fatalf("rebased note missing: ok=%v err=%v", ok, err)
	}
	if hints, err := interop.ParseTraceNote(rebased, rebasedBody); err != nil || len(hints) == 0 {
		t.Fatalf("rebased note stale after post-rewrite: err=%v body=%s", err, rebasedBody)
	}

	// 4. Verify in a fresh clone without .trace/ and with a different TRACE_HOME.
	clone := filepath.Join(t.TempDir(), "clone")
	git(filepath.Dir(clone), "clone", "-q", root, clone)
	git(clone, "checkout", "-q", "feature")
	git(clone, "fetch", "-q", "origin", gitx.NotesRef+":"+gitx.NotesRef)
	t.Setenv("TRACE_HOME", t.TempDir())

	if out, err := runTestCommand(t, notesCommand(&clone, &jsonOut), "verify", "--strict", "--rev", base+"..HEAD"); err != nil {
		t.Fatalf("clone strict verify failed after amend+rebase: %v\n%s", err, out)
	}
	if out, err := runTestCommand(t, policyCommand(&clone, &jsonOut), "check", "--rev", base+"..HEAD"); err != nil || !strings.Contains(out, "policy passed") {
		t.Fatalf("clone policy check failed after amend+rebase: %v\n%s", err, out)
	}
	jsonOut = true
	out, err := runTestCommand(t, blameCommand(&clone, &jsonOut), "f.txt")
	var cloned struct {
		Lines []struct {
			Imported *struct {
				Source, Commit, Contributor, Tool, Model, Signature string
			} `json:"imported"`
		} `json:"lines"`
	}
	if err != nil || json.Unmarshal([]byte(out), &cloned) != nil || len(cloned.Lines) != 3 {
		t.Fatalf("clone blame: %v\n%s", err, out)
	}
	if h := cloned.Lines[1].Imported; h == nil || h.Commit != rebased || h.Contributor != "ai" || h.Tool != "claude-code" || h.Signature != "valid" {
		t.Fatalf("rebased AI line wrong in clone: %+v", h)
	}
	if h := cloned.Lines[2].Imported; h == nil || h.Commit != rebased || h.Contributor != "human" || h.Signature != "valid" {
		t.Fatalf("rebased human line wrong in clone: %+v", h)
	}
}
