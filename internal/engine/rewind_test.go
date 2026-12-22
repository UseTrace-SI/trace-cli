package engine

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/UseTrace-SI/trace-cli/internal/manifest"
	"github.com/UseTrace-SI/trace-cli/internal/repo"
)

// rewindRepo creates a Git repository holding files, opens an engine on it and
// records the baseline as step 0.
func rewindRepo(t *testing.T, files map[string]string) (string, *Engine) {
	t.Helper()
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	root := t.TempDir()
	if out, err := exec.Command("git", "-C", root, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("git init: %s: %v", out, err)
	}
	writeFiles(t, root, files)
	e, err := Open(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { e.Close() })
	if err := e.Baseline(); err != nil {
		t.Fatal(err)
	}
	return root, e
}

func writeFiles(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for name, body := range files {
		p := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
}

// describePath summarizes what is on disk at p, without following symlinks.
func describePath(t *testing.T, p string) string {
	t.Helper()
	info, err := os.Lstat(p)
	if os.IsNotExist(err) {
		return "missing"
	}
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		target, err := os.Readlink(p)
		if err != nil {
			t.Fatal(err)
		}
		return "symlink to " + target
	}
	if info.IsDir() {
		return "directory"
	}
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return "file " + string(b)
}

func keyframeCount(t *testing.T, e *Engine) int {
	t.Helper()
	var n int
	if err := e.DB.QueryRow("SELECT COUNT(*) FROM keyframes").Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// The safety keyframe is a fresh scan, which skips ignored files and anything
// that is not a regular file. Replacing such a path would make the rewind
// impossible to undo (the undo step deletes it), so the rewind is refused.
func TestRewindRefusesToReplaceUncapturedPath(t *testing.T) {
	for _, tc := range []struct {
		name string
		// uncapture leaves notes.txt on disk where the next scan skips it.
		uncapture func(t *testing.T, root string)
	}{
		{".traceignore", func(t *testing.T, root string) {
			writeFiles(t, root, map[string]string{".traceignore": "notes.txt\n", "notes.txt": "hours of new work\n"})
		}},
		{".gitignore", func(t *testing.T, root string) {
			writeFiles(t, root, map[string]string{".gitignore": "notes.txt\n", "notes.txt": "hours of new work\n"})
		}},
		{"symlink", func(t *testing.T, root string) {
			notes := filepath.Join(root, "notes.txt")
			if err := os.Remove(notes); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink("shared/notes.txt", notes); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, e := rewindRepo(t, map[string]string{"notes.txt": "old draft\n", "other.txt": "old other\n"})
			tc.uncapture(t, root)
			writeFiles(t, root, map[string]string{"other.txt": "new other\n"})
			notes := filepath.Join(root, "notes.txt")
			before := describePath(t, notes)
			keyframes := keyframeCount(t, e)
			for _, dryRun := range []bool{true, false} {
				if _, _, err := e.Rewind(0, "", dryRun); err == nil || !strings.Contains(err.Error(), "notes.txt") {
					t.Fatalf("rewind (dry run %t) did not refuse to replace uncaptured notes.txt: %v", dryRun, err)
				}
			}
			if after := describePath(t, notes); after != before {
				t.Fatalf("refused rewind changed notes.txt: %s, want %s", after, before)
			}
			if got := describePath(t, filepath.Join(root, "other.txt")); got != "file new other\n" {
				t.Fatalf("refused rewind changed other.txt: %s", got)
			}
			if n := keyframeCount(t, e); n != keyframes {
				t.Fatalf("refused rewind recorded keyframes: %d, want %d", n, keyframes)
			}
			// Limiting the restore to other paths still works.
			if _, _, err := e.Rewind(0, "other.txt", false); err != nil {
				t.Fatal(err)
			}
			if got := describePath(t, filepath.Join(root, "other.txt")); got != "file old other\n" {
				t.Fatalf("limited rewind did not restore other.txt: %s", got)
			}
			if after := describePath(t, notes); after != before {
				t.Fatalf("limited rewind changed notes.txt: %s, want %s", after, before)
			}
		})
	}
}

// Paths the safety keyframe does contain may still change type or spelling.
func TestRewindReplacesCapturedPaths(t *testing.T) {
	for _, tc := range []struct {
		name   string
		step0  map[string]string
		change func(t *testing.T, root string)
		path   string // checked after the rewind and after its undo
	}{
		{"file to directory", map[string]string{"entry": "old\n"}, func(t *testing.T, root string) {
			if err := os.Remove(filepath.Join(root, "entry")); err != nil {
				t.Fatal(err)
			}
			writeFiles(t, root, map[string]string{"entry/child.txt": "new\n"})
		}, "entry"},
		{"directory to file", map[string]string{"entry/child.txt": "old\n"}, func(t *testing.T, root string) {
			if err := os.RemoveAll(filepath.Join(root, "entry")); err != nil {
				t.Fatal(err)
			}
			writeFiles(t, root, map[string]string{"entry": "new\n"})
		}, "entry"},
		// On case-insensitive file systems (the macOS default) the old
		// spelling of a case-only rename resolves to the captured file; an
		// ignored hard link stands in for that here.
		{"case-only rename", map[string]string{"notes.txt": "old\n"}, func(t *testing.T, root string) {
			if err := os.Rename(filepath.Join(root, "notes.txt"), filepath.Join(root, "Notes.txt")); err != nil {
				t.Fatal(err)
			}
			writeFiles(t, root, map[string]string{".gitignore": "/notes.txt\n", "Notes.txt": "renamed\n"})
			if err := os.Link(filepath.Join(root, "Notes.txt"), filepath.Join(root, "notes.txt")); err != nil {
				t.Skipf("hard links unavailable: %v", err)
			}
		}, "Notes.txt"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, e := rewindRepo(t, tc.step0)
			tc.change(t, root)
			p := filepath.Join(root, tc.path)
			before := describePath(t, p)
			safety, _, err := e.Rewind(0, "", false)
			if err != nil {
				t.Fatal(err)
			}
			if got := describePath(t, p); got == before {
				t.Fatalf("rewind left %s unchanged: %s", tc.path, got)
			}
			if _, _, _, err := e.UndoRewind(safety, false); err != nil {
				t.Fatal(err)
			}
			if got := describePath(t, p); got != before {
				t.Fatalf("undo restored %s as %s, want %s", tc.path, got, before)
			}
		})
	}
}

