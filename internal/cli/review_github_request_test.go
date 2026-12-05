package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGitHubReviewRequestUsesOnlyPublicationFields(t *testing.T) {
	head := strings.Repeat("a", 40)
	base := strings.Repeat("b", 40)
	digest := strings.Repeat("c", 64)
	revision := map[string]any{"base": base, "head": head, "pull_request": map[string]any{
		"repository": "owner/repo", "number": 42, "base_tip": base,
	}}
	findings := []map[string]any{{
		"file": "file.go", "start_line": 12, "end_line": 13, "severity": "high", "title": "Check the new condition",
		"detail": "A missing check lets this branch fall through.", "reviewers": []string{"codex"}, "agreement": 1,
	}}
	result := map[string]any{"status": "completed", "findings": findings, "output": "RAW_REVIEWER_OUTPUT", "prompt": "PRIVATE_PROMPT"}
	report := map[string]any{
		"protocol": 1, "revision": revision, "findings": findings, "results": []any{result},
		"scope":   map[string]any{"selected": 1, "available": 2, "paths": []string{"file.go"}},
		"section": map[string]any{"new_start": 11, "new_count": 3, "number": 1, "total": 2},
	}
	write := func(value any) string {
		t.Helper()
		data, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		file := filepath.Join(t.TempDir(), "result.json")
		if err := os.WriteFile(file, data, 0600); err != nil {
			t.Fatal(err)
		}
		return file
	}
	file := write(report)
	preview := map[string]any{"revision": revision, "commit_id": head, "event": "COMMENT", "preview_digest": digest,
		"comments": []any{map[string]any{"line": 13, "body": "RENDERED_COMMENT"}},
	}
	for _, confirmed := range []bool{false, true} {
		args := []string{"github-request", file}
		if confirmed {
			args = append(args, "--preview", write(preview))
		}
		out, err := runReview(t, "", false, args...)
		var request struct {
			Repository string             `json:"repo"`
			Number     int                `json:"pull_number"`
			Report     githubReviewReport `json:"report"`
			Digest     string             `json:"preview_digest"`
		}
		if err != nil || json.Unmarshal([]byte(out), &request) != nil {
			t.Fatalf("invalid request: %v %s", err, out)
		}
		if request.Repository != "owner/repo" || request.Number != 42 || request.Report.Revision.Head != head ||
			request.Report.Scope.Selected != 1 || request.Report.Section.NewStart != 11 ||
			len(*request.Report.Findings) != 1 || (*request.Report.Findings)[0].End != 13 ||
			(confirmed && request.Digest != digest) || (!confirmed && request.Digest != "") {
			t.Fatalf("incorrect request: %s", out)
		}
		for _, excluded := range []string{"RAW_REVIEWER_OUTPUT", "PRIVATE_PROMPT", "RENDERED_COMMENT", `"reviewers"`, `"results"`, `"agreement"`} {
			if strings.Contains(out, excluded) {
				t.Errorf("request exposes %s", excluded)
			}
		}
	}
	preview["commit_id"] = base
	if out, err := runReview(t, "", false, "github-request", file, "--preview", write(preview)); err == nil || out != "" {
		t.Fatalf("mismatched preview unexpectedly produced a request: %v %s", err, out)
	}
	preview["commit_id"] = head
	report["findings"] = append(findings, map[string]any{"title": "LOCAL_ONLY"}, map[string]any{"title": "Publish this"})
	file = write(report)
	preview["selected_findings"] = []int{1, 3}
	out, err := runReview(t, "", false, "github-request", file, "--finding", "3", "--finding", "1", "--preview", write(preview))
	var selection struct {
		Report   githubReviewReport `json:"report"`
		Selected []int              `json:"selected_findings"`
		Digest   string             `json:"preview_digest"`
	}
	if err != nil || json.Unmarshal([]byte(out), &selection) != nil || selection.Digest != digest ||
		len(selection.Selected) != 2 || selection.Selected[0] != 1 || selection.Selected[1] != 3 ||
		selection.Report.Findings == nil || len(*selection.Report.Findings) != 2 ||
		(*selection.Report.Findings)[0].Title != findings[0]["title"] || (*selection.Report.Findings)[1].Title != "Publish this" || strings.Contains(out, "LOCAL_ONLY") {
		t.Fatalf("incorrect finding selection: %v %s", err, out)
	}
	for _, args := range [][]string{
		{"--finding", ""}, {"--finding", "0"}, {"--finding", "4"}, {"--finding", "1,1"},
		{"--finding", "1,2", "--preview", write(preview)}, {"--preview", write(preview)},
	} {
		if out, err := runReview(t, "", false, append([]string{"github-request", file}, args...)...); err == nil || out != "" {
			t.Fatalf("invalid selection %v produced a request: %v %s", args, err, out)
		}
	}
	delete(preview, "selected_findings")
	if out, err := runReview(t, "", false, "github-request", file, "--finding", "3,1", "--preview", write(preview)); err == nil || out != "" {
		t.Fatalf("unselected preview confirmed a selection: %v %s", err, out)
	}
	result["status"] = "timeout"
	if out, err := runReview(t, "", false, "github-request", write(report)); err == nil || out != "" {
		t.Fatalf("partial review unexpectedly produced a request: %v %s", err, out)
	}
}
