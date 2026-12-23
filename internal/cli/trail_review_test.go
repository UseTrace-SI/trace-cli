package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/UseTrace-SI/trace-cli/internal/engine"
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
	if _, err := runTrail(t, root, false, "review", created.ID, "--format", "html"); err == nil || !strings.Contains(err.Error(), "--format html is not supported") {
		t.Fatalf("accepted a review format: %v", err)
	}
	if _, err := runTrail(t, root, true, "review", created.ID, "--format", "markdown"); err == nil || !strings.Contains(err.Error(), "--json cannot be combined with --format markdown") {
		t.Fatalf("accepted --json with a review format: %v", err)
	}
	for _, flag := range []string{"--no-launch", "--list-files", "--list-sections"} {
		if _, err := runTrail(t, root, false, "review", created.ID, flag); err == nil || !strings.Contains(err.Error(), "needs a review run") {
			t.Fatalf("accepted %s: %v", flag, err)
		}
	}
}

// insertTrailFinding stores one finding directly, as an import or an earlier
// review would leave it.
func insertTrailFinding(t *testing.T, root, trailID, findingID, severity, summary, file string, line int, status string) {
	t.Helper()
	e, err := engine.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	if _, err := e.DB.Exec(`INSERT INTO trail_findings(trail_id,finding_id,severity,summary,file,line,status)
VALUES(?,?,?,?,?,?,?)`, trailID, findingID, severity, summary, file, line, status); err != nil {
		t.Fatal(err)
	}
}

func TestTrailShowIncludesFindings(t *testing.T) {
	root := trailRepo(t, 2)
	created := createTrail(t, root)
	insertTrailFinding(t, root, created.ID, "f1", "high", "Hard-coded key", "source.go", 3, "open")
	insertTrailFinding(t, root, created.ID, "f2", "low", "Odd name", "b.go", 0, "resolved")

	out, err := runTrail(t, root, false, "show", created.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"Trail " + created.ID + ": Rate limit (feature)",
		"Status open", "Goal Protect the API", "Steps 1..2",
		"Findings:", "[high] source.go:3 Hard-coded key (open) f1", "[low] b.go Odd name (resolved) f2",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("show output lacks %q:\n%s", want, out)
		}
	}

	out, err = runTrail(t, root, true, "show", created.ID)
	if err != nil {
		t.Fatal(err)
	}
	var detail trailDetail
	if err := json.Unmarshal([]byte(out), &detail); err != nil {
		t.Fatal(err)
	}
	if detail.ID != created.ID || detail.Title != "Rate limit" || detail.Goal != "Protect the API" ||
		detail.Status != "open" || detail.BaseStep != 1 || detail.HeadStep != 2 || len(detail.Findings) != 2 ||
		detail.Findings[0].FindingID != "f1" || detail.Findings[1].Status != "resolved" {
		t.Fatalf("show JSON = %+v", detail)
	}
	// The flat record fields stay where they were.
	var record trailRecord
	if err := json.Unmarshal([]byte(out), &record); err != nil || record.ID != created.ID || record.Status != "open" {
		t.Fatalf("show JSON is not backward compatible: %+v %v", record, err)
	}
}

