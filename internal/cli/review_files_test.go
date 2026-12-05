package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCommittedReviewSelectsFilesOnAnOversizedPatch(t *testing.T) {
	r := newRewriteRepo(t, map[string]string{
		"large.txt":       "old large file\n",
		"config":          "old public file\n",
		"pick[1],part.go": "old literal file\n",
		"pick1,part.go":   "old pattern match\n",
	})
	if err := os.Remove(filepath.Join(r.root, "config")); err != nil {
		t.Fatal(err)
	}
	r.write("config/.env", "PRIVATE_DESCENDANT_MUST_BE_EXCLUDED\n")
	r.write("config/public.txt", "new public child\n")
	r.write("large.txt", strings.Repeat("long source line\n", 8000))
	r.write("pick[1],part.go", "literal selection\n")
	r.write("pick1,part.go", "pattern match must stay out\n")
	r.write("binary.bin", "\x00\xff")
	r.git("add", "-A")
	r.git("add", "-f", "config/.env")
	r.git("commit", "-qm", "large review")
	t.Setenv("GIT_LITERAL_PATHSPECS", "1")

	args := []string{"--rev", "HEAD^...HEAD"}
	out, err := runReview(t, r.root, true, append(append([]string{}, args...), "--no-launch")...)
	if err == nil || !strings.Contains(err.Error(), "--list-files") || out != "" {
		t.Fatalf("oversized review returned a partial patch: %v %s", err, out)
	}
	out, err = runReview(t, r.root, true, append(append([]string{}, args...), "--list-files")...)
	var catalog reviewFileCatalog
	if err != nil || json.Unmarshal([]byte(out), &catalog) != nil || catalog.Revision == nil ||
		len(catalog.Files) != 6 || strings.Contains(out, "config/.env") || strings.Contains(out, "long source line") {
		t.Fatalf("bad changed-file list: %v %s", err, out)
	}
	files := map[string]reviewCatalogFile{}
	for _, file := range catalog.Files {
		files[file.Path] = file
	}
	if files["large.txt"].Added != 8000 || !files["binary.bin"].Binary ||
		files["config"].Removed != 1 || files["config/public.txt"].Added != 1 {
		t.Fatalf("wrong source stats: %+v", files)
	}

	selected := []string{"--rev", "HEAD^...HEAD", "--file-id", files["config"].ID, "--file", "pick[1],part.go"}
	out, err = runReview(t, r.root, true, append(append([]string{}, selected...), "--no-launch")...)
	var plan reviewReport
	if err != nil || json.Unmarshal([]byte(out), &plan) != nil || plan.Scope == nil ||
		plan.Scope.Selected != 2 || plan.Scope.Available != 6 ||
		strings.Join(plan.Scope.Paths, "|") != "config|pick[1],part.go" ||
		plan.Preview == nil || !plan.Preview.DiffParsed || plan.Preview.FileCount != 2 ||
		!strings.Contains(out, "old public file") || !strings.Contains(out, "literal selection") {
		t.Fatalf("bad scoped review: %v %s", err, out)
	}
	for _, forbidden := range []string{"PRIVATE_DESCENDANT", "config/.env", "new public child", "long source line", "pattern match must stay out"} {
		if strings.Contains(out, forbidden) {
			t.Errorf("scoped patch included %q", forbidden)
		}
	}
	installReviewStubs(t, map[string]string{
		"codex.reviewer": `{"findings":[{"file":"pick[1],part.go","start_line":1,"title":"Scoped finding","severity":"low"}]}`,
	})
	markdown, err := runReview(t, r.root, false, append(append([]string{}, selected...), "--agent", "codex", "--format", "markdown")...)
	if err != nil || !strings.Contains(markdown, "Review scope covers 2 of 6") || !strings.Contains(markdown, "Scoped finding") ||
		!strings.Contains(markdown, "\"config\"") {
		t.Fatalf("bad markdown scope: %v %s", err, markdown)
	}
	sarif, err := runReview(t, r.root, false, append(append([]string{}, selected...), "--agent", "codex", "--format", "sarif")...)
	if err != nil || !strings.Contains(sarif, `"traceReviewScope"`) {
		t.Fatalf("bad SARIF scope: %v %s", err, sarif)
	}
	for _, args := range [][]string{
		{"--file", "config/.env"}, {"--file", "pick?.go"}, {"--file-id", files["config"].ID, "--list-files"},
	} {
		flags := append([]string{"--rev", "HEAD^...HEAD", "--no-launch"}, args...)
		if output, err := runReview(t, r.root, true, flags...); err == nil || output != "" {
			t.Errorf("accepted unavailable or conflicting file selection %v: %v %s", args, err, output)
		}
	}
	r.write("pick[1],part.go", "a new committed version of the same file\n")
	r.git("commit", "-qam", "move the head")
	if out, err := runReview(t, r.root, true, "--rev", "HEAD^...HEAD", "--no-launch", "--file-id", files["pick[1],part.go"].ID); err == nil ||
		!strings.Contains(err.Error(), "select again") || out != "" {
		t.Fatalf("accepted a stale file ID for a path that still changed: %v %s", err, out)
	}
}
