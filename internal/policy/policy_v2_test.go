package policy

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/UseTrace-SI/trace-cli/internal/report"
)

func TestPolicyV2GraphImpactTestsAndAgentConfigProtection(t *testing.T) {
	src := `
max-unreviewed-ai-callers 5 internal/**
require-tests-on-ai-impact internal/**
protect-agent-configs
`
	rules, err := Parse([]byte(src))
	if err != nil {
		t.Fatalf("Parse v2 policy: %v", err)
	}
	if len(rules) != 3 {
		t.Fatalf("expected 3 rules, got %d", len(rules))
	}

	aiLines := []report.Line{
		{Path: "internal/auth/verify.go", Commit: "aaa", Line: 12, Class: report.AI, Agent: "claude-code"},
		{Path: ".cursorrules", Commit: "aaa", Line: 1, Class: report.AI, Agent: "cursor"},
	}

	// 1. Fail-closed when max-unreviewed-ai-callers has no graph impact loaded.
	res, err := Check(rules, Input{Lines: aiLines})
	if err != nil {
		t.Fatal(err)
	}
	if res.Passed || len(res.Violations) != 3 {
		t.Fatalf("expected 3 violations (missing graph, missing tests, protected .cursorrules), got %+v", res.Violations)
	}

	// 2. With graph impact loaded showing 12 callers (> 5), exact symbol/path violation + SARIF emitted.
	impactFile := filepath.Join(t.TempDir(), "impact.json")
	if err := os.WriteFile(impactFile, []byte(`{"symbols":[{"path":"internal/auth/verify.go","symbol":"VerifyToken","start_line":10,"end_line":25,"callers":12}]}`), 0600); err != nil {
		t.Fatal(err)
	}
	impact, err := LoadGraphImpact(impactFile)
	if err != nil {
		t.Fatal(err)
	}
	res, err = Check(rules, Input{Lines: aiLines, GraphImpact: impact, GraphImpactLoaded: true})
	if err != nil {
		t.Fatal(err)
	}
	if res.Passed || len(res.Violations) != 3 {
		t.Fatalf("expected 3 violations with graph impact, got %+v", res.Violations)
	}
	if !strings.Contains(res.Violations[0].Message, "VerifyToken") || !strings.Contains(res.Violations[0].Message, "12 transitive callers") {
		t.Fatalf("unexpected graph violation: %+v", res.Violations[0])
	}
	sarifBytes, err := SARIF(res)
	if err != nil {
		t.Fatal(err)
	}
	var sarif map[string]any
	if err := json.Unmarshal(sarifBytes, &sarif); err != nil {
		t.Fatalf("invalid SARIF JSON: %v", err)
	}
	if !strings.Contains(string(sarifBytes), "trace-policy/max-unreviewed-ai-callers") ||
		!strings.Contains(string(sarifBytes), "trace-policy/require-tests-on-ai-impact") ||
		!strings.Contains(string(sarifBytes), "trace-policy/protect-agent-configs") {
		t.Fatalf("SARIF missing v2 rule IDs:\n%s", string(sarifBytes))
	}

	// 3. Adding a test file and dropping .cursorrules + low-caller symbol passes cleanly.
	passingLines := []report.Line{
		{Path: "internal/auth/verify.go", Commit: "bbb", Line: 12, Class: report.AI, Agent: "claude-code"},
		{Path: "internal/auth/verify_test.go", Commit: "bbb", Line: 5, Class: report.AI, Agent: "claude-code"},
	}
	lowImpact := []GraphImpactSymbol{{Path: "internal/auth/verify.go", Symbol: "VerifyToken", StartLine: 10, EndLine: 25, Callers: 3}}
	res, err = Check(rules, Input{Lines: passingLines, GraphImpact: lowImpact, GraphImpactLoaded: true})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Passed {
		t.Fatalf("expected policy to pass with tests & <=5 callers, got %+v", res.Violations)
	}

	// 4. Verified human approval (--approved) satisfies all three gates.
	res, err = Check(rules, Input{Lines: aiLines, GraphImpact: impact, GraphImpactLoaded: true, Approved: true})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Passed {
		t.Fatalf("expected --approved to satisfy v2 review gates, got %+v", res.Violations)
	}
}

func TestProtectAgentConfigsExpandedGlobs(t *testing.T) {
	rules, err := Parse([]byte("protect-agent-configs\n"))
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{
		".windsurf/rules/security.md",
		".gemini/settings.json",
		".codex/hooks.json",
		".factory/droids/review.md",
		".opencode/plugins/trace.js",
		".kiro/hooks/trace.json",
		".clinerules",
		".clinerules/01-security.md",
	} {
		res, err := Check(rules, Input{Lines: []report.Line{
			{Path: p, Commit: "aaa", Line: 1, Class: report.AI, Agent: "claude-code"},
		}})
		if err != nil {
			t.Fatal(err)
		}
		if res.Passed || len(res.Violations) != 1 {
			t.Errorf("path %q was not protected by protect-agent-configs: passed=%v violations=%+v", p, res.Passed, res.Violations)
		}
	}
}
