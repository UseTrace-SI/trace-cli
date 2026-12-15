package cli

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"

	"github.com/UseTrace-SI/trace-cli/internal/engine"
	"github.com/UseTrace-SI/trace-cli/internal/repo"
	"github.com/spf13/cobra"
)

type agentAttribution struct {
	Agent            string  `json:"agent"`
	Sessions         int64   `json:"sessions"`
	Turns            int64   `json:"turns"`
	Ops              int64   `json:"ops"`
	FilesTouched     int64   `json:"files_touched"`
	TokensIn         int64   `json:"tokens_in"`
	TokensOut        int64   `json:"tokens_out"`
	CacheReadTokens  int64   `json:"cache_read_tokens,omitempty"`
	CacheWriteTokens int64   `json:"cache_write_tokens,omitempty"`
	ReasoningTokens  int64   `json:"reasoning_tokens,omitempty"`
	CostUSD          float64 `json:"cost_usd,omitempty"`
}

type attributionSummary struct {
	AttributedOps   int64              `json:"attributed_ops"`
	UnattributedOps int64              `json:"unattributed_ops"`
	AgentFiles      int64              `json:"agent_files"`
	TotalFiles      int64              `json:"total_files"`
	AIPercent       float64            `json:"ai_percent"`
	ByAgent         []agentAttribution `json:"by_agent"`
}

type statsReport struct {
	Root         string              `json:"root"`
	Sessions     int64               `json:"sessions"`
	Turns        int64               `json:"turns"`
	Keyframes    int64               `json:"keyframes"`
	Ops          int64               `json:"ops"`
	Messages     int64               `json:"messages"`
	Commits      int64               `json:"commits"`
	Agents       map[string]int64    `json:"agents"`
	OldestStep   int64               `json:"oldest_step,omitempty"`
	NewestStep   int64               `json:"newest_step,omitempty"`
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
	summary := &attributionSummary{ByAgent: []agentAttribution{}}
	byAgent := map[string]*agentAttribution{}
	ensure := func(agent string) *agentAttribution {
		a, ok := byAgent[agent]
		if !ok {
			a = &agentAttribution{Agent: agent}
			byAgent[agent] = a
		}
		return a
	}

	sRows, err := db.Query("SELECT agent, COUNT(*) FROM sessions WHERE COALESCE(agent,'')!='' GROUP BY agent")
	if err != nil {
		return nil, fmt.Errorf("querying agent sessions: %w", err)
	}
	for sRows.Next() {
		var agent string
		var n int64
		if err := sRows.Scan(&agent, &n); err != nil {
			sRows.Close()
			return nil, err
		}
		ensure(agent).Sessions = n
	}
	if err := sRows.Err(); err != nil {
		sRows.Close()
		return nil, err
	}
	sRows.Close()

	tRows, err := db.Query(`SELECT s.agent, COUNT(t.id),
		COALESCE(SUM(t.tokens_in),0), COALESCE(SUM(t.tokens_out),0),
		COALESCE(SUM(t.cache_read_tokens),0), COALESCE(SUM(t.cache_write_tokens),0),
		COALESCE(SUM(t.reasoning_tokens),0), COALESCE(SUM(t.cost_usd),0)
		FROM turns t JOIN sessions s ON s.id=t.session_id
		WHERE COALESCE(s.agent,'')!='' GROUP BY s.agent`)
	if err != nil {
		return nil, fmt.Errorf("querying agent turns: %w", err)
	}
	for tRows.Next() {
		var agent string
		var turns, tin, tout, cread, cwrite, reas int64
		var cost float64
		if err := tRows.Scan(&agent, &turns, &tin, &tout, &cread, &cwrite, &reas, &cost); err != nil {
			tRows.Close()
			return nil, err
		}
		a := ensure(agent)
		a.Turns = turns
		a.TokensIn = tin
		a.TokensOut = tout
		a.CacheReadTokens = cread
		a.CacheWriteTokens = cwrite
		a.ReasoningTokens = reas
		a.CostUSD = cost
	}
	if err := tRows.Err(); err != nil {
		tRows.Close()
		return nil, err
	}
	tRows.Close()

	oRows, err := db.Query(`SELECT COALESCE(s.agent,''), COUNT(o.id), COUNT(DISTINCT CASE WHEN o.path!='' THEN o.path END)
		FROM ops o
		LEFT JOIN turns t ON t.id=o.turn_id
		LEFT JOIN sessions s ON s.id=COALESCE(t.session_id, o.session_id)
		GROUP BY COALESCE(s.agent,'')`)
	if err != nil {
		return nil, fmt.Errorf("querying op attribution: %w", err)
	}
	for oRows.Next() {
		var agent string
		var opsCount, filesCount int64
		if err := oRows.Scan(&agent, &opsCount, &filesCount); err != nil {
			oRows.Close()
			return nil, err
		}
		if agent == "" {
			summary.UnattributedOps += opsCount
		} else {
			summary.AttributedOps += opsCount
			a := ensure(agent)
			a.Ops = opsCount
			a.FilesTouched = filesCount
		}
	}
	if err := oRows.Err(); err != nil {
		oRows.Close()
		return nil, err
	}
	oRows.Close()

	if err := db.QueryRow("SELECT COUNT(DISTINCT path) FROM ops WHERE path!=''").Scan(&summary.TotalFiles); err != nil {
		return nil, fmt.Errorf("counting total files: %w", err)
	}
	if err := db.QueryRow(`SELECT COUNT(DISTINCT o.path)
		FROM ops o
		LEFT JOIN turns t ON t.id=o.turn_id
		LEFT JOIN sessions s ON s.id=COALESCE(t.session_id, o.session_id)
		WHERE o.path!='' AND COALESCE(s.agent,'')!=''`).Scan(&summary.AgentFiles); err != nil {
		return nil, fmt.Errorf("counting agent files: %w", err)
	}

	totalOps := summary.AttributedOps + summary.UnattributedOps
	if totalOps > 0 {
		summary.AIPercent = math.Round(float64(summary.AttributedOps)*1000/float64(totalOps)) / 10
	}

	names := make([]string, 0, len(byAgent))
	for name := range byAgent {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		summary.ByAgent = append(summary.ByAgent, *byAgent[name])
	}
	return summary, nil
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
			for agent, n := range report.Agents {
				if _, err := fmt.Fprintf(c.OutOrStdout(), "    %-12s %d\n", agent, n); err != nil {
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
