package attribution

import (
	"database/sql"
	"fmt"
	"math"
	"sort"
)

// AgentSummary aggregates local recorded activity and token/cost totals for
// one coding agent.
type AgentSummary struct {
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

// LocalSummary summarizes local per-agent attribution across sessions, turns,
// and operations.
type LocalSummary struct {
	AttributedOps   int64          `json:"attributed_ops"`
	UnattributedOps int64          `json:"unattributed_ops"`
	AgentFiles      int64          `json:"agent_files"`
	TotalFiles      int64          `json:"total_files"`
	AIPercent       float64        `json:"ai_percent"`
	ByAgent         []AgentSummary `json:"by_agent"`
}

// SummarizeLocal computes local per-agent attribution metrics from db.
func SummarizeLocal(db *sql.DB) (*LocalSummary, error) {
	summary := &LocalSummary{ByAgent: []AgentSummary{}}
	byAgent := map[string]*AgentSummary{}
	ensure := func(agent string) *AgentSummary {
		a, ok := byAgent[agent]
		if !ok {
			a = &AgentSummary{Agent: agent}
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
