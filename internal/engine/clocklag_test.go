package engine

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/UseTrace-SI/trace-cli/internal/attribution"
)

// The clock that dates files can be a few milliseconds behind, so a file that
// an agent writes at once seems older than the prompt.
func TestAFileDatedJustBeforeThePromptIsTheAgents(t *testing.T) {
	root := t.TempDir()
	e, err := Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	start := openTestTurn(t, e, "claude-code").At
	for _, tc := range []struct {
		path, actor string
		before      int64
	}{{"at-once.txt", "claude-code", 3}, {"earlier.txt", "human", 500}} {
		change := preparedFileChange{path: tc.path, baseKind: "add", hunks: []hunk{{}}, at: start - tc.before}
		if err := e.commitChanges(e.current, []preparedFileChange{change}, attribution.SourceWatcher); err != nil {
			t.Fatal(err)
		}
		var actor string
		var at int64
		if err := e.DB.QueryRow("SELECT actor,at FROM ops WHERE path=?", tc.path).Scan(&actor, &at); err != nil {
			t.Fatal(err)
		}
		if actor != tc.actor || (at >= start) != (tc.actor != "human") {
			t.Errorf("%s: by %s, %d ms after the prompt", tc.path, actor, at-start)
		}
	}

	// The same when the scan at the end of the turn finds the file.
	if err := os.WriteFile(filepath.Join(root, "found.txt"), []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	written := e.changedAt("found.txt")
	found := []preparedFileChange{{path: "found.txt", newHash: "x"}}
	if _, during, _ := e.dateChanges(found, written+3, written+100); len(during) != 1 || during[0].at != written+3 || during[0].undated {
		t.Errorf("found at the end: %+v", during)
	}
	if renameSetsChangeTime {
		if earlier, _, _ := e.dateChanges(found, written+500, written+900); len(earlier) != 1 {
			t.Errorf("a file from before the turn: %+v", earlier)
		}
	}
}
