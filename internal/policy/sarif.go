package policy

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
)

var ruleDescriptions = map[string]string{
	RequireSignedNotes:     "Every commit adding lines has a valid Trace note signed by a key in .trace-keys",
	MaxAIShare:             "The AI share of added lines stays within a limit",
	ForbidAgent:            "Lines are not written by a forbidden agent",
	ForbidModel:            "Lines are not written with a forbidden model",
	RequireReview:          "AI lines carry a human review",
	MaxUnreviewedAICallers: "Unreviewed AI edits do not exceed the transitive call-graph caller limit",
	RequireTestsOnAIImpact: "AI production edits include test changes or verified human review",
	ProtectAgentConfigs:    "AI edits to agent rules, hooks, MCP or policy configs require verified human review",
	RequireCheck:           "A named check passed on the last commit",
	RequireRelevantTests:   "Tests that use the changed code passed on the last commit",
}

var ruleOrder = []string{
	RequireSignedNotes, MaxAIShare, ForbidAgent, ForbidModel, RequireReview,
	MaxUnreviewedAICallers, RequireTestsOnAIImpact, ProtectAgentConfigs,
	RequireCheck, RequireRelevantTests,
}

// SARIF renders a result as a SARIF 2.1.0 log, one result per violation.
func SARIF(res Result) ([]byte, error) {
	rules := make([]map[string]any, len(ruleOrder))
	index := map[string]int{}
	for i, kind := range ruleOrder {
		index[kind] = i
		rules[i] = map[string]any{"id": "trace-policy/" + kind, "name": kind,
			"shortDescription": map[string]string{"text": ruleDescriptions[kind]}}
	}
	results := []map[string]any{}
	for _, v := range res.Violations {
		kind := strings.Fields(v.Rule)[0]
		result := map[string]any{
			"ruleId":    "trace-policy/" + kind,
			"ruleIndex": index[kind],
			"level":     "error",
			"message":   map[string]string{"text": fmt.Sprintf("%s (%s, .trace-policy line %d)", v.Message, v.Rule, v.PolicyLine)},
			"partialFingerprints": map[string]string{
				"tracePolicy/v1": fingerprint(v.Rule, v.Commit, v.Path, fmt.Sprint(v.StartLine)),
			},
		}
		if v.Commit != "" {
			result["properties"] = map[string]string{"commit": v.Commit}
		}
		if v.Path != "" {
			physical := map[string]any{"artifactLocation": map[string]string{"uri": fileURI(v.Path), "uriBaseId": "%SRCROOT%"}}
			if v.StartLine > 0 {
				physical["region"] = map[string]int{"startLine": v.StartLine, "endLine": v.EndLine}
			}
			result["locations"] = []map[string]any{{"physicalLocation": physical}}
		}
		results = append(results, result)
	}
	log := map[string]any{
		"$schema": "https://json.schemastore.org/sarif-2.1.0.json",
		"version": "2.1.0",
		"runs": []map[string]any{{
			"tool":        map[string]any{"driver": map[string]any{"name": "trace policy", "informationUri": "https://usetrace.si", "rules": rules}},
			"invocations": []map[string]any{{"executionSuccessful": true}},
			"results":     results,
			"properties":  map[string]any{"commits": res.Commits, "lines": res.Lines, "passed": res.Passed},
		}},
	}
	b, err := json.MarshalIndent(log, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(b, '\n'), nil
}

func fileURI(file string) string {
	segments := strings.Split(file, "/")
	for i, s := range segments {
		segments[i] = url.PathEscape(s)
	}
	return strings.Join(segments, "/")
}

func fingerprint(parts ...string) string {
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return hex.EncodeToString(sum[:16])
}
