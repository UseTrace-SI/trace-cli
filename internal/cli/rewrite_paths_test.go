package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestRewriteAttributionFollowsBothPathsFromOneCommit(t *testing.T) {
	const firstPath = "alpha café.txt"
	secondPath := fileName(`beta "menu".txt`)
	const mergedPath = "combined.txt"
	const first = "alpha source line from the first path"
	const second = "beta source line from the second path"
	firstText := first + "\nalpha continuation one\nalpha continuation two\nalpha continuation three\n"
	secondText := second + "\nbeta continuation one\nbeta continuation two\nbeta continuation three\n"
	r := newRewriteRepo(t, map[string]string{"README.md": "base\n"})
	r.git("config", "core.quotePath", "true")
	r.agentTurn("record alpha", map[string]string{firstPath: firstText})
	r.agentTurn("record beta", map[string]string{secondPath: secondText})
	r.git("add", "-A")
	r.git("commit", "-qm", "record both source paths")
	source := r.git("rev-parse", "HEAD")
	r.git("switch", "-qc", "left")
	r.git("mv", firstPath, mergedPath)
	r.git("rm", "-q", secondPath)
	r.git("commit", "-qm", "move alpha")
	left := r.git("rev-parse", "HEAD")
	r.git("switch", "-qc", "right", source)
	r.git("mv", secondPath, mergedPath)
	r.git("rm", "-q", firstPath)
	r.git("commit", "-qm", "move beta")
	right := r.git("rev-parse", "HEAD")
	r.write(mergedPath, firstText+secondText)
	r.git("add", mergedPath)
	tree := r.git("write-tree")
	merge := r.git("commit-tree", tree, "-p", left, "-p", right, "-m", "combine the moved files")
	r.git("switch", "--detach", "-q", merge)

	check := func(r *rewriteRepo) {
		t.Helper()
		for i, item := range []struct{ text, prompt string }{
			{first, "record alpha"},
			{second, "record beta"},
		} {
			out := r.why(mergedPath, item.text)
			if out.Agent != "codex" || out.Prompt != item.prompt || out.Confidence != "exact" || out.Commit != source {
				t.Errorf("path %d lost its origin at %s: %+v", i, r.root, out)
			}
		}
		var output bytes.Buffer
		jsonOutput := true
		cmd := blameCommand(&r.root, &jsonOutput)
		cmd.SetArgs([]string{mergedPath})
		cmd.SetOut(&output)
		if err := cmd.Execute(); err != nil {
			t.Fatal(err)
		}
		var blame blameReport
		if err := json.Unmarshal(output.Bytes(), &blame); err != nil || len(blame.Lines) != 8 {
			t.Fatalf("unexpected blame: %v %s", err, &output)
		}
		a, b := blame.Lines[0], blame.Lines[4]
		if a.Agent != "codex" || b.Agent != "codex" || a.Step < 1 || b.Step < 1 || a.Step == b.Step ||
			a.Commit != source || b.Commit != source {
			t.Errorf("blame merged the source paths: alpha %+v beta %+v", a, b)
		}
		for i, item := range blame.Lines {
			want := a.Step
			if i >= 4 {
				want = b.Step
			}
			if item.Agent != "codex" || item.Confidence != "exact" || item.Commit != source || item.Step != want {
				t.Errorf("line %d does not match its original file: %+v", i+1, item)
			}
		}
		for i, line := range []int{1, 5} {
			output.Reset()
			cmd := whyCommand(&r.root, &jsonOutput)
			cmd.SetArgs([]string{"--rev", merge, fmt.Sprintf("%s:%d", mergedPath, line)})
			cmd.SetOut(&output)
			if err := cmd.Execute(); err != nil {
				t.Fatal(err)
			}
			var origins []whyResult
			if err := json.Unmarshal(output.Bytes(), &origins); err != nil || len(origins) != 1 ||
				origins[0].Commit != merge || origins[0].OriginCommit != source ||
				origins[0].Step != []int64{a.Step, b.Step}[i] || origins[0].Step < 1 {
				t.Errorf("committed lookup did not follow the moved path: %v %s", err, &output)
			}
		}
	}
	check(r)
	bundle := filepath.Join(t.TempDir(), "history.tar.gz")
	if err := writeBundle(r.root, bundle); err != nil {
		t.Fatal(err)
	}
	clone := cloneRewriteRepo(t, r)
	if err := readBundle(clone.root, bundle); err != nil {
		t.Fatal(err)
	}
	check(clone)
}

func TestRewriteAttributionStopsAtExcludedSourcePaths(t *testing.T) {
	const originalPath = "old.txt"
	const publicPath = "new.txt"
	const unchangedLine = "a line from an earlier captured turn"
	for _, which := range []string{"checkout", "source commit"} {
		t.Run(which, func(t *testing.T) {
			r := newRewriteRepo(t, map[string]string{"README.md": "base\n"})
			r.agentTurn("stored before policy change", map[string]string{originalPath: unchangedLine + "\nsecond line\nthird line\n"})
			if which == "source commit" {
				r.write(".traceignore", originalPath+"\n")
			}
			r.git("add", "-A")
			r.git("commit", "-qm", "commit original file")
			r.git("mv", originalPath, publicPath)
			if which == "source commit" {
				r.git("rm", "-q", ".traceignore")
			}
			r.git("commit", "-qm", "publish the moved file")
			if which == "checkout" {
				r.write(".traceignore", originalPath+"\n")
			}
			origin := r.why(publicPath, unchangedLine)
			if origin.Agent != "unknown" || origin.Confidence != "uncertain" || origin.Step != 0 || origin.Prompt != "" {
				t.Fatalf("a renamed line inherited an excluded origin: %+v", origin)
			}
		})
	}
}

// fileName returns name without the double quotes Windows does not allow in
// file names. Git still quotes its other characters.
func fileName(name string) string {
	if runtime.GOOS == "windows" {
		return strings.ReplaceAll(name, `"`, "'")
	}
	return name
}
