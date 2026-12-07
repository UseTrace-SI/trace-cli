package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/UseTrace-SI/trace-cli/internal/redact"
	"github.com/UseTrace-SI/trace-cli/internal/review"
)

func TestReviewRevisionUsesPRMergeBaseAndCommittedHead(t *testing.T) {
	r := newRewriteRepo(t, map[string]string{
		"app.go": baseGo, ".traceignore": "private.txt\n", "REVIEW.md": "Check backward compatibility.\n",
	})
	base := r.git("rev-parse", "HEAD")
	r.git("checkout", "-q", "-b", "topic")
	r.agentTurn("add the topic function", map[string]string{"app.go": baseGo + "\nfunc Topic() {}\n"})
	r.write(".env", "excluded-secret\n")
	r.write("private.txt", "excluded-private\n")
	r.git("add", "--", "app.go", ".env", "private.txt")
	r.git("commit", "-q", "-m", "topic")
	head := r.git("rev-parse", "HEAD")
	r.git("checkout", "-q", "main")
	r.write("base-only.txt", "main-only change\n")
	r.git("add", "base-only.txt")
	r.git("commit", "-q", "-m", "main moved")
	tip := r.git("rev-parse", "HEAD")
	r.write("app.go", "dirty checkout\n")
	r.write("REVIEW.md", "working-tree rules must stay out\n")

	out, err := runReview(t, r.root, true, "--rev", "main...topic", "--no-launch", "--with-provenance", "--rules", "REVIEW.md")
	if err != nil {
		t.Fatal(err)
	}
	var plan reviewReport
	if err := json.Unmarshal([]byte(out), &plan); err != nil {
		t.Fatal(err)
	}
	if plan.Revision == nil || *plan.Revision != (reviewRevision{Base: base, Head: head}) || len(plan.Results) != 1 {
		t.Fatalf("unexpected revision or results: %+v", plan)
	}
	if plan.Criteria == nil || !equalCriteria(plan.Criteria, reviewCriteriaSource{Path: "REVIEW.md", Commit: base}) {
		t.Fatalf("incorrect criteria source: %+v", plan.Criteria)
	}
	prompt := plan.Results[0].Prompt
	if plan.Preview == nil || plan.Preview.Version != 1 || !plan.Preview.DiffParsed || plan.Preview.FileCount != 1 ||
		len(plan.Preview.Files) != 1 || plan.Preview.Files[0].Path != "app.go" || plan.Preview.Files[0].Stats == nil ||
		plan.Preview.Files[0].Stats.Added != 2 || plan.Preview.Files[0].Stats.Removed != 0 || len(plan.Preview.Sections) != 3 {
		t.Fatalf("incorrect review preview metadata: %+v", plan.Preview)
	}
	for i, kind := range []string{"criteria", "provenance", "diff"} {
		section := plan.Preview.Sections[i]
		start := strings.Index(prompt, section.Text)
		if section.Kind != kind || section.Text == "" || start < 0 || section.Line != 1+strings.Count(prompt[:start], "\n") {
			t.Fatalf("preview section does not match the planned prompt: %+v", section)
		}
	}
	for _, want := range []string{"+func Topic() {}", "add the topic function", "by codex", "committed revisions", "Check backward compatibility."} {
		if !strings.Contains(prompt, want) {
			t.Errorf("wanted %q in %s", want, prompt)
		}
	}
	for _, excluded := range []string{"dirty checkout", "working-tree rules must stay out", "base-only.txt", ".env", "private.txt", "excluded-secret", "excluded-private"} {
		if strings.Contains(prompt, excluded) {
			t.Errorf("unexpected %q in %s", excluded, prompt)
		}
	}
	out, err = runReview(t, r.root, true, "--rev", "main..topic", "--no-launch")
	if err != nil || !strings.Contains(out, tip) || !strings.Contains(out, "base-only.txt") {
		t.Fatalf("two-dot comparison did not use both tips: %v\n%s", err, out)
	}
	installReviewStubs(t, map[string]string{
		"codex.reviewer": `{"findings":[{"file":"app.go","start_line":7,"end_line":99,"title":"Committed line","severity":"low"}]}`,
	})
	out, err = runReview(t, r.root, false, "--agent", "codex", "--rev", "main...topic", "--format", "markdown")
	if err != nil || !strings.Contains(out, "app.go:7") || strings.Contains(out, "app.go:1") {
		t.Fatalf("findings did not use committed line numbers: %v\n%s", err, out)
	}
	out, err = runReview(t, r.root, true, "--agent", "codex", "--rev", "main...topic", "--structured", "--rules", "REVIEW.md")
	var report reviewReport
	if err != nil || json.Unmarshal([]byte(out), &report) != nil || report.Preview != nil || report.Findings == nil ||
		len(*report.Findings) != 1 || (*report.Findings)[0].StartLine != 7 {
		t.Fatalf("structured review lost the committed line: %v\n%s", err, out)
	}
	if report.Criteria == nil || !equalCriteria(report.Criteria, *plan.Criteria) {
		t.Fatalf("structured review lost the criteria source: %+v", report.Criteria)
	}
	for _, args := range [][]string{
		{"--rev", "HEAD"}, {"--rev", "..HEAD"}, {"--rev", "--help..HEAD"},
		{"--rev", "main...topic", "--staged"}, {"--rev", "HEAD..HEAD"},
	} {
		if _, err := runReview(t, r.root, false, append(args, "--no-launch")...); err == nil {
			t.Errorf("review accepted %v", args)
		}
	}
	if r.git("rev-parse", "HEAD") != tip || r.read("app.go") != "dirty checkout\n" {
		t.Fatal("review changed the current checkout")
	}
}

