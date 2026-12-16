package cli

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"

	"github.com/UseTrace-SI/trace-cli/internal/attribution"
	"github.com/UseTrace-SI/trace-cli/internal/engine"
	"github.com/UseTrace-SI/trace-cli/internal/repo"
	"github.com/spf13/cobra"
)

type attributionSummary = attribution.LocalSummary

type statsReport struct {
	Root             string              `json:"root"`
	Sessions         int64               `json:"sessions"`
	Turns            int64               `json:"turns"`
	Keyframes        int64               `json:"keyframes"`
	Ops              int64               `json:"ops"`
	Messages         int64               `json:"messages"`
	Commits          int64               `json:"commits"`
	Agents           map[string]int64    `json:"agents"`
	OldestStep       int64               `json:"oldest_step,omitempty"`
	NewestStep       int64               `json:"newest_step,omitempty"`
	StorageBytes     int64               `json:"storage_bytes"`
	TokensIn         int64               `json:"tokens_in"`
	TokensOut        int64               `json:"tokens_out"`
	CacheReadTokens  int64               `json:"cache_read_tokens,omitempty"`
	CacheWriteTokens int64               `json:"cache_write_tokens,omitempty"`
	ReasoningTokens  int64               `json:"reasoning_tokens,omitempty"`
	CostUSD          float64             `json:"cost_usd,omitempty"`
	Attribution      *attributionSummary `json:"attribution,omitempty"`
}

func computeAttribution(db *sql.DB) (*attributionSummary, error) {
	return attribution.SummarizeLocal(db)
}

func statsCommand(repoPath *string, jsonOutput *bool) *cobra.Command {
	var aiAttribution bool
	cmd := &cobra.Command{Use: "stats", Short: "Summarize local Trace history", RunE: func(c *cobra.Command, _ []string) error {
		root, err := initializedRoot(*repoPath)
		if err != nil {
			return err
		}
		e, err := engine.Open(root)
		if err != nil {
			return err
		}
		defer e.Close()
		report := statsReport{Root: root, Agents: map[string]int64{}}
		counts := []struct {
			table string
			dest  *int64
		}{
			{"sessions", &report.Sessions},
			{"turns", &report.Turns},
			{"keyframes", &report.Keyframes},
			{"ops", &report.Ops},
			{"messages", &report.Messages},
			{"commits", &report.Commits},
		}
		for _, item := range counts {
			if err := e.DB.QueryRow("SELECT COUNT(*) FROM " + item.table).Scan(item.dest); err != nil {
				return fmt.Errorf("counting %s: %w", item.table, err)
			}
		}
		rows, err := e.DB.Query("SELECT agent, COUNT(*) FROM sessions GROUP BY agent")
		if err != nil {
			return fmt.Errorf("counting agents: %w", err)
		}
		for rows.Next() {
			var agent string
			var n int64
			if err := rows.Scan(&agent, &n); err != nil {
				rows.Close()
				return err
			}
			report.Agents[agent] = n
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return err
		}
		rows.Close()
		if err := e.DB.QueryRow("SELECT COALESCE(MIN(seq),0),COALESCE(MAX(seq),0) FROM keyframes").Scan(&report.OldestStep, &report.NewestStep); err != nil {
			return fmt.Errorf("reading step range: %w", err)
		}
		if err := e.DB.QueryRow(`SELECT COALESCE(SUM(tokens_in),0),COALESCE(SUM(tokens_out),0),
			COALESCE(SUM(cache_read_tokens),0),COALESCE(SUM(cache_write_tokens),0),
			COALESCE(SUM(reasoning_tokens),0),COALESCE(SUM(cost_usd),0) FROM turns`).
			Scan(&report.TokensIn, &report.TokensOut, &report.CacheReadTokens, &report.CacheWriteTokens, &report.ReasoningTokens, &report.CostUSD); err != nil {
			return fmt.Errorf("reading token totals: %w", err)
		}
		if aiAttribution {
			attr, err := computeAttribution(e.DB.DB)
			if err != nil {
				return err
			}
			report.Attribution = attr
		}
		// storage size
		traceDir := repo.TraceDir(root)
		filepath.Walk(traceDir, func(_ string, info os.FileInfo, err error) error {
			if err == nil && !info.IsDir() {
				report.StorageBytes += info.Size()
			}
			return nil
		})
		if *jsonOutput {
			return json.NewEncoder(c.OutOrStdout()).Encode(report)
		}
		if _, err := fmt.Fprintf(c.OutOrStdout(), "Trace stats for %s\n", root); err != nil {
			return err
		}
		if _, err := fmt.Fprintf(c.OutOrStdout(), "  sessions:   %d\n  turns:      %d\n  keyframes:  %d\n  ops:        %d\n  messages:   %d\n  commits:    %d\n  tokens:     %d in / %d out\n", report.Sessions, report.Turns, report.Keyframes, report.Ops, report.Messages, report.Commits, report.TokensIn, report.TokensOut); err != nil {
			return err
		}
		if report.CostUSD > 0 || report.CacheReadTokens > 0 || report.CacheWriteTokens > 0 {
			if _, err := fmt.Fprintf(c.OutOrStdout(), "  cost:       $%.4f (cache %d read / %d write)\n", report.CostUSD, report.CacheReadTokens, report.CacheWriteTokens); err != nil {
				return err
			}
		}
		if len(report.Agents) > 0 {
			if _, err := fmt.Fprintln(c.OutOrStdout(), "  agents:"); err != nil {
				return err
			}
			agentNames := make([]string, 0, len(report.Agents))
			for agent := range report.Agents {
				agentNames = append(agentNames, agent)
			}
			sort.Strings(agentNames)
			for _, agent := range agentNames {
				if _, err := fmt.Fprintf(c.OutOrStdout(), "    %-12s %d\n", agent, report.Agents[agent]); err != nil {
					return err
				}
			}
		}
		if report.NewestStep > 0 {
			if _, err := fmt.Fprintf(c.OutOrStdout(), "  steps:      %d..%d\n", report.OldestStep, report.NewestStep); err != nil {
				return err
			}
		}
		if _, err := fmt.Fprintf(c.OutOrStdout(), "  storage:    %d bytes\n", report.StorageBytes); err != nil {
			return err
		}
		if report.Attribution != nil {
			a := report.Attribution
			if _, err := fmt.Fprintf(c.OutOrStdout(), "  ai attribution:\n    agent ops:  %d / %d (%.1f%%)\n    files:      %d agent-touched / %d total\n",
				a.AttributedOps, a.AttributedOps+a.UnattributedOps, a.AIPercent, a.AgentFiles, a.TotalFiles); err != nil {
				return err
			}
			for _, ag := range a.ByAgent {
				if _, err := fmt.Fprintf(c.OutOrStdout(), "    %-12s %d sessions, %d turns, %d ops, %d files (%d in / %d out tokens)\n",
					ag.Agent, ag.Sessions, ag.Turns, ag.Ops, ag.FilesTouched, ag.TokensIn, ag.TokensOut); err != nil {
					return err
				}
			}
		}
		return nil
	}}
	cmd.Flags().BoolVar(&aiAttribution, "ai-attribution", false, "include local per-agent code attribution summary")
	return cmd
}
