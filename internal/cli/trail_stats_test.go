package cli

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/UseTrace-SI/trace-cli/internal/engine"
	"github.com/UseTrace-SI/trace-cli/internal/review"
)

func statsRepo(t *testing.T) string {
	t.Helper()
	root := trailRepo(t, 1)
	editEngine(t, root, func(e *engine.Engine) {
		for _, trail := range []string{"t1", "t2"} {
			if _, err := e.DB.Exec("INSERT INTO trails(id,title,kind,base_step,head_step,created_at,goal,status,updated_at) VALUES(?,?,'feature',0,1,1,'','open',1)", trail, trail); err != nil {
				t.Fatal(err)
			}
		}
		findings := []struct {
			trail, id, severity, status, rule, agent string
		}{
			{"t1", "f1", "critical", "open", "internal/**", "claude-code"},
			{"t1", "f2", "high", "resolved", "internal/**", "claude-code"},
			{"t2", "f3", "medium", "dismissed", "docs/**", "codex"},
			{"t2", "f4", "low", "addressed", "docs/**", "codex"},
			{"t2", "f5", "high", "open", "default", "merged"},
		}
		for _, f := range findings {
			if _, err := e.DB.Exec(`INSERT INTO trail_findings(trail_id,finding_id,severity,summary,file,line,status,rule,agent)
VALUES(?,?,?,?,?,1,?,?,?)`, f.trail, f.id, f.severity, f.id, f.id+".go", f.status, f.rule, f.agent); err != nil {
				t.Fatal(err)
			}
		}
	})
	return root
}

func TestTrailStatsGroupsAcrossTrails(t *testing.T) {
	root := statsRepo(t)
	out, err := runTrail(t, root, true, "stats")
	if err != nil {
		t.Fatal(err)
	}
	var report trailStatsReport
	if err := json.Unmarshal([]byte(out), &report); err != nil {
		t.Fatal(err)
	}
	if report.Trails != 2 || report.Findings != 5 {
		t.Fatalf("totals = %+v", report)
	}
	if report.Open != 2 || report.Addressed != 1 || report.Resolved != 1 || report.Dismissed != 1 {
		t.Fatalf("status counts = %+v", report)
	}
	if report.Accepted != 2 || report.Decided != 3 || report.Acceptance != 0.667 {
		t.Fatalf("acceptance = %+v", report)
	}
	groups := map[string]trailStatsGroup{}
	for _, g := range report.ByRule {
		groups[g.Key] = g
	}
	if g := groups["internal/**"]; g.Total != 2 || g.Accepted != 1 || g.Decided != 1 || g.Open != 1 {
		t.Fatalf("internal rule = %+v", g)
	}
	if g := groups["docs/**"]; g.Total != 2 || g.Accepted != 1 || g.Decided != 2 {
		t.Fatalf("docs rule = %+v", g)
	}
	if g := groups["default"]; g.Total != 1 || g.Open != 1 {
		t.Fatalf("default rule = %+v", g)
	}
	if len(report.BySeverity) != 4 || report.BySeverity[0].Key != "critical" || report.BySeverity[1].Key != "high" {
		t.Fatalf("severity order = %+v", report.BySeverity)
	}
	if len(report.ByAgent) != 3 {
		t.Fatalf("agent groups = %+v", report.ByAgent)
	}
}

func TestTrailStatsFiltersOneTrail(t *testing.T) {
	root := statsRepo(t)
	out, err := runTrail(t, root, true, "stats", "--trail", "t1")
	if err != nil {
		t.Fatal(err)
	}
	var report trailStatsReport
	if err := json.Unmarshal([]byte(out), &report); err != nil {
		t.Fatal(err)
	}
	if report.TrailID != "t1" || report.Trails != 1 || report.Findings != 2 || report.Open != 1 || report.Resolved != 1 {
		t.Fatalf("filtered stats = %+v", report)
	}
	if _, err := runTrail(t, root, false, "stats", "--trail", "missing"); err == nil || !strings.Contains(err.Error(), "trail not found") {
		t.Fatalf("missing trail error = %v", err)
	}
}

func TestTrailStatsText(t *testing.T) {
	root := statsRepo(t)
	out, err := runTrail(t, root, false, "stats")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Finding acceptance across all trails: 5 findings in 2 trails", "accepted 2 of 3 decided (66.7%)", "By rule:", "By agent:", "By severity:"} {
		if !strings.Contains(out, want) {
			t.Fatalf("stats text is missing %q:\n%s", want, out)
		}
	}
}

func TestTrailFindingAttribution(t *testing.T) {
	rules := []reviewRuleSource{{Path: "REVIEW.md", Scope: "**"}, {Path: "REVIEW.md", Scope: "internal/**"}, {Path: "REVIEW.md", Scope: "internal/store/**"}}
	for _, tc := range []struct {
		file string
		want string
	}{
		{"top.go", "**"},
		{"internal/api.go", "internal/**"},
		{"internal/store/db.go", "internal/store/**"},
		{"", "no-file"},
	} {
		if got := trailFindingRule(rules, tc.file); got != tc.want {
			t.Errorf("trailFindingRule(%q) = %q, want %q", tc.file, got, tc.want)
		}
	}
	if got := trailFindingRule(nil, "a.go"); got != "default" {
		t.Errorf("no scoped rules = %q, want default", got)
	}

	finding := review.Finding{Reviewers: []string{"codex", "claude-code", "codex"}}
	if got := trailFindingAgent(finding, nil); got != "claude-code,codex" {
		t.Errorf("reviewers = %q", got)
	}
	if got := trailFindingAgent(review.Finding{}, []string{"codex"}); got != "codex" {
		t.Errorf("single agent = %q", got)
	}
	if got := trailFindingAgent(review.Finding{}, []string{"codex", "claude-code"}); got != "merged" {
		t.Errorf("several agents = %q", got)
	}
	if got := trailFindingAgent(review.Finding{}, nil); got != "unattributed" {
		t.Errorf("no agent = %q", got)
	}
}

func TestAttachTrailFindingsStoresAttribution(t *testing.T) {
	root := trailRepo(t, 1)
	if _, err := runTrail(t, root, false, "create", "--title", "Attribution"); err != nil {
		t.Fatal(err)
	}
	var trailID string
	editEngine(t, root, func(e *engine.Engine) {
		if err := e.DB.QueryRow("SELECT id FROM trails").Scan(&trailID); err != nil {
			t.Fatal(err)
		}
		attached, _, err := attachTrailFindings(e, trailID, []review.Finding{{
			File: "internal/api.go", StartLine: 3, Severity: "high", Title: "Unchecked error", Reviewers: []string{"codex"},
		}}, trailReviewMetadata{
			rules:  []reviewRuleSource{{Scope: "**"}, {Scope: "internal/**"}},
			agents: []string{"codex", "claude-code"},
		})
		if err != nil {
			t.Fatal(err)
		}
		if len(attached) != 1 || attached[0].Rule != "internal/**" || attached[0].Agent != "codex" {
			t.Fatalf("attached = %+v", attached)
		}
	})
}
