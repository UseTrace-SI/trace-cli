package otel

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

// StuckLoopThreshold is the consecutive identical tool-call count within a
// single turn that triggers a cognitive-deadlock warning (backed by empirical
// coding-agent failure research: Liu et al., arXiv:2509.13941).
const StuckLoopThreshold = 3

// SpanNode is one span inside a session's execution waterfall.
type SpanNode struct {
	SpanID       string         `json:"span_id"`
	TraceID      string         `json:"trace_id"`
	ParentSpanID string         `json:"parent_span_id,omitempty"`
	TurnID       string         `json:"turn_id,omitempty"`
	Kind         int            `json:"kind"`
	Name         string         `json:"name"`
	Operation    string         `json:"operation"`
	StatusCode   int            `json:"status_code"`
	StartMs      int64          `json:"start_ms"`
	EndMs        int64          `json:"end_ms"`
	DurationMs   int64          `json:"duration_ms"`
	Attrs        map[string]any `json:"attrs,omitempty"`
}

// StuckLoopWarning flags a repeated consecutive tool-call sequence in a turn.
type StuckLoopWarning struct {
	SessionID string `json:"session_id"`
	TurnID    string `json:"turn_id"`
	ToolName  string `json:"tool_name"`
	Count     int    `json:"count"`
}

// SessionNode represents a session and its descendant subagent sessions with
// rolled-up usage, cost, spans and stuck-loop warnings.
type SessionNode struct {
	ID                     string             `json:"id"`
	Agent                  string             `json:"agent"`
	AgentSessionID         string             `json:"agent_session_id,omitempty"`
	ParentSessionID        string             `json:"parent_session_id,omitempty"`
	StartedAt              int64              `json:"started_at"`
	EndedAt                *int64             `json:"ended_at,omitempty"`
	DurationMs             int64              `json:"duration_ms"`
	Turns                  int                `json:"turns"`
	TokensIn               int64              `json:"tokens_in"`
	TokensOut              int64              `json:"tokens_out"`
	CacheReadTokens        int64              `json:"cache_read_tokens,omitempty"`
	CacheWriteTokens       int64              `json:"cache_write_tokens,omitempty"`
	ReasoningTokens        int64              `json:"reasoning_tokens,omitempty"`
	CostUSD                float64            `json:"cost_usd,omitempty"`
	SubtreeTokensIn        int64              `json:"subtree_tokens_in"`
	SubtreeTokensOut       int64              `json:"subtree_tokens_out"`
	SubtreeCacheReadTokens int64              `json:"subtree_cache_read_tokens,omitempty"`
	SubtreeCostUSD         float64            `json:"subtree_cost_usd,omitempty"`
	Spans                  []SpanNode         `json:"spans,omitempty"`
	StuckLoops             []StuckLoopWarning `json:"stuck_loops,omitempty"`
	Children               []*SessionNode     `json:"children,omitempty"`
}

