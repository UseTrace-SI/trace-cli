package review

import (
	"encoding/json"
	"strings"
	"testing"
)

func sampleTrail() *Trail {
	return &Trail{
		ID: "01TRAIL", Title: "Rate limit the API", Goal: "Protect the public API",
		Status: "review", BaseStep: 2, HeadStep: 5,
		Findings: []TrailFinding{
			{ID: "f1", Severity: High, Summary: "Hard-coded key", File: "source.go", Line: 3, Status: "open"},
			{ID: "f2", Severity: Low, Summary: "Odd name", File: "source.go", Line: 7, Status: "resolved"},
			{ID: "f3", Severity: Info, Summary: "General note", Status: "dismissed"},
		},
	}
}

func TestSARIFTrailProperties(t *testing.T) {
	for _, tc := range []struct {
		name  string
		trail *Trail
	}{
		{"without trail data", nil},
		{"with trail data", sampleTrail()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := sampleReport()
			r.Trail = tc.trail
			if tc.trail != nil {
				r.Findings[0].TrailFindingID = "f1"
				r.Findings[0].TrailFindingStatus = "open"
			}
			log, err := SARIF(r)
			if err != nil {
				t.Fatal(err)
			}
			validateSARIF(t, log)
			var doc struct {
				Runs []struct {
					Properties map[string]json.RawMessage `json:"properties"`
					Results    []struct {
						Properties map[string]json.RawMessage `json:"properties"`
					} `json:"results"`
				} `json:"runs"`
			}
			if err := json.Unmarshal(log, &doc); err != nil {
				t.Fatal(err)
			}
			run, first := doc.Runs[0], doc.Runs[0].Results[0]
			for name, has := range map[string]bool{
				"traceTrail":   run.Properties["traceTrail"] != nil,
				"trailId":      first.Properties["trailId"] != nil,
				"trailFinding": first.Properties["trailFinding"] != nil,
			} {
				if has != (tc.trail != nil) {
					t.Fatalf("%s present = %v with trail %v:\n%s", name, has, tc.trail, log)
				}
			}
			if tc.trail == nil {
				return
			}
			var trail Trail
			if err := json.Unmarshal(run.Properties["traceTrail"], &trail); err != nil {
				t.Fatal(err)
			}
			if trail.ID != tc.trail.ID || trail.Title != tc.trail.Title || trail.Goal != tc.trail.Goal ||
				trail.Status != tc.trail.Status || trail.BaseStep != 2 || trail.HeadStep != 5 || len(trail.Findings) != 3 ||
				trail.Findings[0] != tc.trail.Findings[0] {
				t.Fatalf("trail properties = %+v", trail)
			}
			var finding map[string]string
			if err := json.Unmarshal(first.Properties["trailFinding"], &finding); err != nil {
				t.Fatal(err)
			}
			if finding["id"] != "f1" || finding["status"] != "open" {
				t.Fatalf("trail finding properties = %v", finding)
			}
		})
	}
}

func TestMarkdownTrailSection(t *testing.T) {
	for _, tc := range []struct {
		name      string
		trail     *Trail
		files     []FileDiff
		reviewers []string
		want      []string
		absent    []string
	}{
		{
			name:      "without trail data",
			files:     sampleReport().Files,
			reviewers: []string{"claude-code", "codex"},
			want:      []string{"## Trace review", "Reviewed 2 changed files (+2 −0) with `claude-code`, `codex`"},
			absent: []string{
				"### Trail", "01TRAIL", "Rate limit the API", "Protect the public API", "**Status:** `review`", "`2..5`",
			},
		},
		{
			name:      "with trail data",
			trail:     sampleTrail(),
			files:     sampleReport().Files,
			reviewers: []string{"codex"},
			want: []string{
				"## Trace review", "### Trail", "- **Trail:** `01TRAIL` Rate limit the API",
				"- **Goal:** Protect the public API", "- **Status:** `review` · **Steps:** `2..5`",
				"- **Findings:** 1 open · 1 resolved · 1 dismissed",
				"| Severity | Location | Finding | Status |",
				"| high | `source.go:3` | Hard-coded key | open |",
				"| low | `source.go:7` | Odd name | resolved |",
				"| info | — | General note | dismissed |",
			},
		},
		{
			name:      "trail review without file stats",
			trail:     sampleTrail(),
			reviewers: []string{"codex"},
			want:      []string{"Reviewed with `codex`", "### Trail"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := Report{Reviewers: tc.reviewers, Judge: "codex", Source: "judge", Files: tc.files, Trail: tc.trail}
			md := Markdown(r)
			for _, want := range tc.want {
				if !strings.Contains(md, want) {
					t.Fatalf("markdown lacks %q:\n%s", want, md)
				}
			}
			for _, bad := range tc.absent {
				if strings.Contains(md, bad) {
					t.Fatalf("markdown contains %q:\n%s", bad, md)
				}
			}
		})
	}
}

func TestTrailMarkdownEscapesText(t *testing.T) {
	trail := &Trail{
		ID: "t|1", Title: "<img src=x onerror=alert(1)> @octocat [link](javascript:x)",
		Goal: "see https://evil.example and #123", Status: "open|done", BaseStep: 1, HeadStep: 2,
		Findings: []TrailFinding{{ID: "f1", Severity: "high", Summary: "<script>alert(1)</script> | cell", File: "a b.go", Line: 1, Status: "open"}},
	}
	md := Markdown(Report{Reviewers: []string{"codex"}, Trail: trail})
	for _, bad := range []string{"<img", "<script>", "@octocat", "[link](", "https://evil", "#123", " | cell"} {
		if strings.Contains(md, bad) {
			t.Fatalf("trail markdown contains %q:\n%s", bad, md)
		}
	}
}

func TestTrailFindingLocation(t *testing.T) {
	for _, tc := range []struct {
		name string
		f    TrailFinding
		want string
	}{
		{"no file", TrailFinding{Line: 4}, ""},
		{"file only", TrailFinding{File: "a.go"}, "a.go"},
		{"file and line", TrailFinding{File: "a.go", Line: 4}, "a.go:4"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.f.Location(); got != tc.want {
				t.Fatalf("Location() = %q; want %q", got, tc.want)
			}
		})
	}
}
