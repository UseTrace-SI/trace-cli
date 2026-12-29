package interop

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/UseTrace-SI/trace-cli/internal/store"
)

// specNote follows the example in the Git AI Standard v3.0.0.
const specNote = `src/main.rs
  s_c9883b05a2487d::t_9f8e7d6c5b4a32 1-10,15-20
  h_31dce776f88375 11
"dir with space/a.go"
  0123456789abcdef 3
  s_ffffffffffffff::t_9f8e7d6c5b4a32 4
.env
  s_c9883b05a2487d::t_9f8e7d6c5b4a32 1
---
{"schema_version":"authorship/3.0.0","git_ai_version":"1.4.5","base_commit_sha":"7734793b756b3921c88db5375a8c156e9532447b",
"prompts":{"0123456789abcdef":{"agent_id":{"tool":"claude","id":"x","model":"claude-opus"},"total_additions":1,"total_deletions":0,"accepted_lines":1,"overriden_lines":0}},
"humans":{"h_31dce776f88375":{"author":"Developer <dev@example.com>"}},
"sessions":{"s_c9883b05a2487d":{"agent_id":{"tool":"cursor","id":"abc","model":"claude-sonnet-4-5-20250514"},"human_author":"dev@example.com"}}}
`

func TestParseGitAINote(t *testing.T) {
	hints, err := ParseGitAINote("c", []byte(specNote))
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, h := range hints {
		got = append(got, strings.Join([]string{h.Path, h.Contributor, h.Tool, h.Model, h.Session}, "|")+" "+strconv.Itoa(h.StartLine)+"-"+strconv.Itoa(h.EndLine))
	}
	want := []string{
		"src/main.rs|ai|cursor|claude-sonnet-4-5-20250514|s_c9883b05a2487d 1-10",
		"src/main.rs|ai|cursor|claude-sonnet-4-5-20250514|s_c9883b05a2487d 15-20",
		"src/main.rs|human|||h_31dce776f88375 11-11",
		"dir with space/a.go|ai|claude|claude-opus|0123456789abcdef 3-3",
		".env|ai|cursor|claude-sonnet-4-5-20250514|s_c9883b05a2487d 1-1",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("got\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	for _, bad := range []string{"no separator", "a\n---\n{\"schema_version\":\"authorship/2.0.0\"}", "---\nnot json"} {
		if _, err := ParseGitAINote("c", []byte(bad)); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}

func git(t *testing.T, root string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", root}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1", "GIT_AUTHOR_NAME=T",
		"GIT_AUTHOR_EMAIL=t@example.invalid", "GIT_COMMITTER_NAME=T", "GIT_COMMITTER_EMAIL=t@example.invalid")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v: %s", args, err, out)
	}
	return string(out)
}

func TestImportGitAIIsReadOnlyAndIdempotent(t *testing.T) {
	root := t.TempDir()
	git(t, root, "init", "-q", "-b", "main")
	if err := os.WriteFile(filepath.Join(root, "a.go"), []byte("x\n"), 0600); err != nil {
		t.Fatal(err)
	}
	git(t, root, "add", "a.go")
	git(t, root, "commit", "-q", "-m", "one")
	db, err := store.Open(filepath.Join(t.TempDir(), "trace.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if r, err := ImportGitAI(t.Context(), db.DB, root); err != nil || r.Notes != 0 {
		t.Fatalf("without notes: %+v %v", r, err)
	}
	git(t, root, "notes", "--ref=ai", "add", "-m", specNote, "HEAD")
	git(t, root, "notes", "--ref=ai", "add", "-m", specNote, "HEAD~0^{tree}")
	before := git(t, root, "for-each-ref") + git(t, root, "notes", "--ref=ai", "list") + git(t, root, "log", "--all", "--format=%H %B")
	first, err := ImportGitAI(t.Context(), db.DB, root)
	if err != nil {
		t.Fatal(err)
	}
	if first.Notes != 2 || first.Imported != 4 || len(first.Skipped) != 1 || !strings.HasSuffix(first.Skipped[0], "not a local commit") {
		t.Fatalf("first import: %+v", first)
	}
	second, err := ImportGitAI(t.Context(), db.DB, root)
	if err != nil || second.Imported != 0 || second.Existing != 4 {
		t.Fatalf("second import: %+v %v", second, err)
	}
	after := git(t, root, "for-each-ref") + git(t, root, "notes", "--ref=ai", "list") + git(t, root, "log", "--all", "--format=%H %B")
	if before != after {
		t.Fatalf("import changed the repository:\n%s\n%s", before, after)
	}
	head := strings.TrimSpace(git(t, root, "rev-parse", "HEAD"))
	hints, err := HintsFor(db, head, "src/main.rs")
	if err != nil || len(hints) != 3 {
		t.Fatalf("hints: %+v %v", hints, err)
	}
	if excluded, _ := HintsFor(db, head, ".env"); len(excluded) != 0 {
		t.Fatalf("stored excluded path: %+v", excluded)
	}
}

func TestSourceHintsReadReleasedDatabase(t *testing.T) {
	file := filepath.Join(t.TempDir(), "trace.db")
	db, err := store.Open(file)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`ALTER TABLE imported_attributions DROP COLUMN evidence;
		DELETE FROM schema_version WHERE version>31;
		INSERT INTO imported_attributions(source,commit_sha,path,start_line,end_line,contributor,tool,imported_at,signature)
		VALUES('git-ai','h','a.go',1,1,'ai','codex',1,'unsigned')`); err != nil {
		t.Fatal(err)
	}
	reader, err := store.OpenReadOnly(file)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	got, err := HintsFor(reader, "h", "a.go")
	if err != nil || len(got) != 1 || got[0].Tool != "codex" || got[0].Evidence != "" || got[0].Signature != "unsigned" {
		t.Fatalf("legacy hints = %+v, %v", got, err)
	}
	if _, err := db.Exec("INSERT INTO schema_version VALUES(33)"); err != nil {
		t.Fatal(err)
	}
	if _, err := HintsFor(reader, "h", "a.go"); err == nil {
		t.Fatal("ignored a missing evidence column on a current database")
	}
}

func TestImportGitAIReconcilesCorrectedAndRemovedNotes(t *testing.T) {
	root := t.TempDir()
	git(t, root, "init", "-q", "-b", "main")
	commit := func(message string) string {
		git(t, root, "commit", "-q", "--allow-empty", "-m", message)
		return strings.TrimSpace(git(t, root, "rev-parse", "HEAD"))
	}
	first, second := commit("first"), commit("second")
	db, err := store.Open(filepath.Join(t.TempDir(), "trace.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	refresh := func() Report {
		t.Helper()
		report, err := ImportGitAI(t.Context(), db.DB, root)
		if err != nil {
			t.Fatal(err)
		}
		return report
	}
	git(t, root, "notes", "--ref=ai", "add", "-m", specNote, first)
	git(t, root, "notes", "--ref=ai", "add", "-m", specNote, second)
	if report := refresh(); report.Imported != 8 || report.Notes != 2 {
		t.Fatalf("initial snapshot: %+v", report)
	}
	corrected := strings.ReplaceAll(specNote, "1-10,15-20", "1-10")
	corrected = strings.ReplaceAll(corrected, "claude-sonnet-4-5-20250514", "gpt-5")
	git(t, root, "notes", "--ref=ai", "add", "-f", "-m", corrected, first)
	git(t, root, "notes", "--ref=ai", "remove", second)
	if report := refresh(); report.Imported != 1 || report.Existing != 2 || report.Removed != 5 {
		t.Fatalf("corrected snapshot: %+v", report)
	}
	if report := refresh(); report.Imported != 0 || report.Existing != 3 || report.Removed != 0 {
		t.Fatalf("second refresh: %+v", report)
	}
	if hints, err := HintsFor(db, first, "src/main.rs"); err != nil || len(hints) != 2 || hints[0].Model != "gpt-5" || hints[0].EndLine != 10 {
		t.Fatalf("corrected hints: %+v %v", hints, err)
	}
	if hints, err := HintsFor(db, second, "src/main.rs"); err != nil || len(hints) != 0 {
		t.Fatalf("deleted note hints: %+v %v", hints, err)
	}
	if _, err := db.Exec(`CREATE TRIGGER reject_fixture BEFORE INSERT ON imported_attributions WHEN NEW.model = 'reject-model'
		BEGIN SELECT RAISE(ABORT, 'fixture cannot store note'); END`); err != nil {
		t.Fatal(err)
	}
	rejected := strings.ReplaceAll(corrected, "gpt-5", "reject-model")
	rejected = strings.ReplaceAll(rejected, "  h_31dce776f88375 11\n", "")
	git(t, root, "notes", "--ref=ai", "add", "-f", "-m", rejected, first)
	if _, err := ImportGitAI(t.Context(), db.DB, root); err == nil {
		t.Fatal("wanted failed snapshot replacement")
	}
	if hints, err := HintsFor(db, first, "src/main.rs"); err != nil || len(hints) != 2 || hints[0].Model != "gpt-5" || hints[1].Contributor != "human" {
		t.Fatalf("failed refresh erased hints: %+v %v", hints, err)
	}
	git(t, root, "update-ref", "-d", "refs/notes/ai")
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := ImportGitAI(canceled, db.DB, root); err == nil {
		t.Fatal("wanted canceled snapshot replacement")
	}
	if report := refresh(); report.Notes != 0 || report.Removed != 3 {
		t.Fatalf("missing notes ref: %+v", report)
	}
}

func TestGitAINoteSnapshotHandlesFanout(t *testing.T) {
	root := t.TempDir()
	git(t, root, "init", "-q", "-b", "main")
	git(t, root, "commit", "-q", "--allow-empty", "-m", "annotated commit")
	target := strings.TrimSpace(git(t, root, "rev-parse", "HEAD"))
	git(t, root, "switch", "--orphan", "notes-tree")
	if err := os.Mkdir(filepath.Join(root, target[:2]), 0700); err != nil {
		t.Fatal(err)
	}
	notePath := filepath.Join(target[:2], target[2:])
	if err := os.WriteFile(filepath.Join(root, notePath), []byte(specNote), 0600); err != nil {
		t.Fatal(err)
	}
	git(t, root, "add", notePath)
	git(t, root, "commit", "-qm", "fanout note")
	tip := strings.TrimSpace(git(t, root, "rev-parse", "HEAD"))
	git(t, root, "update-ref", GitAINotesRef, tip)
	fields := strings.Fields(git(t, root, "notes", "--ref=ai", "list"))
	if len(fields) != 2 || fields[1] != target {
		t.Fatalf("expected Git to read the fan-out note: %v", fields)
	}
	notes, err := snapshotNotes(t.Context(), root, tip)
	if err != nil || len(notes) != 1 || notes[0] != (gitAINote{target: target, blob: fields[0]}) {
		t.Fatalf("import reads different notes than git notes list: %+v %v", notes, err)
	}
}

func TestImportGitAIRejectsMovedRefBeforePublishing(t *testing.T) {
	if runtime.GOOS == "windows" {
		// The shim is a shell script named git; Windows looks up git.exe and
		// never runs it. The guard under test is platform-independent Go.
		t.Skip("needs a shell-script git shim")
	}
	root := t.TempDir()
	git(t, root, "init", "-q", "-b", "main")
	git(t, root, "commit", "-q", "--allow-empty", "-m", "annotated commit")
	target := strings.TrimSpace(git(t, root, "rev-parse", "HEAD"))
	git(t, root, "notes", "--ref=ai", "add", "-m", specNote, target)
	db, err := store.Open(filepath.Join(t.TempDir(), "trace.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := ImportGitAI(t.Context(), db.DB, root); err != nil {
		t.Fatal(err)
	}
	git(t, root, "notes", "--ref=ai", "add", "-f", "-m", strings.ReplaceAll(specNote, "claude-sonnet-4-5-20250514", "gpt-5"), target)
	gitBinary, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	shim := t.TempDir()
	if err := os.WriteFile(filepath.Join(shim, "git"), []byte(`#!/bin/sh
if [ "$4" = for-each-ref ]; then
  if [ -f "$TRACE_NOTE_REF_MARKER" ]; then
    "$TRACE_NOTE_REAL_GIT" -C "$2" update-ref -d refs/notes/ai || exit
  else
    : > "$TRACE_NOTE_REF_MARKER"
  fi
fi
exec "$TRACE_NOTE_REAL_GIT" "$@"
`), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TRACE_NOTE_REAL_GIT", gitBinary)
	t.Setenv("TRACE_NOTE_REF_MARKER", filepath.Join(shim, "ref-read"))
	t.Setenv("PATH", shim+string(os.PathListSeparator)+os.Getenv("PATH"))
	if _, err := ImportGitAI(t.Context(), db.DB, root); err == nil || !strings.Contains(err.Error(), "notes changed") {
		t.Fatalf("import published data from a moved notes ref: %v", err)
	}
	if hints, err := HintsFor(db, target, "src/main.rs"); err != nil || len(hints) != 3 || hints[0].Model != "claude-sonnet-4-5-20250514" {
		t.Fatalf("moving the ref changed the prior snapshot: %+v %v", hints, err)
	}
}

func TestParseGitAINoteCaps(t *testing.T) {
	var b strings.Builder
	b.WriteString("a.go\n  h_31dce776f88375 ")
	for i := 1; i <= MaxHintsPerPath+10; i++ {
		if i > 1 {
			b.WriteString(",")
		}
		b.WriteString(strconv.Itoa(i))
	}
	b.WriteString("\n---\n{\"schema_version\":\"authorship/3.0.0\",\"base_commit_sha\":\"x\",\"prompts\":{},\"humans\":{\"h_31dce776f88375\":{\"author\":\"x\"}}}\n")
	hints, err := ParseGitAINote("c", []byte(b.String()))
	if err != nil || len(hints) != MaxHintsPerPath {
		t.Fatalf("hints %d %v", len(hints), err)
	}
}