func TestTrailReviewOutputFormats(t *testing.T) {
	answer := `{"findings":[{"file":"source.go","start_line":1,"severity":"high","title":"Hard-coded key"}]}`
	for _, tc := range []struct {
		name       string
		args       []string
		jsonOutput bool
		check      func(*testing.T, string)
	}{
		{
			name: "text",
			check: func(t *testing.T, out string) {
				for _, want := range []string{"Trail ", "Rate limit", "Status review", "Goal Protect the API", "Steps 1..2", "[high] source.go:1 Hard-coded key (open)"} {
					if !strings.Contains(out, want) {
						t.Fatalf("text output lacks %q:\n%s", want, out)
					}
				}
			},
		},
		{
			name: "markdown",
			args: []string{"--format", "markdown"},
			check: func(t *testing.T, out string) {
				for _, want := range []string{
					"## Trace review", "Reviewed with `codex`", "### Trail", "Rate limit",
					"- **Goal:** Protect the API", "- **Status:** `review` · **Steps:** `1..2`",
					"| high | `source.go:1` | Hard-coded key | open |",
				} {
					if !strings.Contains(out, want) {
						t.Fatalf("markdown output lacks %q:\n%s", want, out)
					}
				}
			},
		},
		{
			name: "sarif",
			args: []string{"--format", "sarif"},
			check: func(t *testing.T, out string) {
				var doc struct {
					Runs []struct {
						Properties map[string]json.RawMessage `json:"properties"`
						Results    []struct {
							Properties map[string]json.RawMessage `json:"properties"`
						} `json:"results"`
					} `json:"runs"`
				}
				if err := json.Unmarshal([]byte(out), &doc); err != nil {
					t.Fatalf("SARIF is not JSON: %v\n%s", err, out)
				}
				var trail struct {
					ID       string `json:"id"`
					Title    string `json:"title"`
					Goal     string `json:"goal"`
					Status   string `json:"status"`
					BaseStep int64  `json:"base_step"`
					HeadStep int64  `json:"head_step"`
					Findings []struct {
						ID       string `json:"finding_id"`
						Severity string `json:"severity"`
						Summary  string `json:"summary"`
						File     string `json:"file"`
						Line     int    `json:"line"`
						Status   string `json:"status"`
					} `json:"findings"`
				}
				if err := json.Unmarshal(doc.Runs[0].Properties["traceTrail"], &trail); err != nil {
					t.Fatal(err)
				}
				if trail.ID == "" || trail.Title != "Rate limit" || trail.Goal != "Protect the API" ||
					trail.Status != "review" || trail.BaseStep != 1 || trail.HeadStep != 2 ||
					len(trail.Findings) != 1 || trail.Findings[0].Severity != "high" || trail.Findings[0].Summary != "Hard-coded key" ||
					trail.Findings[0].File != "source.go" || trail.Findings[0].Line != 1 || trail.Findings[0].Status != "open" {
					t.Fatalf("SARIF trail properties = %+v", trail)
				}
				var finding struct {
					ID     string `json:"id"`
					Status string `json:"status"`
				}
				if err := json.Unmarshal(doc.Runs[0].Results[0].Properties["trailFinding"], &finding); err != nil {
					t.Fatal(err)
				}
				if finding.ID != trail.Findings[0].ID || finding.Status != "open" {
					t.Fatalf("SARIF result trail finding = %+v", finding)
				}
			},
		},
		{
			name:       "json",
			jsonOutput: true,
			check: func(t *testing.T, out string) {
				var report trailReviewReport
				if err := json.Unmarshal([]byte(out), &report); err != nil {
					t.Fatal(err)
				}
				if report.TrailID == "" || report.Title != "Rate limit" || report.Goal != "Protect the API" ||
					report.Status != "review" || report.BaseStep != 1 || report.HeadStep != 2 ||
					len(report.Findings) != 1 || report.Findings[0].Severity != "high" ||
					report.Findings[0].Summary != "Hard-coded key" || report.Findings[0].File != "source.go" ||
					report.Findings[0].Line != 1 || report.Findings[0].Status != "open" {
					t.Fatalf("JSON report = %+v", report)
				}
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := trailRepo(t, 2)
			created := createTrail(t, root)
			stageTrailFile(t, root, "source.go", "package source\n")
			installReviewStubs(t, map[string]string{"codex.reviewer": answer})
			args := append([]string{"review", created.ID, "--agent", "codex", "--staged"}, tc.args...)
			out, err := runTrail(t, root, tc.jsonOutput, args...)
			if err != nil {
				t.Fatalf("trail review: %v\n%s", err, out)
			}
			tc.check(t, out)
		})
	}
}

