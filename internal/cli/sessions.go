package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/UseTrace-SI/trace-cli/internal/engine"
	traceotel "github.com/UseTrace-SI/trace-cli/internal/otel"
	"github.com/UseTrace-SI/trace-cli/internal/textutil"
	"github.com/spf13/cobra"
)

type sessionSummary struct {
	ID        string `json:"id"`
	Agent     string `json:"agent"`
	StartedAt int64  `json:"started_at"`
	EndedAt   *int64 `json:"ended_at,omitempty"`
	TokensIn  int64  `json:"tokens_in"`
	TokensOut int64  `json:"tokens_out"`
}

func sessionsCommand(repoPath *string, jsonOutput *bool) *cobra.Command {
	var limit int
	var tree bool
	cmd := &cobra.Command{Use: "sessions", Short: "List recent recorded agent sessions", Args: cobra.NoArgs, RunE: func(c *cobra.Command, _ []string) error {
		if limit < 1 || limit > 200 {
			return fmt.Errorf("limit must be between 1 and 200")
		}
		root, err := initializedRoot(*repoPath)
		if err != nil {
			return err
		}
		e, err := engine.Open(root)
		if err != nil {
			return err
		}
		defer e.Close()
		if tree {
			trees, err := traceotel.BuildSessionTrees(c.Context(), e.DB.DB, "", limit)
			if err != nil {
				return err
			}
			if *jsonOutput {
				return json.NewEncoder(c.OutOrStdout()).Encode(map[string]any{"trees": trees})
			}
			if len(trees) == 0 {
				fmt.Fprintln(c.OutOrStdout(), "No sessions recorded yet.")
			}
			for _, n := range trees {
				if err := printSessionTree(c.OutOrStdout(), n, 0); err != nil {
					return err
				}
			}
			return nil
		}
		rows, err := e.DB.QueryContext(c.Context(), `WITH recent AS (
			SELECT id,agent,started_at,ended_at FROM sessions ORDER BY started_at DESC,id DESC LIMIT ?
		)
		SELECT s.id,s.agent,s.started_at,s.ended_at,COALESCE(SUM(t.tokens_in),0),COALESCE(SUM(t.tokens_out),0)
		FROM recent s LEFT JOIN turns t ON t.session_id=s.id
		GROUP BY s.id,s.agent,s.started_at,s.ended_at ORDER BY s.started_at DESC,s.id DESC`, limit)
		if err != nil {
			return fmt.Errorf("querying sessions: %w", err)
		}
		defer rows.Close()
		sessions := []sessionSummary{}
		for rows.Next() {
			var s sessionSummary
			if err := rows.Scan(&s.ID, &s.Agent, &s.StartedAt, &s.EndedAt, &s.TokensIn, &s.TokensOut); err != nil {
				return fmt.Errorf("reading session: %w", err)
			}
			sessions = append(sessions, s)
		}
		if err := rows.Err(); err != nil {
			return fmt.Errorf("reading sessions: %w", err)
		}
		if len(sessions) == 0 && !*jsonOutput {
			fmt.Fprintln(c.OutOrStdout(), "No sessions recorded yet.")
			return nil
		}
		if *jsonOutput {
			return json.NewEncoder(c.OutOrStdout()).Encode(map[string]any{"sessions": sessions})
		}
		for _, s := range sessions {
			if _, err := fmt.Fprintf(c.OutOrStdout(), "%s\t%s\t%s\n", s.ID, s.Agent, formatUnixMillis(s.StartedAt)); err != nil {
				return err
			}
		}
		return nil
	}}
	cmd.Flags().IntVar(&limit, "limit", 20, "maximum sessions to return (1–200)")
	cmd.Flags().BoolVar(&tree, "tree", false, "show parent-child subagent session hierarchy, rolled-up usage and stuck-loop warnings")
	return cmd
}