// BuildSessionTrees constructs parent->child subagent trees with span
// waterfalls and stuck-loop detection. If rootSessionID is non-empty, only
// that session's subtree is returned.
func BuildSessionTrees(ctx context.Context, db *sql.DB, rootSessionID string, limit int) ([]*SessionNode, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if limit <= 0 {
		limit = 50
	}
	var (
		query string
		args  []any
	)
	if rootSessionID != "" {
		query = `WITH RECURSIVE seed AS (
			SELECT id, COALESCE(agent_sid, '') AS agent_sid, 0 AS depth, ',' || id || ',' AS path
			FROM sessions
			WHERE id = ? OR (COALESCE(agent_sid, '') != '' AND agent_sid = ?)
			ORDER BY CASE WHEN id = ? THEN 0 ELSE 1 END, started_at DESC, id DESC
			LIMIT 1
		),
		tree(id, agent_sid, depth, path) AS (
			SELECT id, agent_sid, depth, path FROM seed
			UNION ALL
			SELECT c.id, COALESCE(c.agent_sid, ''), t.depth + 1, t.path || c.id || ','
			FROM sessions c
			JOIN tree t ON COALESCE(c.parent_session_id, '') != ''
				AND (c.parent_session_id = t.id OR (t.agent_sid != '' AND c.parent_session_id = t.agent_sid))
			WHERE t.depth < 32 AND instr(t.path, ',' || c.id || ',') = 0
		),
		selected(id) AS (SELECT DISTINCT id FROM tree)
		SELECT s.id, COALESCE(s.agent,''), COALESCE(s.agent_sid,''), COALESCE(s.parent_session_id,''),
			s.started_at, s.ended_at,
			COUNT(t.id),
			COALESCE(SUM(t.tokens_in),0),
			COALESCE(SUM(t.tokens_out),0),
			COALESCE(SUM(t.cache_read_tokens),0),
			COALESCE(SUM(t.cache_write_tokens),0),
			COALESCE(SUM(t.reasoning_tokens),0),
			COALESCE(SUM(t.cost_usd),0)
		FROM selected sel
		JOIN sessions s ON s.id = sel.id
		LEFT JOIN turns t ON t.session_id = s.id
		GROUP BY s.id, s.agent, s.agent_sid, s.parent_session_id, s.started_at, s.ended_at
		ORDER BY s.started_at DESC, s.id DESC`
		args = []any{rootSessionID, rootSessionID, rootSessionID}
	} else {
		query = `WITH RECURSIVE roots AS (
			SELECT r.id, COALESCE(r.agent_sid, '') AS agent_sid, 0 AS depth, ',' || r.id || ',' AS path
			FROM sessions r
			WHERE COALESCE(r.parent_session_id, '') = ''
			   OR NOT EXISTS (
				   SELECT 1 FROM sessions p
				   WHERE p.id != r.id
				     AND (p.id = r.parent_session_id OR (COALESCE(p.agent_sid, '') != '' AND p.agent_sid = r.parent_session_id))
			   )
			ORDER BY r.started_at DESC, r.id DESC
			LIMIT ?
		),
		tree(id, agent_sid, depth, path) AS (
			SELECT id, agent_sid, depth, path FROM roots
			UNION ALL
			SELECT c.id, COALESCE(c.agent_sid, ''), t.depth + 1, t.path || c.id || ','
			FROM sessions c
			JOIN tree t ON COALESCE(c.parent_session_id, '') != ''
				AND (c.parent_session_id = t.id OR (t.agent_sid != '' AND c.parent_session_id = t.agent_sid))
			WHERE t.depth < 32 AND instr(t.path, ',' || c.id || ',') = 0
		),
		selected(id) AS (SELECT DISTINCT id FROM tree)
		SELECT s.id, COALESCE(s.agent,''), COALESCE(s.agent_sid,''), COALESCE(s.parent_session_id,''),
			s.started_at, s.ended_at,
			COUNT(t.id),
			COALESCE(SUM(t.tokens_in),0),
			COALESCE(SUM(t.tokens_out),0),
			COALESCE(SUM(t.cache_read_tokens),0),
			COALESCE(SUM(t.cache_write_tokens),0),
			COALESCE(SUM(t.reasoning_tokens),0),
			COALESCE(SUM(t.cost_usd),0)
		FROM selected sel
		JOIN sessions s ON s.id = sel.id
		LEFT JOIN turns t ON t.session_id = s.id
		GROUP BY s.id, s.agent, s.agent_sid, s.parent_session_id, s.started_at, s.ended_at
		ORDER BY s.started_at DESC, s.id DESC`
		args = []any{limit}
	}
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("querying session trees: %w", err)
	}
	defer rows.Close()

	byID := map[string]*SessionNode{}
	byAgentSID := map[string]*SessionNode{}
	var all []*SessionNode
	for rows.Next() {
		n := &SessionNode{}
		var ended sql.NullInt64
		if err := rows.Scan(&n.ID, &n.Agent, &n.AgentSessionID, &n.ParentSessionID,
			&n.StartedAt, &ended, &n.Turns, &n.TokensIn, &n.TokensOut,
			&n.CacheReadTokens, &n.CacheWriteTokens, &n.ReasoningTokens, &n.CostUSD); err != nil {
			return nil, fmt.Errorf("scanning session tree row: %w", err)
		}
		if ended.Valid {
			v := ended.Int64
			n.EndedAt = &v
			if v >= n.StartedAt {
				n.DurationMs = v - n.StartedAt
			}
		}
		byID[n.ID] = n
		if n.AgentSessionID != "" {
			if _, exists := byAgentSID[n.AgentSessionID]; !exists {
				byAgentSID[n.AgentSessionID] = n
			}
		}
		all = append(all, n)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	// Attach spans only for the selected sessions and detect stuck tool loops.
	if len(all) > 0 {
		const chunkSize = 500
		for start := 0; start < len(all); start += chunkSize {
			batch := all[start:min(start+chunkSize, len(all))]
			placeholders := strings.Repeat("?,", len(batch))
			placeholders = placeholders[:len(placeholders)-1]
			spanArgs := make([]any, len(batch))
			for i, n := range batch {
				spanArgs[i] = n.ID
			}
			spanRows, err := db.QueryContext(ctx,
				`SELECT span_id, trace_id, parent_span_id, session_id, turn_id, kind, name, operation, status_code, start_ms, end_ms, attrs_json
				FROM spans WHERE session_id IN (`+placeholders+`) ORDER BY start_ms ASC, span_id ASC`,
				spanArgs...,
			)
			if err != nil {
				if ctx.Err() != nil {
					return nil, ctx.Err()
				}
				break
			}
			for spanRows.Next() {
				var sn SpanNode
				var sid, attrsRaw string
				if err := spanRows.Scan(&sn.SpanID, &sn.TraceID, &sn.ParentSpanID, &sid, &sn.TurnID,
					&sn.Kind, &sn.Name, &sn.Operation, &sn.StatusCode, &sn.StartMs, &sn.EndMs, &attrsRaw); err != nil {
					spanRows.Close()
					return nil, err
				}
				if sn.EndMs >= sn.StartMs {
					sn.DurationMs = sn.EndMs - sn.StartMs
				}
				if attrsRaw != "" {
					var attrs map[string]any
					if json.Unmarshal([]byte(attrsRaw), &attrs) == nil {
						sn.Attrs = attrs
					}
				}
				if node, ok := byID[sid]; ok {
					node.Spans = append(node.Spans, sn)
				}
			}
			scanErr := spanRows.Err()
			spanRows.Close()
			if scanErr != nil {
				return nil, scanErr
			}
		}
	}

	for _, n := range all {
		n.StuckLoops = detectStuckLoops(n.ID, n.Spans)
	}

	// Link children to parents while preventing cycles.
	attached := map[string]bool{}
	for _, n := range all {
		if n.ParentSessionID == "" {
			continue
		}
		parent := byID[n.ParentSessionID]
		if parent == nil {
			parent = byAgentSID[n.ParentSessionID]
		}
		if parent == nil || parent.ID == n.ID || createsCycle(parent, n.ID, byID, byAgentSID) {
			continue
		}
		n.ParentSessionID = parent.ID
		parent.Children = append(parent.Children, n)
		attached[n.ID] = true
	}

	for _, n := range all {
		sort.Slice(n.Children, func(i, j int) bool {
			if n.Children[i].StartedAt != n.Children[j].StartedAt {
				return n.Children[i].StartedAt < n.Children[j].StartedAt
			}
			return n.Children[i].ID < n.Children[j].ID
		})
	}

	var roots []*SessionNode
	if rootSessionID != "" {
		root := byID[rootSessionID]
		if root == nil {
			root = byAgentSID[rootSessionID]
		}
		if root == nil {
			return []*SessionNode{}, nil
		}
		rollupSubtree(root)
		return []*SessionNode{root}, nil
	}
	for _, n := range all {
		if !attached[n.ID] {
			rollupSubtree(n)
			roots = append(roots, n)
			if len(roots) >= limit {
				break
			}
		}
	}
	if roots == nil {
		roots = []*SessionNode{}
	}
	return roots, nil
}

