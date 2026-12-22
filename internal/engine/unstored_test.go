package engine

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/UseTrace-SI/trace-cli/internal/manifest"
)

func unstoredPaths(files []Unstored) []string {
	var paths []string
	for _, file := range files {
		paths = append(paths, file.Path+" "+file.Reason)
	}
	return paths
}

// A file that Trace cannot store must not stop the recording, must not look
// deleted, and nobody may be credited with what it contained meanwhile.
func TestFileTooLargeToStore(t *testing.T) {
	t.Setenv("TRACE_MAX_FILE_BYTES", "64")
	big := strings.Repeat("x", 100) + "\n"
	r := newRevertRepo(t, map[string]string{"a.txt": "a\n", "data": "one\ntwo\n"})
	r.turn("claude-code", map[string]string{"data": "one\ntwo\nthree\n"})
	grew := r.turn("claude-code", map[string]string{"a.txt": "a\nb\n", "data": big, "new": big})
	r.turn("codex", map[string]string{"a.txt": "a\nb\nc\n"})
	shrank := r.turn("claude-code", map[string]string{"data": "one\ntwo\nfour\n"})
	removed := r.turn("claude-code", map[string]string{"new": ""})

	type difference struct{ paths, unstored []string }
	for step, want := range map[int64]difference{
		1: {paths: []string{"data"}},
		2: {paths: []string{"a.txt"}, unstored: []string{"data too_large", "new too_large"}},
		3: {paths: []string{"a.txt"}},
		4: {paths: []string{}, unstored: []string{"data too_large"}},
		5: {paths: []string{"new"}},
	} {
		changes, err := r.e.StepChanges(step)
		if err != nil {
			t.Fatal(err)
		}
		if got := (difference{changes.Paths(), unstoredPaths(changes.Unstored)}); !reflect.DeepEqual(got, want) {
			t.Errorf("step %d: %+v, want %+v", step, got, want)
		}
	}
	if changes, err := r.e.Compare(1, 5); err != nil || !reflect.DeepEqual(changes.Marked(), []ChangedFile{{"M", "a.txt"}, {"M", "data"}}) || len(changes.Unstored) != 0 {
		t.Errorf("steps 1 to 5: %+v %+v %v", changes.Marked(), changes.Unstored, err)
	}
	if got := r.origin("data"); got != "unknown uncertain unrecorded ?change it" {
		t.Errorf("the line written while the file was too large: %s", got)
	}
	if gaps, err := r.e.Gaps(0); err != nil || gaps.Unstored != 2 {
		t.Errorf("gaps = %+v, %v", gaps, err)
	}
	if files, err := r.e.Unstored(); err != nil || len(files) != 0 {
		t.Errorf("nothing is too large any more: %+v, %v", files, err)
	}

	for _, turn := range []string{grew, shrank} {
		r.refused(r.revert(turn), "data", "no copy of the change")
	}
	r.refused(r.revert(removed), "new", "no copy of the change")
	r.revert(grew, "a.txt")

	// At step 2 the file existed, but what was in it is not known.
	safety, changed, err := r.e.Rewind(2, "", false)
	if err != nil || !reflect.DeepEqual(changed, []string{"a.txt"}) {
		t.Fatalf("rewind changed %v: %v", changed, err)
	}
	r.want(map[string]string{"a.txt": "a\nb\n", "data": "one\ntwo\nfour\n"})
	if _, _, _, err := r.e.UndoRewind(safety, false); err != nil {
		t.Fatal(err)
	}
}

func TestFileThatIsAlwaysTooLarge(t *testing.T) {
	t.Setenv("TRACE_MAX_FILE_BYTES", "64")
	big := strings.Repeat("x", 100) + "\n"
	r := newRevertRepo(t, map[string]string{"a.txt": "a\n", "data": big})
	files, err := r.e.Unstored()
	if err != nil || !reflect.DeepEqual(unstoredPaths(files), []string{"data too_large"}) {
		t.Fatalf("after the baseline: %+v, %v", files, err)
	}
	// Changes that nobody can record are noted once per turn, not each time.
	for range 3 {
		r.person(map[string]string{"data": big + big})
	}
	r.send("s", turnStart("work"))
	for range 3 {
		r.person(map[string]string{"data": big + big})
	}
	r.send("s", turnEnd())
	var notes int
	if err := r.e.DB.QueryRow("SELECT COUNT(*) FROM ops WHERE path='data'").Scan(&notes); err != nil || notes != 2 {
		t.Fatalf("%d records, want one from the baseline and one from the turn (%v)", notes, err)
	}
	// Without its content, a restore must keep away from it.
	if err := os.Remove(filepath.Join(r.root, "a.txt")); err != nil {
		t.Fatal(err)
	}
	if _, changed, err := r.e.Rewind(0, "", false); err != nil || !reflect.DeepEqual(changed, []string{"a.txt"}) {
		t.Fatalf("rewind changed %v: %v", changed, err)
	}
	r.want(map[string]string{"a.txt": "a\n", "data": big + big})

	r.write(map[string]string{".traceignore": "data\n"})
	if files, err := r.e.Unstored(); err != nil || len(files) != 0 {
		t.Fatalf("an excluded file is reported as missing: %+v, %v", files, err)
	}
}

func TestUnreadableFile(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root can read every file")
	}
	r := newRevertRepo(t, map[string]string{"a.txt": "a\n", "secret": "one\n"})
	secret := filepath.Join(r.root, "secret")
	if err := os.Chmod(secret, 0); err != nil {
		t.Skip("cannot take the permission away:", err)
	}
	if f, err := os.Open(secret); err == nil {
		f.Close()
		t.Skip("this file system ignores permissions")
	}
	r.noticed("secret")
	r.turn("claude-code", map[string]string{"a.txt": "b\n"})
	if files, err := r.e.Unstored(); err != nil || !reflect.DeepEqual(unstoredPaths(files), []string{"secret " + manifest.Unreadable}) {
		t.Fatalf("%+v, %v", files, err)
	}
	if err := os.Chmod(secret, 0600); err != nil {
		t.Fatal(err)
	}
	r.noticed("secret")
	if files, err := r.e.Unstored(); err != nil || len(files) != 0 {
		t.Fatalf("readable again: %+v, %v", files, err)
	}
	if got := r.origin("secret"); got != "baseline exact " {
		t.Errorf("an unchanged line lost its origin: %q", got)
	}
}
