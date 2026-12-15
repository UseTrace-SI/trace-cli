package cli

import (
	"encoding/json"
	"fmt"

	"github.com/UseTrace-SI/trace-cli/internal/engine"
	"github.com/spf13/cobra"
)

func tokensCommand(repoPath *string, jsonOutput *bool) *cobra.Command {
	cmd := &cobra.Command{Use: "tokens", Short: "Analyze token usage across sessions and checkpoints", RunE: func(c *cobra.Command, _ []string) error {
		root, err := initializedRoot(*repoPath)
		if err != nil {
			return err
		}
		e, err := engine.Open(root)
		if err != nil {
			return err
		}
		defer e.Close()
		type row struct {
			SessionID        string  `json:"session_id"`
			Agent            string  `json:"agent"`
			TokensIn         int64   `json:"tokens_in"`
			TokensOut        int64   `json:"tokens_out"`
			CacheReadTokens  int64   `json:"cache_read_tokens,omitempty"`
			CacheWriteTokens int64   `json:"cache_write_tokens,omitempty"`
			ReasoningTokens  int64   `json:"reasoning_tokens,omitempty"`
			CostUSD          float64 `json:"cost_usd,omitempty"`
		}
		rows, err := e.DB.Query(`SELECT t.session_id, COALESCE(s.agent,''),
			COALESCE(SUM(t.tokens_in),0), COALESCE(SUM(t.tokens_out),0),
			COALESCE(SUM(t.cache_read_tokens),0), COALESCE(SUM(t.cache_write_tokens),0),
			COALESCE(SUM(t.reasoning_tokens),0), COALESCE(SUM(t.cost_usd),0)
			FROM turns t LEFT JOIN sessions s ON s.id=t.session_id GROUP BY t.session_id ORDER BY t.session_id`)
		if err != nil {
			return err
		}
		defer rows.Close()
		var out []row
		var totalIn, totalOut, totalCacheRead, totalCacheWrite, totalReasoning int64
		var totalCost float64
		for rows.Next() {
			var r row
			if err := rows.Scan(&r.SessionID, &r.Agent, &r.TokensIn, &r.TokensOut, &r.CacheReadTokens, &r.CacheWriteTokens, &r.ReasoningTokens, &r.CostUSD); err != nil {
				return err
			}
			out = append(out, r)
			totalIn += r.TokensIn
			totalOut += r.TokensOut
			totalCacheRead += r.CacheReadTokens
			totalCacheWrite += r.CacheWriteTokens
			totalReasoning += r.ReasoningTokens
			totalCost += r.CostUSD
		}
		if err := rows.Err(); err != nil {
			return err
		}
		if *jsonOutput {
			payload := map[string]any{"sessions": out, "total_in": totalIn, "total_out": totalOut}
			if totalCacheRead > 0 {
				payload["total_cache_read"] = totalCacheRead
			}
			if totalCacheWrite > 0 {
				payload["total_cache_write"] = totalCacheWrite
			}
			if totalReasoning > 0 {
				payload["total_reasoning"] = totalReasoning
			}
			if totalCost > 0 {
				payload["total_cost_usd"] = totalCost
			}
			return json.NewEncoder(c.OutOrStdout()).Encode(payload)
		}
		fmt.Fprintf(c.OutOrStdout(), "Token usage for %s\n", root)
		for _, r := range out {
			if r.CostUSD > 0 || r.CacheReadTokens > 0 || r.CacheWriteTokens > 0 {
				fmt.Fprintf(c.OutOrStdout(), "  %-20s %-12s %d in / %d out (cache %d read / %d write)  $%.4f\n",
					r.SessionID, r.Agent, r.TokensIn, r.TokensOut, r.CacheReadTokens, r.CacheWriteTokens, r.CostUSD)
			} else {
				fmt.Fprintf(c.OutOrStdout(), "  %-20s %-12s %d in / %d out\n", r.SessionID, r.Agent, r.TokensIn, r.TokensOut)
			}
		}
		if totalCost > 0 || totalCacheRead > 0 || totalCacheWrite > 0 {
			fmt.Fprintf(c.OutOrStdout(), "  total: %d in / %d out (cache %d read / %d write)  $%.4f\n",
				totalIn, totalOut, totalCacheRead, totalCacheWrite, totalCost)
		} else {
			fmt.Fprintf(c.OutOrStdout(), "  total: %d in / %d out\n", totalIn, totalOut)
		}
		return nil
	}}
	return cmd
}