func TestTrailReviewFailOnGate(t *testing.T) {
	for _, tc := range []struct {
		name     string
		severity string
		failOn   string
		wantGate bool
	}{
		{"below threshold", "medium", "high", false},
		{"at threshold", "high", "high", true},
		{"above threshold", "critical", "high", true},
		{"threshold none", "critical", "none", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := trailRepo(t, 2)
			created := createTrail(t, root)
			stageTrailFile(t, root, "source.go", "package source\n")
			installReviewStubs(t, map[string]string{
				"codex.reviewer": fmt.Sprintf(`{"findings":[{"file":"source.go","start_line":1,"severity":%q,"title":"Hard-coded key"}]}`, tc.severity),
			})
			out, err := runTrail(t, root, true, "review", created.ID, "--agent", "codex", "--staged", "--fail-on", tc.failOn)
			var gate gateExit
			if got := errors.As(err, &gate); got != tc.wantGate {
				t.Fatalf("gate = %v, want %v (err %v)\n%s", got, tc.wantGate, err, out)
			}
			// Findings are attached before the gate status is reported.
			findingOut, err := runTrail(t, root, true, "findings", created.ID)
			if err != nil {
				t.Fatal(err)
			}
			var findings []trailFinding
			if err := json.Unmarshal([]byte(findingOut), &findings); err != nil || len(findings) != 1 || findings[0].Severity != tc.severity {
				t.Fatalf("attached findings = %+v, %v", findings, err)
			}
		})
	}
}

// Somebody said that a finding is fixed, and a review of later code still
// reports it. Then it was not fixed.
func TestAReviewOpensWhatWasNotFixed(t *testing.T) {
	ada, _ := newTeam(t)
	installReviewStubs(t, map[string]string{"codex.reviewer": `{"findings":[
		{"file":"billing/retry.go","start_line":4,"severity":"high","title":"Charges twice"},
		{"file":"billing/retry.go","start_line":4,"severity":"low","title":"Odd name"}]}`})
	trail := createTrail(t, ada.root)
	review := func() (r trailReviewReport) {
		ada.decode(&r, "trail", "review", trail.ID, "--agent", "codex", "--rev", "main...HEAD")
		if len(r.Findings) != 2 {
			t.Fatalf("findings: %+v", r.Findings)
		}
		return r
	}
	commit := func(text string) string {
		ada.write("billing/retry.go", ada.read("billing/retry.go")+text)
		ada.git("commit", "-qam", "next")
		return ada.head()
	}
	statuses := func(r trailReviewReport) string { return r.Findings[0].Status + " " + r.Findings[1].Status }

	first := ada.head()
	r := review()
	twice, odd := r.Findings[0].FindingID, r.Findings[1].FindingID
	ada.must("trail", "finding", "resolve", trail.ID, twice, "--reason", "fixed")
	ada.must("trail", "finding", "dismiss", trail.ID, odd, "--reason", "by design")
	if r := review(); statuses(r) != "resolved dismissed" || len(r.Reopened) != 0 {
		t.Errorf("reviewing the same commit again: %+v", r)
	}

	second := commit("\n// Later.\n")
	r = review()
	if statuses(r) != "open dismissed" || !slices.Equal(r.Reopened, []string{twice}) {
		t.Fatalf("reviewing the next commit: %+v", r)
	}
	if f := r.Findings[0]; f.ReviewHead != second || f.ClosedHead != "" || f.Reason != "" {
		t.Errorf("the open finding keeps parts of its closing: %+v", f)
	}
	if f := r.Findings[1]; f.ClosedHead != first || f.Reason != "by design" {
		t.Errorf("the dismissed finding: %+v", f)
	}
	wantText(t, ada.must("trail", "finding", "show", trail.ID, twice), "(open)", "resolved by you at "+first[:8]+`, "fixed"`, "of "+second[:8])

	// A review of the older commit says nothing about the second attempt.
	ada.must("trail", "finding", "resolve", trail.ID, twice)
	ada.git("checkout", "-q", first)
	if r := review(); statuses(r) != "resolved dismissed" {
		t.Errorf("reviewing the first commit again: %+v", r)
	}
	ada.git("checkout", "-q", "feature")
	commit("\n// Third.\n")
	wantText(t, ada.must("trail", "review", trail.ID, "--agent", "codex", "--rev", "main...HEAD"), twice+" was closed; this review still finds it, so it is open again.")
}
