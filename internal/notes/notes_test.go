package notes

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/UseTrace-SI/trace-cli/internal/blob"
	"github.com/UseTrace-SI/trace-cli/internal/gitx"
	"github.com/UseTrace-SI/trace-cli/internal/interop"
	"github.com/UseTrace-SI/trace-cli/internal/store"
)

const promptMarker = "PROMPT-MARKER-7f3a"

func git(t *testing.T, root string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", root}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.invalid",
		"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.invalid", "GIT_CONFIG_GLOBAL="+os.DevNull)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %s: %v", args, out, err)
	}
	return strings.TrimSpace(string(out))
}

// fixture records one agent turn that wrote two lines of f.txt plus a
// credential file and an ignored file, and commits all three.
func fixture(t *testing.T) (string, *store.DB, *blob.Store, string) {
	t.Helper()
	for _, kv := range [][2]string{{"GIT_AUTHOR_NAME", "t"}, {"GIT_AUTHOR_EMAIL", "t@example.invalid"},
		{"GIT_COMMITTER_NAME", "t"}, {"GIT_COMMITTER_EMAIL", "t@example.invalid"}, {"GIT_CONFIG_GLOBAL", os.DevNull}} {
		t.Setenv(kv[0], kv[1])
	}
	root := t.TempDir()
	git(t, root, "init", "-q", "-b", "main")
	db, err := store.Open(filepath.Join(root, ".trace", "trace.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	bs, err := blob.Open(filepath.Join(root, ".trace", "objects"))
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]string{"f.txt": "header\nagent one\nagent two\nfooter\n", ".env": "TOKEN=sk-secret\n", "secret/key.txt": "hidden\n"}
	put := func(s string) string {
		h, err := bs.PutBytes([]byte(s))
		if err != nil {
			t.Fatal(err)
		}
		return string(h)
	}
	run := func(q string, args ...any) {
		if _, err := db.Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}
	run("INSERT INTO sessions(id,agent,worktree,started_at) VALUES('s','claude-code',?,1)", root)
	run("INSERT INTO turns(id,session_id,seq,prompt,reasoning,started_at,model) VALUES('t1','s',1,?,?,1,'claude-opus-5-5')",
		promptMarker+" add two lines", "thinking about "+promptMarker)
	run("INSERT INTO ops(id,turn_id,path,kind,before_hash,after_hash,source,at) VALUES('o1','t1','f.txt','modify',?,?,'tool',2)", put("header\nfooter\n"), put(files["f.txt"]))
	for i, p := range []string{".env", "secret/key.txt"} {
		run("INSERT INTO ops(id,turn_id,path,kind,before_hash,after_hash,source,at) VALUES(?,'t1',?,'create',NULL,?,'tool',3)", fmt.Sprintf("x%d", i), p, put(files[p]))
	}
	for p, s := range files {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(root, p)), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, p), []byte(s), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, ".traceignore"), []byte("secret/\n"), 0600); err != nil {
		t.Fatal(err)
	}
	git(t, root, "add", "-f", "f.txt", ".env", "secret/key.txt")
	git(t, root, "commit", "-q", "-m", "work")
	return root, db, bs, git(t, root, "rev-parse", "HEAD")
}

func TestWriteAttachesNoteWithoutPromptsOrExcludedPaths(t *testing.T) {
	root, db, bs, sha := fixture(t)
	if _, ok, err := gitx.ReadNote(root, sha); err != nil || ok {
		t.Fatalf("note before writing: ok=%v err=%v", ok, err)
	}
	res, err := Write(db, bs, root, sha, false, false)
	if err != nil || res.Status != Written {
		t.Fatalf("write: %+v %v", res, err)
	}
	body, ok, err := gitx.ReadNote(root, sha)
	if err != nil || !ok {
		t.Fatalf("read: ok=%v err=%v", ok, err)
	}
	note := string(body)
	for _, want := range []string{`"schema":"trace.notes/v1"`, `"model_id":"anthropic/claude-opus-5-5"`, `"url":"trace://turn/t1"`, `"revision":"` + sha + `"`} {
		if !strings.Contains(note, want) {
			t.Errorf("note lacks %s: %s", want, note)
		}
	}
	for _, leak := range []string{promptMarker, ".env", "sk-secret", "secret/", "hidden", "thinking"} {
		if strings.Contains(note, leak) {
			t.Errorf("note contains %q: %s", leak, note)
		}
	}
	if strings.Count(note, "\n") != 1 || !strings.HasSuffix(note, "\n") {
		t.Errorf("note is not one JSON line: %q", note)
	}
}