func TestReviewPreviewBoundsFileMetadataAndPreservesParseUncertainty(t *testing.T) {
	files := make([]review.FileDiff, maxReviewPreviewFiles+1)
	for i := range files {
		files[i].Path = "file-" + strconv.Itoa(i)
	}
	files[0].Path = "ghp_abcdefghijklmnopqrstuvwxyz0123456789.go"
	p := newReviewPreview(files, false, redact.Redactor{})
	if p.FileCount != len(files) || len(p.Files) != maxReviewPreviewFiles || p.DiffParsed || p.Files[0].Stats != nil ||
		!strings.Contains(p.Files[0].Path, "redacted:github-token") {
		t.Fatalf("incomplete diff metadata was misrepresented: %+v", p)
	}
	if line := reviewPromptLine("a\rb\r\nc\n"); line != 4 {
		t.Fatalf("mixed line breaks yielded line %d", line)
	}
}

func TestCommittedReviewAndExportHonorAllThreeExclusionPolicies(t *testing.T) {
	r := newRewriteRepo(t, map[string]string{
		".traceignore":  "base-private.txt\nbase-rules.md\n",
		"base-rules.md": "base-only private criteria\n",
		"public.txt":    "before\n",
	})
	r.write(".traceignore", "head-private.txt\n")
	r.write("base-private.txt", "base-private-content\n")
	r.write("head-private.txt", "head-private-content\n")
	r.write("checkout-private.txt", "checkout-private-content\n")
	r.write("public.txt", "after\n")
	r.git("add", ".traceignore", "base-private.txt", "head-private.txt", "checkout-private.txt", "public.txt")
	r.git("commit", "-qm", "topic")
	r.write(".traceignore", "checkout-private.txt\n")
	args := []string{"--rev", "HEAD^...HEAD", "--no-launch"}
	out, err := runReview(t, r.root, true, args...)
	var report reviewReport
	if err != nil || json.Unmarshal([]byte(out), &report) != nil || report.Preview == nil || report.Preview.FileCount != 2 ||
		len(report.Preview.Files) != 2 || report.Preview.Files[0].Path != ".traceignore" || report.Preview.Files[1].Path != "public.txt" {
		t.Fatalf("unexpected review coverage: %v %s", err, out)
	}
	for _, forbidden := range []string{"base-private-content", "head-private-content", "checkout-private-content"} {
		if strings.Contains(out, forbidden) {
			t.Fatalf("review leaked excluded content: %q", forbidden)
		}
	}
	if _, err := runReview(t, r.root, true, append(args, "--rules", "base-rules.md")...); err == nil || !strings.Contains(err.Error(), "rules file is excluded") {
		t.Fatalf("accepted criteria excluded by the historical policy: %v", err)
	}
	var export bytes.Buffer
	jsonOutput := true
	cmd := exportCommand(&r.root, &jsonOutput)
	cmd.SetOut(&export)
	cmd.SetArgs([]string{"--format", "pr-markdown", "--rev", "HEAD^...HEAD"})
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	var pr prRevisionExport
	if err := json.Unmarshal(export.Bytes(), &pr); err != nil || len(pr.Ranges) != 2 || pr.Ranges[0].Path != ".traceignore" || pr.Ranges[1].Path != "public.txt" {
		t.Fatalf("export coverage did not match the review: %v %s", err, &export)
	}
	r.write(".traceignore", "**\n")
	r.git("commit", "-qam", "invalid policy")
	r.write(".traceignore", "# valid working policy\n")
	if out, err := runReview(t, r.root, true, args...); err == nil || !strings.Contains(err.Error(), ".traceignore") || out != "" {
		t.Fatalf("accepted a malformed committed policy: %v %s", err, out)
	}
}

