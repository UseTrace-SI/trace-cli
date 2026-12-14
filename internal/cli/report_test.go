package cli

import (
	"encoding/json"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/UseTrace-SI/trace-cli/internal/store"
)

func TestReportCommand(t *testing.T) {
	root, _ := notesRepo(t)
	db, err := store.Open(filepath.Join(root, ".trace", "trace.db"))
	if err != nil {
		t.Fatal(err)
	}
	// notesRepo records its edit at time 2; acceptance reads edits near the commit.
	// Stamp the edit with the commit time rather than the wall clock: on a slow
	// machine the clock may be past the commit's window by the time this runs.
	stamp, err := exec.Command("git", "-C", root, "log", "-1", "--format=%ct").Output()
	if err != nil {
		t.Fatal(err)
	}
	at, err := strconv.ParseInt(strings.TrimSpace(string(stamp)), 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("UPDATE ops SET at=?", at*1000); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	jsonOut := false
	for _, bad := range [][]string{{"--format", "html"}, {"--since", "soon"}, {"--rev", "--all"}, {"--path", "../outside"}} {
		if _, err := runTestCommand(t, reportCommand(&root, &jsonOut), bad...); err == nil {
			t.Errorf("%v: accepted", bad)
		}
	}
	out, err := runTestCommand(t, reportCommand(&root, &jsonOut), "--since", "all")
	if err != nil || !strings.Contains(out, "Committed lines: 2 · AI 1 (50.0%)") || !strings.Contains(out, "By agent: claude-code 1 (100.0%)") {
		t.Fatalf("text: %v\n%s", err, out)
	}
	if strings.Contains(out, "secret plan") {
		t.Fatal("the report showed a prompt")
	}
	out, err = runTestCommand(t, reportCommand(&root, &jsonOut), "--since", "all", "--format", "markdown")
	if err != nil || !strings.Contains(out, "### Trace attribution report") || !strings.Contains(out, "| claude-code | 1 | 100.0% |") {
		t.Fatalf("markdown: %v\n%s", err, out)
	}
	jsonOut = true
	out, err = runTestCommand(t, reportCommand(&root, &jsonOut), "--since", "all")
	if err != nil {
		t.Fatal(err)
	}
	var r struct {
		Lines struct {
			Total, AI, Unknown int
		} `json:"lines"`
		ByModel    []struct{ Name string } `json:"by_model"`
		Acceptance *struct {
			Generated int `json:"generated_lines"`
		} `json:"acceptance"`
	}
	if err := json.Unmarshal([]byte(out), &r); err != nil || r.Lines.Total != 2 || r.Lines.AI != 1 || len(r.ByModel) != 1 ||
		r.ByModel[0].Name != "anthropic/claude-opus-5-5" || r.Acceptance == nil || r.Acceptance.Generated != 1 {
		t.Fatalf("json: %v\n%s", err, out)
	}
}
