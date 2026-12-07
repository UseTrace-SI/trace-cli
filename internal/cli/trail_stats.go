package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"math"
	"sort"

	"github.com/UseTrace-SI/trace-cli/internal/engine"
	"github.com/spf13/cobra"
)

// trailStatsGroup counts findings with one grouping key. A finding is
// accepted when a review confirmed it no longer applies (addressed) or a
// person resolved it, and rejected when it was dismissed. Open findings are
// pending and do not count against acceptance.
type trailStatsGroup struct {
	Key        string  `json:"key"`
	Total      int     `json:"total"`
	Open       int     `json:"open"`
	Addressed  int     `json:"addressed"`
	Resolved   int     `json:"resolved"`
	Dismissed  int     `json:"dismissed"`
	Accepted   int     `json:"accepted"`
	Decided    int     `json:"decided"`
	Acceptance float64 `json:"acceptance"`
}

type trailStatsReport struct {
	TrailID    string            `json:"trail_id,omitempty"`
	Trails     int               `json:"trails"`
	Findings   int               `json:"findings"`
	Open       int               `json:"open"`
	Addressed  int               `json:"addressed"`
	Resolved   int               `json:"resolved"`
	Dismissed  int               `json:"dismissed"`
	Accepted   int               `json:"accepted"`
	Decided    int               `json:"decided"`
	Acceptance float64           `json:"acceptance"`
	BySeverity []trailStatsGroup `json:"by_severity"`
	ByRule     []trailStatsGroup `json:"by_rule"`
	ByAgent    []trailStatsGroup `json:"by_agent"`
}

// acceptanceRate is the share of decided findings that were accepted. It is
// rounded so JSON output stays stable across platforms.
func acceptanceRate(accepted, decided int) float64 {
	if decided == 0 {
		return 0
	}
	return math.Round(float64(accepted)/float64(decided)*1000) / 1000
}

func addTrailFinding(g *trailStatsGroup, status string) {
	g.Total++
	switch status {
	case "addressed":
		g.Addressed++
	case "resolved":
		g.Resolved++
	case "dismissed":
		g.Dismissed++
	default:
		g.Open++
	}
	g.Accepted = g.Addressed + g.Resolved
	g.Decided = g.Accepted + g.Dismissed
	g.Acceptance = acceptanceRate(g.Accepted, g.Decided)
}

func mergeTrailStats(groups map[string]*trailStatsGroup, key, status string) {
	g, ok := groups[key]
	if !ok {
		g = &trailStatsGroup{Key: key}
		groups[key] = g
	}
	addTrailFinding(g, status)
}

// sortedTrailStats returns groups by count (most first), then by key.
func sortedTrailStats(groups map[string]*trailStatsGroup) []trailStatsGroup {
	out := make([]trailStatsGroup, 0, len(groups))
	for _, g := range groups {
		out = append(out, *g)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Total != out[j].Total {
			return out[i].Total > out[j].Total
		}
		return out[i].Key < out[j].Key
	})
	return out
}

// severityOrder keeps severity groups in review order regardless of counts.
func severityOrder(groups []trailStatsGroup) []trailStatsGroup {
	rank := map[string]int{"critical": 0, "high": 1, "medium": 2, "low": 3, "info": 4}
	sort.SliceStable(groups, func(i, j int) bool {
		ri, iok := rank[groups[i].Key]
		rj, jok := rank[groups[j].Key]
		switch {
		case iok && jok:
			return ri < rj
		case iok:
			return true
		case jok:
			return false
		default:
			return groups[i].Key < groups[j].Key
		}
	})
	return groups
}

