package cli

import (
	"context"
	"encoding/json"
	"os/exec"
	"sort"
	"time"

	"github.com/UseTrace-SI/trace-cli/internal/policy"
	"github.com/UseTrace-SI/trace-cli/internal/report"
)

func policyNeedsGraph(rules []policy.Rule) bool {
	for _, r := range rules {
		if r.Kind == policy.MaxUnreviewedAICallers {
			return true
		}
	}
	return false
}

// collectCompanionGraphImpact queries an installed trace-graph binary for
// transitive caller counts of symbols in AI-modified files. Returns ok=false
// when trace-graph is absent or has no usable index so policy.Check can fail
// closed cleanly.
func collectCompanionGraphImpact(ctx context.Context, root string, lines []report.Line) ([]policy.GraphImpactSymbol, bool) {
	bin, err := exec.LookPath("trace-graph")
	if err != nil {
		return nil, false
	}
	fileSet := map[string]bool{}
	for _, l := range lines {
		if l.Class == report.AI && l.Path != "" {
			fileSet[l.Path] = true
		}
	}
	if len(fileSet) == 0 {
		return nil, true
	}
	files := make([]string, 0, len(fileSet))
	for p := range fileSet {
		files = append(files, p)
	}
	sort.Strings(files)

	var out []policy.GraphImpactSymbol
	for _, file := range files {
		qCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
		raw, err := exec.CommandContext(qCtx, bin, "--repo", root, "query", "--file", file, "--json").Output()
		cancel()
		if err != nil {
			return nil, false
		}
		var q struct {
			Symbols []struct {
				ID      string `json:"id"`
				Name    string `json:"name"`
				File    string `json:"file"`
				Line    int    `json:"line"`
				EndLine int    `json:"end_line"`
			} `json:"symbols"`
		}
		if json.Unmarshal(raw, &q) != nil {
			continue
		}
		for _, sym := range q.Symbols {
			if sym.ID == "" {
				continue
			}
			iCtx, icancel := context.WithTimeout(ctx, 3*time.Second)
			iraw, err := exec.CommandContext(iCtx, bin, "--repo", root, "impact", sym.ID, "--direction", "callers", "--json").Output()
			icancel()
			if err != nil {
				continue
			}
			var imp struct {
				Nodes []json.RawMessage `json:"nodes"`
			}
			if json.Unmarshal(iraw, &imp) != nil {
				continue
			}
			out = append(out, policy.GraphImpactSymbol{
				Path:      file,
				Symbol:    sym.Name,
				StartLine: sym.Line,
				EndLine:   sym.EndLine,
				Callers:   len(imp.Nodes),
			})
		}
	}
	return out, true
}