func TestWriteKeepsExistingNotesUnlessForced(t *testing.T) {
	root, db, bs, sha := fixture(t)
	if err := gitx.WriteNote(root, sha, []byte("someone else's note\n"), false); err != nil {
		t.Fatal(err)
	}
	res, err := Write(db, bs, root, sha, false, false)
	if err != nil || res.Status != Exists {
		t.Fatalf("write over existing: %+v %v", res, err)
	}
	if body, _, _ := gitx.ReadNote(root, sha); string(body) != "someone else's note\n" {
		t.Fatalf("existing note changed: %q", body)
	}
	res, err = Write(db, bs, root, sha, true, false)
	if err != nil || res.Status != Written {
		t.Fatalf("forced write: %+v %v", res, err)
	}
	if body, _, _ := gitx.ReadNote(root, sha); !strings.Contains(string(body), Schema) {
		t.Fatalf("forced write did not replace the note: %q", body)
	}
}

func TestDryRunWritesNothing(t *testing.T) {
	root, db, bs, sha := fixture(t)
	res, err := Write(db, bs, root, sha, false, true)
	if err != nil || res.Status != WouldWrite || res.Record == nil {
		t.Fatalf("dry run: %+v %v", res, err)
	}
	if _, ok, err := gitx.ReadNote(root, sha); err != nil || ok {
		t.Fatalf("dry run wrote a note: ok=%v err=%v", ok, err)
	}
	if out := git(t, root, "for-each-ref", gitx.NotesRef); out != "" {
		t.Fatalf("dry run created %s: %s", gitx.NotesRef, out)
	}
}

func TestCommitWithoutAgentLinesGetsNoNote(t *testing.T) {
	root, db, bs, _ := fixture(t)
	if err := os.WriteFile(filepath.Join(root, "human.txt"), []byte("typed by hand\n"), 0600); err != nil {
		t.Fatal(err)
	}
	git(t, root, "add", "human.txt")
	git(t, root, "commit", "-q", "-m", "human")
	sha := git(t, root, "rev-parse", "HEAD")
	res, err := Write(db, bs, root, sha, false, false)
	if err != nil || res.Status != NoAgent {
		t.Fatalf("human commit: %+v %v", res, err)
	}
	if _, ok, _ := gitx.ReadNote(root, sha); ok {
		t.Fatal("human commit got a note")
	}
	// With IncludeHuman, human-only commits can be attested with a signed note
	// so repositories with require-signed-notes can pass CI.
	res, err = WriteWithOptions(db, bs, root, sha, WriteOptions{IncludeHuman: true})
	if err != nil || res.Status != Written || res.KeyID == "" {
		t.Fatalf("human commit with IncludeHuman: %+v %v", res, err)
	}
	body, ok, err := gitx.ReadNote(root, sha)
	if err != nil || !ok || !strings.Contains(string(body), `"revision":"`+sha+`"`) {
		t.Fatalf("human note not readable: ok=%v err=%v body=%s", ok, err, body)
	}
}

// With notes-intent on, a note names each turn's one-line intent, redacted,
// and still no prompt beyond it.
func TestWriteAddsIntentsWhenEnabled(t *testing.T) {
	root, db, bs, sha := fixture(t)
	if _, err := db.Exec("UPDATE turns SET prompt=? WHERE id='t1'",
		"Add two lines with key AKIAIOSFODNN7EXAMPLE. "+promptMarker+" stays private."); err != nil {
		t.Fatal(err)
	}
	rec, _, err := Build(db, bs, root, sha)
	if err != nil {
		t.Fatal(err)
	}
	turns := rec.Metadata["dev.usetrace"].(map[string]any)["turns"].(map[string]map[string]any)
	if _, ok := turns["trace://turn/t1"]["intent"]; ok {
		t.Fatalf("intent while off: %v", turns)
	}
	if err := SetIntent(root, true); err != nil {
		t.Fatal(err)
	}
	if !IntentEnabled(root) {
		t.Fatal("not enabled")
	}
	if res, err := Write(db, bs, root, sha, true, false); err != nil || res.Status != Written {
		t.Fatalf("write: %+v %v", res, err)
	}
	body, _, err := gitx.ReadNote(root, sha)
	if err != nil {
		t.Fatal(err)
	}
	hints, err := interop.ParseTraceNote(sha, body)
	if err != nil || len(hints) == 0 {
		t.Fatalf("parse: %v %v", hints, err)
	}
	intent := hints[0].Intent
	if !strings.HasPrefix(intent, "Add two lines with key ⟨redacted:") || !strings.HasSuffix(intent, ".") {
		t.Fatalf("intent %q", intent)
	}
	for _, leak := range []string{"AKIAIOSFODNN7EXAMPLE", promptMarker, "thinking"} {
		if strings.Contains(string(body), leak) {
			t.Errorf("note contains %q: %s", leak, body)
		}
	}
	if err := SetIntent(root, false); err != nil || IntentEnabled(root) {
		t.Fatalf("turning off: %v", err)
	}
}