func printSessionTree(w io.Writer, n *traceotel.SessionNode, depth int) error {
	indent := strings.Repeat("  ", depth)
	prefix := ""
	if depth > 0 {
		prefix = "└─ "
	}
	extra := ""
	if n.SubtreeCostUSD > 0 {
		extra += fmt.Sprintf("\t$%.4f", n.SubtreeCostUSD)
	}
	if len(n.StuckLoops) > 0 {
		extra += fmt.Sprintf("\t[stuck-loop:%s x%d]", n.StuckLoops[0].ToolName, n.StuckLoops[0].Count)
	}
	if _, err := fmt.Fprintf(w, "%s%s%s\t%s\tturns=%d\ttokens=%d/%d%s\n",
		indent, prefix, n.ID, n.Agent, n.Turns, n.SubtreeTokensIn, n.SubtreeTokensOut, extra); err != nil {
		return err
	}
	for _, ch := range n.Children {
		if err := printSessionTree(w, ch, depth+1); err != nil {
			return err
		}
	}
	return nil
}

type turnSummary struct {
	ID        string `json:"id"`
	Step      int64  `json:"step,omitempty"`
	Prompt    string `json:"prompt"`
	Intent    string `json:"intent"`
	ToolCalls int    `json:"tool_calls"`
	StartedAt int64  `json:"started_at"`
	TokensIn  int64  `json:"tokens_in"`
	TokensOut int64  `json:"tokens_out"`
}

func turnsCommand(repoPath *string, jsonOutput *bool) *cobra.Command {
	var session string
	var limit int
	cmd := &cobra.Command{Use: "turns", Short: "List recent turns from a recorded session", Args: cobra.NoArgs, RunE: func(c *cobra.Command, _ []string) error {
		if session == "" {
			return fmt.Errorf("--session is required")
		}
		if limit < 1 || limit > 200 {
			return fmt.Errorf("limit must be between 1 and 200")
		}
		root, err := initializedRoot(*repoPath)
		if err != nil {
			return err
		}
		e, err := engine.Open(root)
		if err != nil {
			return err
		}
		defer e.Close()
		rows, err := e.DB.QueryContext(c.Context(), `SELECT id,COALESCE((SELECT MAX(k.seq) FROM keyframes k WHERE k.turn_id=t.id),0),
			COALESCE(prompt,''),
			CASE WHEN json_valid(tool_calls) THEN json_array_length(tool_calls) ELSE 0 END,
			started_at,COALESCE(tokens_in,0),COALESCE(tokens_out,0)
			FROM (SELECT * FROM turns WHERE session_id=? ORDER BY seq DESC LIMIT ?) t ORDER BY seq`, session, limit)
		if err != nil {
			return fmt.Errorf("querying turns: %w", err)
		}
		defer rows.Close()
		turns := []turnSummary{}
		redactor := e.Redactor
		for rows.Next() {
			var t turnSummary
			if err := rows.Scan(&t.ID, &t.Step, &t.Prompt, &t.ToolCalls, &t.StartedAt, &t.TokensIn, &t.TokensOut); err != nil {
				return fmt.Errorf("reading turn: %w", err)
			}
			t.Prompt = redactor.Text(t.Prompt)
			t.Intent = textutil.Intent(t.Prompt)
			t.Prompt = textutil.Truncate(t.Prompt, 240)
			turns = append(turns, t)
		}
		if err := rows.Err(); err != nil {
			return fmt.Errorf("reading turns: %w", err)
		}
		if *jsonOutput {
			return json.NewEncoder(c.OutOrStdout()).Encode(map[string]any{"turns": turns})
		}
		for _, t := range turns {
			if _, err := fmt.Fprintf(c.OutOrStdout(), "%s\t%d\t%s\n", t.ID, t.Step, t.Intent); err != nil {
				return err
			}
		}
		return nil
	}}
	cmd.Flags().StringVar(&session, "session", "", "exact recorded session ID")
	cmd.Flags().IntVar(&limit, "limit", 50, "maximum recent turns to return (1–200)")
	return cmd
}
