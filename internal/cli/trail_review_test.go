package cli

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func createTrail(t *testing.T, root string) trailRecord {
	t.Helper()
	out, err := runTrail(t, root, true, "create", "--title", "Rate limit", "--goal", "Protect the API")
	if err != nil {
		t.Fatal(err)
	}
	var created trailRecord
	if err := json.Unmarshal([]byte(out), &created); err != nil {
		t.Fatal(err)
	}
	return created
}

func stageTrailFile(t *testing.T, root, path, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(root, path), []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("git", "-C", root, "add", path).CombinedOutput(); err != nil {
		t.Fatalf("git add: %s %v", out, err)
	}
}

func TestTrailReviewAttachesFindingsAndKeepsTheirStatus(t *testing.T) {
	root := trailRepo(t, 2)
	created := createTrail(t, root)
	stageTrailFile(t, root, "source.go", "package source\n")
	installReviewStubs(t, map[string]string{
		"codex.reviewer": `{"findings":[
			{"file":"source.go","start_line":1,"severity":"high","title":"Hard-coded key","detail":"one"},
			{"file":"source.go","start_line":1,"severity":"low","title":"Odd name"},
			{"file":"source.go","start_line":1,"severity":"low","title":"Odd name"}]}`,
	})

	out, err := runTrail(t, root, true, "review", created.ID, "--agent", "codex", "--staged")
	if err != nil {
		t.Fatalf("trail review: %v\n%s", err, out)
	}
	var report trailReviewReport
	if err := json.Unmarshal([]byte(out), &report); err != nil {
		t.Fatalf("invalid JSON: %s: %v", out, err)
	}
	if report.TrailID != created.ID || len(report.Findings) != 2 {
		t.Fatalf("duplicate findings were not collapsed: %+v", report)
	}
	key, odd := report.Findings[0], report.Findings[1]
	if key.Summary != "Hard-coded key" || key.Severity != "high" || odd.Summary != "Odd name" {
		t.Fatalf("findings not ordered by severity: %+v", report.Findings)
	}
	if report.FindingsSource != "merged" {
		t.Fatalf("findings source: %q", report.FindingsSource)
	}

	show, err := runTrail(t, root, true, "show", created.ID)
	if err != nil {
		t.Fatal(err)
	}
	var trail trailRecord
	if err := json.Unmarshal([]byte(show), &trail); err != nil {
		t.Fatal(err)
	}
	if trail.Status != "review" {
		t.Fatalf("a reviewed trail should be in review, got %q", trail.Status)
	}

	// A second review keeps the IDs and refreshes text without duplicating rows.
	out, err = runTrail(t, root, true, "review", created.ID, "--agent", "codex", "--staged")
	if err != nil {
		t.Fatal(err)
	}
	var again trailReviewReport
	if err := json.Unmarshal([]byte(out), &again); err != nil {
		t.Fatal(err)
	}
	if len(again.Findings) != 2 || again.Findings[0].FindingID != key.FindingID || again.Findings[1].FindingID != odd.FindingID {
		t.Fatalf("finding IDs are not stable: first %+v, second %+v", report.Findings, again.Findings)
	}

	if _, err := runTrail(t, root, false, "finding", "resolve", created.ID, key.FindingID); err != nil {
		t.Fatal(err)
	}
	out, err = runTrail(t, root, true, "findings", created.ID, "--status", "open")
	if err != nil {
		t.Fatal(err)
	}
	var open []trailFinding
	if err := json.Unmarshal([]byte(out), &open); err != nil {
		t.Fatal(err)
	}
	if len(open) != 1 || open[0].FindingID != odd.FindingID {
		t.Fatalf("open findings: %+v", open)
	}

	// Re-reviewing a resolved finding does not silently reopen it.
	if _, err := runTrail(t, root, true, "review", created.ID, "--agent", "codex", "--staged"); err != nil {
		t.Fatal(err)
	}
	out, err = runTrail(t, root, true, "findings", created.ID, "--status", "resolved")
	if err != nil {
		t.Fatal(err)
	}
	var resolved []trailFinding
	if err := json.Unmarshal([]byte(out), &resolved); err != nil {
		t.Fatal(err)
	}
	if len(resolved) != 1 || resolved[0].FindingID != key.FindingID {
		t.Fatalf("resolved findings: %+v", resolved)
	}

	if _, err := runTrail(t, root, false, "finding", "dismiss", created.ID, odd.FindingID); err != nil {
		t.Fatal(err)
	}
	out, err = runTrail(t, root, false, "findings", created.ID, "--status", "dismissed")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "Odd name") || !strings.Contains(out, "(dismissed)") {
		t.Fatalf("dismissed findings: %s", out)
	}
}

func TestTrailFindingsRejectsInvalidInput(t *testing.T) {
	root := trailRepo(t, 1)
	created := createTrail(t, root)
	for _, tt := range []struct {
		name string
		args []string
		want string
	}{
		{"invalid status", []string{"findings", created.ID, "--status", "bogus"}, "invalid finding status"},
		{"missing trail", []string{"findings", "missing"}, "trail not found"},
		{"missing finding", []string{"finding", "resolve", created.ID, "missing"}, "not found in trail"},
		{"missing trail on resolve", []string{"finding", "dismiss", "missing", "x"}, "not found in trail"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			_, err := runTrail(t, root, false, tt.args...)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("expected %q error, got %v", tt.want, err)
			}
		})
	}
	if _, err := runTrail(t, root, false, "review", created.ID, "--format", "markdown"); err == nil || !strings.Contains(err.Error(), "--format markdown is not supported") {
		t.Fatalf("accepted a review format: %v", err)
	}
	for _, flag := range []string{"--no-launch", "--list-files", "--list-sections"} {
		if _, err := runTrail(t, root, false, "review", created.ID, flag); err == nil || !strings.Contains(err.Error(), "needs a review run") {
			t.Fatalf("accepted %s: %v", flag, err)
		}
	}
}
