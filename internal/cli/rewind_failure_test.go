package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/UseTrace-SI/trace-cli/internal/engine"
	"github.com/spf13/cobra"
)

// A rewind that fails after its safety keyframe is saved must leave the tree
// alone and still name the step that undoes it, in text and --json output.
func TestRewindFailureNamesUndoStep(t *testing.T) {
	for _, tc := range []struct {
		name    string
		command func(*string, *bool) *cobra.Command
		args    []string
		json    bool
	}{
		{"rewind", rewindCommand, []string{"0"}, false},
		{"rewind json", rewindCommand, []string{"0"}, true},
		{"resume", resumeCommand, []string{"0", "--no-launch"}, false},
		{"resume json", resumeCommand, []string{"0", "--no-launch"}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := competitiveRepo(t)
			for name, body := range map[string]string{"a.txt": "a1\n", "b.txt": "b1\n"} {
				if err := os.WriteFile(filepath.Join(root, name), []byte(body), 0600); err != nil {
					t.Fatal(err)
				}
			}
			e, err := engine.Open(root)
			if err != nil {
				t.Fatal(err)
			}
			if err := e.Baseline(); err != nil {
				t.Fatal(err)
			}
			base, err := e.ManifestAt(0)
			if err != nil {
				t.Fatal(err)
			}
			if err := e.Close(); err != nil {
				t.Fatal(err)
			}
			h := string(base["b.txt"].Hash) // lost, as after an interrupted GC
			if err := os.Remove(filepath.Join(root, ".trace", "objects", h[:2], h[2:])); err != nil {
				t.Fatal(err)
			}
			files := map[string]string{"b.txt": "b2\n", "new-work.txt": "unsaved idea\n"}
			for name, body := range files {
				if err := os.WriteFile(filepath.Join(root, name), []byte(body), 0600); err != nil {
					t.Fatal(err)
				}
			}
			jsonOutput := tc.json
			cmd := tc.command(&root, &jsonOutput)
			cmd.SilenceUsage = true // as under the trace root command
			var out bytes.Buffer
			cmd.SetOut(&out)
			cmd.SetErr(&bytes.Buffer{})
			cmd.SetArgs(tc.args)
			err = cmd.Execute()
			if err == nil {
				t.Fatal("rewind succeeded without its object")
			}
			e, openErr := engine.Open(root)
			if openErr != nil {
				t.Fatal(openErr)
			}
			var safety int64
			scanErr := e.DB.QueryRow("SELECT seq FROM keyframes WHERE tag='pre-rewind'").Scan(&safety)
			e.Close()
			if scanErr != nil {
				t.Fatalf("no safety keyframe: %v", scanErr)
			}
			undo := fmt.Sprintf("trace rewind %d", safety)
			if !strings.Contains(err.Error(), undo) {
				t.Errorf("error does not name the undo step %q: %v", undo, err)
			}
			if tc.json {
				var result struct {
					SafetyStep int64  `json:"safety_step"`
					Error      string `json:"error"`
				}
				if decodeErr := json.Unmarshal(out.Bytes(), &result); decodeErr != nil || result.SafetyStep != safety || result.Error == "" {
					t.Errorf("--json output lacks the safety step %d and error: %q, %v", safety, out.String(), decodeErr)
				}
			}
			for name, body := range files {
				if b, readErr := os.ReadFile(filepath.Join(root, name)); readErr != nil || string(b) != body {
					t.Errorf("failed rewind changed %s: %q, %v", name, b, readErr)
				}
			}
		})
	}
}

