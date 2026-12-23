package engine

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/UseTrace-SI/trace-cli/internal/event"
)

// createEmpty makes an empty file; write takes "" for a removal.
func (r *revertRepo) createEmpty(name string) {
	r.t.Helper()
	if err := os.WriteFile(filepath.Join(r.root, name), nil, 0o644); err != nil {
		r.t.Fatal(err)
	}
}

// age makes every stored object look older than any grace period.
func (r *revertRepo) age() {
	r.t.Helper()
	old := time.Now().Add(-time.Hour)
	if err := filepath.WalkDir(filepath.Join(r.root, ".trace", "objects"), func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		return os.Chtimes(p, old, old)
	}); err != nil {
		r.t.Fatal(err)
	}
}

func (r *revertRepo) collectElsewhere() {
	r.t.Helper()
	other, err := Open(r.root)
	if err != nil {
		r.t.Fatal(err)
	}
	defer other.Close()
	if _, err := other.GCWith(GCOptions{KeepDays: 30, MinBlobAge: 10 * time.Minute}); err != nil {
		r.t.Fatal(err)
	}
}

// A change in which no line differs was not recorded, so a revert left it in
// place and said nothing.
func TestRevertKnowsChangesWithoutALine(t *testing.T) {
	t.Run("past the part that is compared", func(t *testing.T) {
		big := strings.Repeat("0123456789abcdef0123456789abcde\n", 40000)
		r := newRevertRepo(t, map[string]string{"big.csv": big + "last\n", "a.txt": "a\n"})
		turn := r.turn("claude-code", map[string]string{"big.csv": big + "agent\n", "a.txt": "b\n"})
		plan, err := r.e.PreviewRevert(turn, nil)
		if err != nil {
			t.Fatal(err)
		}
		named := false
		for _, c := range plan.Conflicts {
			named = named || c.Path == "big.csv"
		}
		for _, f := range plan.Files {
			named = named || f.Path == "big.csv"
		}
		if !named {
			t.Errorf("the plan does not mention big.csv: %+v", plan)
		}
	})
	t.Run("an empty file", func(t *testing.T) {
		r := newRevertRepo(t, map[string]string{"a.txt": "a\n"})
		r.send("s", event.Event{Kind: event.TurnStart, Prompt: "x"})
		r.createEmpty("__init__.py")
		r.write(map[string]string{"a.txt": "b\n"})
		r.send("s", event.Event{Kind: event.ToolEdit, ToolName: "Write", Paths: []string{filepath.Join(r.root, "__init__.py"), filepath.Join(r.root, "a.txt")}})
		r.send("s", event.Event{Kind: event.TurnEnd})
		var turn string
		if err := r.e.DB.QueryRow("SELECT id FROM turns").Scan(&turn); err != nil {
			t.Fatal(err)
		}
		r.revert(turn)
		if _, err := os.Stat(filepath.Join(r.root, "__init__.py")); !os.IsNotExist(err) {
			t.Errorf("the empty file is still there: %v", err)
		}
		if got := r.read("a.txt"); got != "a\n" {
			t.Errorf("a.txt: %q", got)
		}
	})
	t.Run("only the last newline", func(t *testing.T) {
		r := newRevertRepo(t, map[string]string{"a.txt": "a\nb\n"})
		r.revert(r.turn("claude-code", map[string]string{"a.txt": "a\nb"}))
		if got := r.read("a.txt"); got != "a\nb\n" {
			t.Errorf("a.txt: %q", got)
		}
	})
}

// `trace gc` runs in a process of its own and cannot know what the daemon
// holds, so all of that must be recorded.
func TestCollectionElsewhereKeepsWhatIsInUse(t *testing.T) {
	r := newRevertRepo(t, map[string]string{"a.txt": "a\n"})
	r.createEmpty("new.py")
	r.noticed("new.py")
	r.age()
	r.collectElsewhere()
	turn := r.turn("claude-code", map[string]string{"new.py": "print(1)\n"})
	r.revert(turn)
	if got, err := os.ReadFile(filepath.Join(r.root, "new.py")); err != nil || len(got) != 0 {
		t.Errorf("new.py: %q, %v", got, err)
	}
}

// Content that is gone all the same costs the comparison and not the turn.
func TestMissingFormerContentDoesNotStopCapture(t *testing.T) {
	r := newRevertRepo(t, map[string]string{"a.txt": "a\n", "b.txt": "b\n"})
	hash := string(r.e.current["a.txt"].Hash)
	if err := os.Remove(filepath.Join(r.root, ".trace", "objects", hash[:2], hash[2:])); err != nil {
		t.Fatal(err)
	}
	turn := r.turn("claude-code", map[string]string{"a.txt": "a2\n", "b.txt": "b2\n"})
	r.refused(r.revert(turn), "a.txt", notStored)
	next := r.turn("claude-code", map[string]string{"a.txt": "a3\n"})
	r.revert(next)
	if got := r.read("a.txt"); got != "a2\n" {
		t.Errorf("a.txt: %q", got)
	}
}

func TestStoringAgainRenewsTheGracePeriod(t *testing.T) {
	r := newRevertRepo(t, map[string]string{"a.txt": "a\n"})
	small, large := []byte("x\n"), []byte(strings.Repeat("a long line of text\n", 20000))
	for range 2 {
		for _, content := range [][]byte{small, large} {
			if _, err := r.e.Blobs.PutBytes(content); err != nil {
				t.Fatal(err)
			}
		}
		r.collectElsewhere()
		for _, content := range [][]byte{small, large} {
			h, err := r.e.Blobs.PutBytes(content)
			if err != nil {
				t.Fatal(err)
			}
			if got, err := r.e.blobText(h); err != nil || got != string(content) {
				t.Errorf("%d bytes that were just stored: %v", len(content), err)
			}
		}
		r.age()
	}
}
