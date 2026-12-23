package cli

import (
	"encoding/json"
	"fmt"

	"github.com/UseTrace-SI/trace-cli/internal/engine"
	"github.com/UseTrace-SI/trace-cli/internal/textutil"
	"github.com/spf13/cobra"
)

// sessionIntent is one session's latest recorded intent, as `session
// intents` reports it: what each session is working on, in one line.
type sessionIntent struct {
	SessionID string `json:"session_id"`
	Agent     string `json:"agent"`
	Active    bool   `json:"active"`
	StartedAt int64  `json:"started_at"`
	Intent    string `json:"intent"`
}

// sessionCommand groups the commands about one agent session. The flat
// `trace sessions`, `trace turns` and `trace resume` commands remain.
func sessionCommand(repoPath *string, jsonOutput *bool) *cobra.Command {
	cmd := &cobra.Command{Use: "session", Short: "List, inspect, continue or attach agent sessions"}
	cmd.AddCommand(under(sessionsCommand(repoPath, jsonOutput), "list", ""), sessionInfoCommand(repoPath, jsonOutput),
		sessionCurrentCommand(repoPath, jsonOutput), sessionTokensCommand(repoPath, jsonOutput), sessionStopCommand(repoPath, jsonOutput),
		sessionAttachCommand(repoPath, jsonOutput), sessionIntentsCommand(repoPath, jsonOutput), resumeCommand(repoPath, jsonOutput))
	return cmd
}

// sessionIntentsCommand lists the latest turn intent for each recorded
// session, most recently active first. Active sessions (no ended_at) come
// first when --active-only is set; otherwise every session with a prompt.
func sessionIntentsCommand(repoPath *string, jsonOutput *bool) *cobra.Command {
	var limit int
	var activeOnly bool
	cmd := &cobra.Command{
		Use:   "intents",
		Short: "Show the latest recorded intent for each session",
		Args:  cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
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
			// Latest turn per session, via the session's max seq.
			query := `SELECT s.id, s.agent, s.started_at, s.ended_at IS NULL, COALESCE(t.prompt, '')
				FROM sessions s
				LEFT JOIN turns t ON t.id = (SELECT id FROM turns WHERE session_id = s.id ORDER BY seq DESC LIMIT 1)`
			if activeOnly {
				query += " WHERE s.ended_at IS NULL"
			}
			query += " ORDER BY s.ended_at IS NULL DESC, s.started_at DESC LIMIT ?"
			rows, err := e.DB.QueryContext(c.Context(), query, limit)
			if err != nil {
				return fmt.Errorf("querying session intents: %w", err)
			}
			defer rows.Close()
			intents := []sessionIntent{}
			for rows.Next() {
				var intent sessionIntent
				var prompt string
				if err := rows.Scan(&intent.SessionID, &intent.Agent, &intent.StartedAt, &intent.Active, &prompt); err != nil {
					return fmt.Errorf("reading session intent: %w", err)
				}
				intent.Intent = textutil.Intent(e.Redactor.Text(prompt))
				if intent.Intent == "" {
					continue
				}
				intents = append(intents, intent)
			}
			if err := rows.Err(); err != nil {
				return fmt.Errorf("reading session intents: %w", err)
			}
			if *jsonOutput {
				return json.NewEncoder(c.OutOrStdout()).Encode(map[string]any{"intents": intents})
			}
			if len(intents) == 0 {
				_, err = fmt.Fprintln(c.OutOrStdout(), "No recorded session intents.")
				return err
			}
			for _, intent := range intents {
				state := "done"
				if intent.Active {
					state = "active"
				}
				if _, err := fmt.Fprintf(c.OutOrStdout(), "%s\t%s\t%s\t%s\n", intent.SessionID, intent.Agent, state, intent.Intent); err != nil {
					return err
				}
			}
			return nil
		},
	}
	cmd.Flags().IntVar(&limit, "limit", 20, "maximum sessions to return (1–200)")
	cmd.Flags().BoolVar(&activeOnly, "active-only", false, "only sessions that have not ended")
	return cmd
}