func TestPRProvenanceRecoversSquashedCheckpoint(t *testing.T) {
	r := newRewriteRepo(t, map[string]string{"app.go": baseGo})
	base := r.git("rev-parse", "HEAD")
	firstContent := baseGo + "\nfunc First() {}\n"
	secondContent := firstContent + "\nfunc Second() {}\n"
	r.agentTurn("private first prompt", map[string]string{"app.go": firstContent})
	r.git("commit", "-q", "-a", "-m", "first")
	first := r.git("rev-parse", "HEAD")
	r.agentTurn("private second prompt", map[string]string{"app.go": secondContent})
	r.git("commit", "-q", "-a", "-m", "second")
	second := r.git("rev-parse", "HEAD")
	r.sequence(base, "pick "+first, "squash "+second)
	r.hookErrors()
	head := r.git("rev-parse", "HEAD")

	bundle := filepath.Join(t.TempDir(), "history.tar.gz")
	if err := writeBundle(r.root, bundle); err != nil {
		t.Fatal(err)
	}
	recovered := cloneRewriteRepo(t, r)
	if err := readBundle(recovered.root, bundle); err != nil {
		t.Fatal(err)
	}

	jsonOutput := true
	export := exportCommand(&recovered.root, &jsonOutput)
	var out bytes.Buffer
	export.SetOut(&out)
	export.SetArgs([]string{"--format", "pr-markdown", "--rev", base + "..." + head})
	if err := export.Execute(); err != nil {
		t.Fatal(err)
	}
	var report prRevisionExport
	if err := json.Unmarshal(out.Bytes(), &report); err != nil {
		t.Fatal(err)
	}
	if report.Protocol != 1 || len(report.Ranges) != 2 || report.Ranges[0].TurnID == "" ||
		report.Ranges[0].TurnID == report.Ranges[1].TurnID || report.Ranges[0].Step == report.Ranges[1].Step {
		t.Fatalf("expected two recorded turns in the squash: %+v", report)
	}
	if strings.Contains(out.String(), "private first prompt") || strings.Contains(out.String(), "func First()") {
		t.Fatalf("PR export includes session or file contents: %s", out.String())
	}
	entry := report.Ranges[0]
	if entry.Agent != "codex" || entry.Confidence != "exact" || entry.StartLine != 6 || entry.EndLine != 7 ||
		!strings.Contains(report.Markdown, "trace show "+strconv.FormatInt(entry.Step, 10)) {
		t.Fatalf("unexpected first checkpoint entry: %+v\n%s", entry, report.Markdown)
	}
	resume := resumeCommand(&recovered.root, &jsonOutput)
	out.Reset()
	resume.SetOut(&out)
	resume.SetArgs([]string{strconv.FormatInt(entry.Step, 10), "--step", "--agent", "claude-code", "--no-launch"})
	if err := resume.Execute(); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(filepath.Join(recovered.root, "app.go")); err != nil || string(got) != firstContent {
		t.Fatalf("checkpoint did not restore the first turn: %q, %v", got, err)
	}
	if !strings.Contains(out.String(), "private first prompt") || !strings.Contains(out.String(), `"source_agent":"codex"`) ||
		!strings.Contains(out.String(), `"agent":"claude-code"`) || strings.Contains(out.String(), "private second prompt") {
		t.Fatalf("unexpected recovered handoff: %s", out.String())
	}
}