func TestScopedUndoReopensInterruptedPlanAndRetainsItsTarget(t *testing.T) {
	root, first := rewindRepo(t, map[string]string{"affected-a.txt": "a old", "affected-b.txt": "b old", "notes.txt": "baseline"})
	writeFiles(t, root, map[string]string{"affected-a.txt": "a new", "affected-b.txt": "b new", "notes.txt": "before rewind"})
	if _, err := first.DB.Exec(`CREATE TRIGGER fail_rewind_finish BEFORE INSERT ON keyframes WHEN NEW.tag='rewind'
		BEGIN SELECT RAISE(ABORT, 'interrupted finish'); END`); err != nil {
		t.Fatal(err)
	}
	step, _, err := first.Rewind(0, "affected-*.txt", false)
	if err == nil || step == 0 {
		t.Fatalf("rewind never reached the interrupted finish: step %d, %v", step, err)
	}
	if got := describePath(t, filepath.Join(root, "affected-a.txt")); got != "file a old" {
		t.Fatalf("restore did not run before interruption: %s", got)
	}
	if _, err := first.DB.Exec("DROP TRIGGER fail_rewind_finish"); err != nil {
		t.Fatal(err)
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	// One file is still at the pre-rewind value and a new edit is outside
	// the rewind scope. A reopened process only has the saved plan.
	writeFiles(t, root, map[string]string{"affected-b.txt": "b new", "notes.txt": "during recovery"})
	e, err := Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	if _, err := e.DB.Exec("UPDATE keyframes SET created_at=1 WHERE seq=?", step); err != nil {
		t.Fatal(err)
	}
	if _, err := e.GC(0, false); err != nil {
		t.Fatal(err)
	}
	checkUndo := func(dryRun bool) int64 {
		t.Helper()
		undo, safety, changed, err := e.UndoRewind(0, dryRun)
		if err != nil || undo.Step != step || !undo.Pending || !slices.Equal(changed, []string{"affected-a.txt"}) {
			t.Fatalf("unexpected recovery plan %+v, safety %d, paths %v, error %v", undo, safety, changed, err)
		}
		return safety
	}
	if checkUndo(true) != 0 || describePath(t, filepath.Join(root, "affected-a.txt")) != "file a old" {
		t.Fatal("dry run changed the working tree")
	}
	if checkUndo(false) == 0 {
		t.Fatal("undo did not save a safety step of its own")
	}
	for file, want := range map[string]string{"affected-a.txt": "file a new", "affected-b.txt": "file b new", "notes.txt": "file during recovery"} {
		if got := describePath(t, filepath.Join(root, file)); got != want {
			t.Errorf("%s after scoped undo: %q, want %q", file, got, want)
		}
	}
	var pending int
	if err := e.DB.QueryRow("SELECT COUNT(*) FROM rewind_plans WHERE pending=1").Scan(&pending); err != nil || pending != 0 {
		t.Fatalf("interruption was not settled: %d, %v", pending, err)
	}
}

func TestScopedUndoRefusesOtherGitRefsAndLegacySafetySteps(t *testing.T) {
	root, e := rewindRepo(t, map[string]string{"app.txt": "old"})
	ref, err := e.rewindRef()
	if err != nil {
		t.Fatal(err)
	}
	writeFiles(t, root, map[string]string{"app.txt": "new"})
	step, _, err := e.Rewind(0, "", false)
	if err != nil {
		t.Fatal(err)
	}
	switchRef := func(name string) {
		t.Helper()
		if output, err := exec.Command("git", "-C", root, "symbolic-ref", "HEAD", name).CombinedOutput(); err != nil {
			t.Fatalf("switch ref: %v %s", err, output)
		}
	}
	switchRef("refs/heads/other")
	if _, _, _, err := e.UndoRewind(0, false); err == nil || !strings.Contains(err.Error(), "belongs to Git ref") {
		t.Fatalf("undo after a branch switch: %v", err)
	}
	switchRef(ref)
	if _, err := e.DB.Exec("DELETE FROM rewind_plans"); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := e.UndoRewind(0, false); err == nil || !strings.Contains(err.Error(), "predates scoped undo") {
		t.Fatalf("undo with a legacy safety step: %v", err)
	}
	if got := describePath(t, filepath.Join(root, "app.txt")); got != "file old" {
		t.Fatalf("refused undo changed the working file: %s", got)
	}
	if _, _, err := e.Rewind(step, "", false); err != nil {
		t.Fatalf("explicit restore of a legacy safety step: %v", err)
	}
}

func TestRewindAndGCHonorWorktreeRestoreLock(t *testing.T) {
	root, e := rewindRepo(t, map[string]string{"app.txt": "old"})
	writeFiles(t, root, map[string]string{"app.txt": "new"})
	lock, err := repo.LockRestore(root)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if _, _, err := e.Rewind(0, "", false); err == nil || !strings.Contains(err.Error(), "locking restore") {
		t.Fatalf("rewind ignored a held restore lock: %v", err)
	}
	if _, err := e.GC(0, false); err == nil || !strings.Contains(err.Error(), "locking restore") {
		t.Fatalf("GC ignored a held restore lock: %v", err)
	}
	if got := describePath(t, filepath.Join(root, "app.txt")); got != "file new" {
		t.Fatalf("blocked operations changed the file: %s", got)
	}
	if err := lock.Close(); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.Rewind(0, "", false); err != nil {
		t.Fatalf("rewind after releasing the lock: %v", err)
	}
}

// A keyframe recorded before a path was excluded may still list it. Rewinding
// to that keyframe restores everything else and leaves the excluded file, now
// holding a newer credential, exactly as it is.
func TestRewindLeavesNewlyExcludedPathsAlone(t *testing.T) {
	root, e := rewindRepo(t, map[string]string{"app.txt": "old\n"})
	legacy, err := e.ManifestAt(0)
	if err != nil {
		t.Fatal(err)
	}
	h, err := e.Blobs.PutBytes([]byte("//registry.example/:_authToken=old\n"))
	if err != nil {
		t.Fatal(err)
	}
	legacy[".npmrc"] = manifest.Entry{Hash: h, Mode: 0600}
	saved, err := legacy.Save(e.Blobs)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.DB.Exec("INSERT INTO keyframes(id,seq,manifest_hash,created_at) VALUES('legacy',1,?,1)", saved); err != nil {
		t.Fatal(err)
	}
	writeFiles(t, root, map[string]string{"app.txt": "new\n", ".npmrc": "//registry.example/:_authToken=new\n"})
	_, changed, err := e.Rewind(1, "", false)
	if err != nil {
		t.Fatalf("rewind to a keyframe listing a since-excluded path failed: %v", err)
	}
	for _, rel := range changed {
		if rel == ".npmrc" {
			t.Fatalf("rewind planned to restore excluded .npmrc: %v", changed)
		}
	}
	if got := describePath(t, filepath.Join(root, "app.txt")); got != "file old\n" {
		t.Fatalf("app.txt not restored: %s", got)
	}
	if got := describePath(t, filepath.Join(root, ".npmrc")); got != "file //registry.example/:_authToken=new\n" {
		t.Fatalf("rewind touched excluded .npmrc: %s", got)
	}
	if latest := e.current; latest[".npmrc"] != (manifest.Entry{}) {
		t.Fatal("restored keyframe claims the excluded .npmrc")
	}
}

// After an upgrade adds an exclusion, the next capture must not attribute a
// deletion of the now-excluded file to the active turn.
func TestNewlyExcludedPathIsNotRecordedAsDeleted(t *testing.T) {
	root, e := rewindRepo(t, map[string]string{"app.txt": "old\n"})
	legacy, err := e.ManifestAt(0)
	if err != nil {
		t.Fatal(err)
	}
	h, err := e.Blobs.PutBytes([]byte("//registry.example/:_authToken=old\n"))
	if err != nil {
		t.Fatal(err)
	}
	legacy[".npmrc"] = manifest.Entry{Hash: h, Mode: 0600}
	saved, err := legacy.Save(e.Blobs)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.DB.Exec("INSERT INTO keyframes(id,seq,manifest_hash,created_at) VALUES('legacy',1,?,1)", saved); err != nil {
		t.Fatal(err)
	}
	writeFiles(t, root, map[string]string{".npmrc": "//registry.example/:_authToken=old\n", "app.txt": "new\n"})
	e.Close()
	reopened, err := Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if err := reopened.RecordChanges([]string{"app.txt"}); err != nil {
		t.Fatal(err)
	}
	if _, err := reopened.recordChanges(nil, true, nil); err != nil {
		t.Fatal(err)
	}
	var npmrcOps, appOps int
	if err := reopened.DB.QueryRow("SELECT COUNT(*) FROM ops WHERE path='.npmrc'").Scan(&npmrcOps); err != nil {
		t.Fatal(err)
	}
	if err := reopened.DB.QueryRow("SELECT COUNT(*) FROM ops WHERE path='app.txt'").Scan(&appOps); err != nil {
		t.Fatal(err)
	}
	if npmrcOps != 0 || appOps == 0 {
		t.Fatalf("ops: .npmrc %d (want 0), app.txt %d (want >0)", npmrcOps, appOps)
	}
}

// History recorded on a Mac keeps modes such as 0755, which Windows cannot
// store: the restored file reads back as 0666 and must still count as the
// rewind's own result, while a real edit must not.
func TestUndoRewindIgnoresPermissionsWindowsCannotKeep(t *testing.T) {
	defer func(keeps bool) { keepsPermissions = keeps }(keepsPermissions)
	before := manifest.Manifest{"run.sh": {Hash: "old", Mode: 0755}}
	after := manifest.Manifest{"run.sh": {Hash: "new", Mode: 0644}}
	for _, tc := range []struct {
		name    string
		keeps   bool
		current manifest.Entry
		changed int
		fails   bool
	}{
		{"restored on Windows", false, manifest.Entry{Hash: "new", Mode: 0666}, 1, false},
		{"already undone on Windows", false, manifest.Entry{Hash: "old", Mode: 0666}, 0, false},
		{"edited on Windows", false, manifest.Entry{Hash: "mine", Mode: 0666}, 0, true},
		{"made read-only on Windows", false, manifest.Entry{Hash: "new", Mode: 0444}, 0, true},
		{"deleted on Windows", false, manifest.Entry{}, 0, true},
		{"permissions changed on Unix", true, manifest.Entry{Hash: "new", Mode: 0666}, 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			keepsPermissions = tc.keeps
			current := manifest.Manifest{}
			if tc.current != (manifest.Entry{}) {
				current["run.sh"] = tc.current
			}
			next, changed, err := undoRewindPaths(current, before, after)
			if (err != nil) != tc.fails || len(changed) != tc.changed {
				t.Fatalf("changed = %v, err = %v", changed, err)
			}
			if tc.changed == 1 && next["run.sh"] != before["run.sh"] {
				t.Fatalf("next = %+v", next)
			}
		})
	}
}