func createsCycle(parent *SessionNode, childID string, byID, byAgentSID map[string]*SessionNode) bool {
	seen := map[string]bool{childID: true}
	cur := parent
	for cur != nil {
		if seen[cur.ID] {
			return true
		}
		seen[cur.ID] = true
		if cur.ParentSessionID == "" {
			return false
		}
		next := byID[cur.ParentSessionID]
		if next == nil {
			next = byAgentSID[cur.ParentSessionID]
		}
		cur = next
	}
	return false
}

func rollupSubtree(n *SessionNode) {
	n.SubtreeTokensIn = n.TokensIn
	n.SubtreeTokensOut = n.TokensOut
	n.SubtreeCacheReadTokens = n.CacheReadTokens
	n.SubtreeCostUSD = n.CostUSD
	for _, ch := range n.Children {
		rollupSubtree(ch)
		n.SubtreeTokensIn += ch.SubtreeTokensIn
		n.SubtreeTokensOut += ch.SubtreeTokensOut
		n.SubtreeCacheReadTokens += ch.SubtreeCacheReadTokens
		n.SubtreeCostUSD += ch.SubtreeCostUSD
	}
}

func detectStuckLoops(sessionID string, spans []SpanNode) []StuckLoopWarning {
	var warnings []StuckLoopWarning
	var prevTurn, prevTool string
	run := 0
	flush := func() {
		if run >= StuckLoopThreshold && prevTool != "" {
			warnings = append(warnings, StuckLoopWarning{
				SessionID: sessionID,
				TurnID:    prevTurn,
				ToolName:  prevTool,
				Count:     run,
			})
		}
	}
	for _, sp := range spans {
		if sp.Operation != "execute_tool" {
			continue
		}
		tool, _ := sp.Attrs["gen_ai.tool.name"].(string)
		if tool == "" {
			continue
		}
		if sp.TurnID == prevTurn && tool == prevTool {
			run++
		} else {
			flush()
			prevTurn = sp.TurnID
			prevTool = tool
			run = 1
		}
	}
	flush()
	return warnings
}