func TestRewindUndoPreservesUnrelatedEditsAndRefusesConflicts(t *testing.T) {
	root := competitiveRepo(t)
	write := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, name), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	check := func(name, want string) {
		t.Helper()
		if got, err := os.ReadFile(filepath.Join(root, name)); err != nil || string(got) != want {
			t.Fatalf("%s: %q, %v, want %q", name, got, err, want)
		}
	}
	write("app.txt", "baseline")
	write("notes.txt", "baseline notes")
	e, err := engine.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.Baseline(); err != nil {
		t.Fatal(err)
	}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	write("app.txt", "work before rewind")
	run := func(args ...string) (rewindResult, error) {
		t.Helper()
		jsonOutput := true
		cmd := rewindCommand(&root, &jsonOutput)
		cmd.SilenceUsage, cmd.SilenceErrors = true, true
		var stdout bytes.Buffer
		cmd.SetOut(&stdout)
		cmd.SetArgs(args)
		if err := cmd.Execute(); err != nil {
			return rewindResult{}, err
		}
		var result rewindResult
		if err := json.Unmarshal(stdout.Bytes(), &result); err != nil {
			t.Fatalf("invalid rewind output: %v\n%s", err, stdout.String())
		}
		return result, nil
	}
	before := objectCount(t, root)
	plan, err := run("0", "--files", "app.txt", "--dry-run")
	if got := objectCount(t, root); got != before {
		t.Fatalf("rewind preview stored drafts: %d objects before, %d after", before, got)
	}
	if err != nil || len(plan.Plan) != 64 || plan.Repo == "" {
		t.Fatalf("rewind preview: %+v, %v", plan, err)
	}
	write("app.txt", "same path changed after preview")
	if _, err := run("0", "--files", "app.txt", "--expect-plan="+plan.Plan); err == nil || !strings.Contains(err.Error(), "preview is stale") {
		t.Fatalf("changed input accepted the earlier preview: %v", err)
	}
	check("app.txt", "same path changed after preview")
	write("app.txt", "work before rewind")
	rewound, err := run("0", "--files", "app.txt", "--expect-plan="+plan.Plan)
	if err != nil || rewound.Safety == 0 {
		t.Fatalf("rewind: %+v, %v", rewound, err)
	}
	write("notes.txt", "edited later")
	write("added.txt", "new file")
	before = objectCount(t, root)
	preview, err := run("--undo", "--dry-run")
	if got := objectCount(t, root); got != before {
		t.Fatalf("undo preview stored drafts: %d objects before, %d after", before, got)
	}
	if err != nil || preview.Step != rewound.Safety || !preview.Undo || preview.Interrupted || preview.Safety != 0 || len(preview.Plan) != 64 || !slices.Equal(preview.Changed, []string{"app.txt"}) {
		t.Fatalf("undo preview: %+v, %v", preview, err)
	}
	check("app.txt", "baseline")
	write("app.txt", "further edit")
	if _, err := run("--undo"); err == nil || !strings.Contains(err.Error(), "app.txt") {
		t.Fatalf("overlapping edit was accepted: %v", err)
	}
	check("app.txt", "further edit")
	write("app.txt", "work before rewind")
	if _, err := run("--undo", "--expect-plan="+preview.Plan); err == nil || !strings.Contains(err.Error(), "preview is stale") {
		t.Fatalf("a path already restored after preview accepted an outdated plan: %v", err)
	}
	write("app.txt", "baseline")
	write("notes.txt", "edited again after preview")
	undone, err := run("--undo", fmt.Sprint(rewound.Safety), "--expect-plan="+preview.Plan)
	if err != nil || undone.Safety == 0 || undone.Step != rewound.Safety || !slices.Equal(undone.Changed, []string{"app.txt"}) {
		t.Fatalf("undo: %+v, %v", undone, err)
	}
	check("app.txt", "work before rewind")
	check("notes.txt", "edited again after preview")
	check("added.txt", "new file")
}

type rewindResult struct {
	Step        int64    `json:"step"`
	Safety      int64    `json:"safety_step"`
	Changed     []string `json:"changed"`
	Undo        bool     `json:"undo"`
	Interrupted bool     `json:"interrupted"`
	Plan        string   `json:"plan_id"`
	Repo        string   `json:"repo"`
}