func TestRefreshRewrittenReplacesCopiedNoteAndRemovesStale(t *testing.T) {
	root, db, bs, oldSHA := fixture(t)
	// Write a signed note for the original commit.
	res, err := Write(db, bs, root, oldSHA, false, false)
	if err != nil || res.Status != Written {
		t.Fatalf("write original: %+v %v", res, err)
	}
	oldBody, ok, err := gitx.ReadNote(root, oldSHA)
	if err != nil || !ok {
		t.Fatalf("read original note: ok=%v err=%v", ok, err)
	}

	// Simulate an amend that keeps the agent lines (newSHA != oldSHA), where
	// Git's notes.rewriteRef copied oldSHA's note verbatim onto newSHA.
	git(t, root, "commit", "-q", "--amend", "-m", "amended message")
	newSHA := git(t, root, "rev-parse", "HEAD")
	if err := gitx.WriteNote(root, newSHA, oldBody, false); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT OR IGNORE INTO commit_rewrites(id,old_sha,new_sha,kind,at) VALUES(?,?,?,'amend',10)", oldSHA+"-"+newSHA, oldSHA, newSHA); err != nil {
		t.Fatal(err)
	}
	if _, err := interop.ParseTraceNote(newSHA, oldBody); err == nil {
		t.Fatal("stale copied note unexpectedly validated for newSHA")
	}
	refRes, err := RefreshRewritten(db, bs, root, newSHA, false)
	if err != nil || refRes.Status != Written {
		t.Fatalf("RefreshRewritten on agent amend: %+v %v", refRes, err)
	}
	refreshedBody, ok, err := gitx.ReadNote(root, newSHA)
	if err != nil || !ok {
		t.Fatalf("reading refreshed note: ok=%v err=%v", ok, err)
	}
	hints, err := interop.ParseTraceNote(newSHA, refreshedBody)
	if err != nil || len(hints) == 0 {
		t.Fatalf("refreshed note invalid for newSHA: err=%v hints=%+v body=%s", err, hints, refreshedBody)
	}

	// Now simulate an amend that replaces the commit with purely human content,
	// where Git copied the old Trace note onto humanSHA: RefreshRewritten must
	// remove the stale Trace note so policy/verify do not see a wrong-commit note.
	if err := os.WriteFile(filepath.Join(root, "f.txt"), []byte("completely human rewrite\n"), 0600); err != nil {
		t.Fatal(err)
	}
	git(t, root, "add", "f.txt")
	git(t, root, "commit", "-q", "--amend", "-m", "human only now")
	humanSHA := git(t, root, "rev-parse", "HEAD")
	if err := gitx.WriteNote(root, humanSHA, refreshedBody, false); err != nil {
		t.Fatal(err)
	}
	refRes, err = RefreshRewritten(db, bs, root, humanSHA, false)
	if err != nil || refRes.Status != NoAgent {
		t.Fatalf("RefreshRewritten on human-only amend: %+v %v", refRes, err)
	}
	if _, exists, err := gitx.ReadNote(root, humanSHA); err != nil || exists {
		t.Fatalf("stale copied Trace note was not removed: exists=%v err=%v", exists, err)
	}

	// Non-Trace notes (not schema trace.notes/v1) are never removed.
	if err := gitx.WriteNote(root, humanSHA, []byte("custom user note\n"), false); err != nil {
		t.Fatal(err)
	}
	if _, err := RefreshRewritten(db, bs, root, humanSHA, false); err != nil {
		t.Fatal(err)
	}
	if body, exists, err := gitx.ReadNote(root, humanSHA); err != nil || !exists || string(body) != "custom user note\n" {
		t.Fatalf("non-Trace note was altered: exists=%v err=%v body=%q", exists, err, body)
	}
}

func TestNoteIncludesUsageAndCostWhenRecorded(t *testing.T) {
	t.Setenv("TRACE_HOME", t.TempDir())
	root, db, bs, sha := fixture(t)
	if _, err := db.Exec(`UPDATE turns SET tokens_in=1500, tokens_out=400, cache_read_tokens=600, cache_write_tokens=100, reasoning_tokens=50, cost_usd=0.0125, pricing_source='catalog'`); err != nil {
		t.Fatal(err)
	}
	res, err := Write(db, bs, root, sha, true, false)
	if err != nil || res.Status != Written {
		t.Fatalf("Write: %+v %v", res, err)
	}
	meta, _ := res.Record.Metadata["dev.usetrace"].(map[string]any)
	agg, _ := meta["usage"].(map[string]any)
	if agg == nil || agg["tokens_in"] != int64(1500) || agg["tokens_out"] != int64(400) || agg["cache_read_tokens"] != int64(600) || agg["cost_usd"] != 0.0125 {
		t.Fatalf("unexpected note aggregate usage: %#v", agg)
	}
	// Ensure signed note still passes signature and interop ParseTraceNote.
	hints, err := interop.ParseTraceNote(sha, res.Body)
	if err != nil || len(hints) == 0 {
		t.Fatalf("ParseTraceNote failed on usage-enriched note: err=%v hints=%+v", err, hints)
	}
}