// trailStatsCommand summarizes finding acceptance across trails.
func trailStatsCommand(repoPath *string, jsonOutput *bool) *cobra.Command {
	var trailID string
	cmd := &cobra.Command{
		Use:   "stats",
		Short: "Summarize finding acceptance by rule, agent and severity",
		Long: "Report how many review findings were accepted (addressed or resolved), rejected " +
			"(dismissed) or are still open, grouped by the scoped rule that covered their path, " +
			"the agent that reported them and their severity. --trail limits it to one trail.",
		Args: cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			root, err := initializedRoot(*repoPath)
			if err != nil {
				return err
			}
			e, err := engine.Open(root)
			if err != nil {
				return err
			}
			defer e.Close()
			if trailID != "" {
				if _, err := loadTrail(e, trailID); err != nil {
					return err
				}
			}
			query := "SELECT trail_id,severity,status,rule,agent FROM trail_findings"
			var args []any
			if trailID != "" {
				query += " WHERE trail_id=?"
				args = append(args, trailID)
			}
			rows, err := e.DB.Query(query, args...)
			if err != nil {
				return fmt.Errorf("reading trail findings: %w", err)
			}
			defer rows.Close()
			report := trailStatsReport{TrailID: trailID, BySeverity: []trailStatsGroup{}, ByRule: []trailStatsGroup{}, ByAgent: []trailStatsGroup{}}
			trails := map[string]bool{}
			bySeverity := map[string]*trailStatsGroup{}
			byRule := map[string]*trailStatsGroup{}
			byAgent := map[string]*trailStatsGroup{}
			for rows.Next() {
				var trail, severity, status, rule, agent string
				if err := rows.Scan(&trail, &severity, &status, &rule, &agent); err != nil {
					return err
				}
				trails[trail] = true
				if severity == "" {
					severity = "unknown"
				}
				if rule == "" {
					rule = "unknown"
				}
				if agent == "" {
					agent = "unattributed"
				}
				switch status {
				case "addressed":
					report.Addressed++
				case "resolved":
					report.Resolved++
				case "dismissed":
					report.Dismissed++
				default:
					report.Open++
				}
				mergeTrailStats(bySeverity, severity, status)
				mergeTrailStats(byRule, rule, status)
				mergeTrailStats(byAgent, agent, status)
			}
			if err := rows.Err(); err != nil {
				return err
			}
			report.Trails = len(trails)
			report.Findings = report.Open + report.Addressed + report.Resolved + report.Dismissed
			report.Accepted = report.Addressed + report.Resolved
			report.Decided = report.Accepted + report.Dismissed
			report.Acceptance = acceptanceRate(report.Accepted, report.Decided)
			report.BySeverity = severityOrder(sortedTrailStats(bySeverity))
			report.ByRule = sortedTrailStats(byRule)
			report.ByAgent = sortedTrailStats(byAgent)
			if *jsonOutput {
				return json.NewEncoder(c.OutOrStdout()).Encode(report)
			}
			return printTrailStats(c.OutOrStdout(), report)
		},
	}
	cmd.Flags().StringVar(&trailID, "trail", "", "only findings attached to this trail")
	return cmd
}

func printTrailStats(out io.Writer, report trailStatsReport) error {
	scope := "across all trails"
	if report.TrailID != "" {
		scope = "for trail " + report.TrailID
	}
	if _, err := fmt.Fprintf(out, "Finding acceptance %s: %d findings in %d trails\n", scope, report.Findings, report.Trails); err != nil {
		return err
	}
	if _, err := fmt.Fprintf(out, "  open %d  addressed %d  resolved %d  dismissed %d\n",
		report.Open, report.Addressed, report.Resolved, report.Dismissed); err != nil {
		return err
	}
	if _, err := fmt.Fprintf(out, "  accepted %d of %d decided (%.1f%%)\n", report.Accepted, report.Decided, report.Acceptance*100); err != nil {
		return err
	}
	for _, section := range []struct {
		title  string
		groups []trailStatsGroup
	}{
		{"By severity", report.BySeverity},
		{"By rule", report.ByRule},
		{"By agent", report.ByAgent},
	} {
		if len(section.groups) == 0 {
			continue
		}
		if _, err := fmt.Fprintf(out, "\n%s:\n", section.title); err != nil {
			return err
		}
		for _, g := range section.groups {
			if _, err := fmt.Fprintf(out, "  %-24s total %-3d accepted %d/%d (%.1f%%)  open %d\n",
				g.Key, g.Total, g.Accepted, g.Decided, g.Acceptance*100, g.Open); err != nil {
				return err
			}
		}
	}
	return nil
}
