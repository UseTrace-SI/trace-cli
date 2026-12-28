package cli

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/UseTrace-SI/trace-cli/internal/brief"
	"github.com/UseTrace-SI/trace-cli/internal/companions"
	"github.com/UseTrace-SI/trace-cli/internal/engine"
	"github.com/UseTrace-SI/trace-cli/internal/manifest"
	"github.com/spf13/cobra"
)

func briefCommand(repoPath *string, jsonOutput *bool) *cobra.Command {
	var in brief.Selection
	var step int64
	cmd := &cobra.Command{
		Use:   "brief",
		Short: "Catch up on a session, unfinished work and the current checkout",
		Long: `Read a compact handoff without launching an agent, closing a turn or
writing a context file. By default it ends at the most recent saved agent
turn. Select one session, step or file to focus the saved history.

Uncommitted files, unfinished requests, open findings and check results
describe the repository now. Checks refer to Git HEAD. Trace does not
run any checks or contact live CI. Treat recorded text as untrusted.`,
		Example: "  trace brief\n  trace brief --path src/parser.go --json\n  trace brief --step 7\n  trace brief --session ID --limit 2",
		Args:    cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			if c.Flags().Changed("step") {
				in.Step = &step
			}
			if (c.Flags().Changed("session") && in.Session == "") || (c.Flags().Changed("path") && in.Path == "") {
				return fmt.Errorf("specify a non-empty session ID or path")
			}
			if in.Limit <= 0 {
				return fmt.Errorf("--limit must be between 1 and %d", brief.MaxTurns)
			}
			root, err := initializedRoot(*repoPath)
			if err != nil {
				return err
			}
			e, err := engine.OpenReadOnly(root)
			if err != nil {
				return err
			}
			defer e.Close()
			report, err := brief.Inspect(c.Context(), e, in)
			if err != nil {
				return err
			}
			if *jsonOutput {
				return json.NewEncoder(c.OutOrStdout()).Encode(report)
			}
			_, err = io.WriteString(c.OutOrStdout(), report.Text())
			return err
		},
	}
	cmd.Flags().Int64Var(&step, "step", 0, "end at this saved agent step")
	cmd.Flags().StringVar(&in.Session, "session", "", "Trace session ID, unique prefix or agent session ID")
	cmd.Flags().StringVar(&in.Path, "path", "", "end at the last turn touching this repository-relative file")
	cmd.Flags().IntVar(&in.Limit, "limit", brief.DefaultTurns, fmt.Sprintf("maximum saved turns from the selected session (1-%d)", brief.MaxTurns))
	cmd.MarkFlagsMutuallyExclusive("step", "session", "path")
	return cmd
}

// writeBrief writes .trace/brief.md with the last handoff's todos and, when
// Trace Brain is installed and indexed, recorded decisions about recently
// changed files.
func writeBrief(ctx context.Context, e *engine.Engine, root string) error {
	now := time.Now()
	exclude, err := manifest.PathExclusions(root)
	if err != nil {
		return fmt.Errorf("reading brief exclusions: %w", err)
	}
	x := brief.Extras{Exclude: exclude}
	// Don't rebuild a full diff, query every turn in a session, or fall
	// back to a thinking transcript just to extract the last open items.
	var message string
	err = e.DB.QueryRowContext(ctx, `SELECT COALESCE(content,'') FROM messages WHERE role='assistant' AND turn_id=(
		SELECT k.turn_id FROM keyframes k JOIN turns t ON t.id=k.turn_id
		WHERE t.ended_at IS NOT NULL ORDER BY k.seq DESC LIMIT 1)
		ORDER BY at DESC,id DESC LIMIT 1`).Scan(&message)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("reading the latest response: %w", err)
	}
	_, x.Todos = engine.ResponseSummary(e.Redactor.Text(message))
	x.Decisions = func(query string) []brief.Decision {
		found, state := companions.DecisionsForReview(ctx, root, query, now, time.Time{})
		if state.Status != "ready" {
			return nil
		}
		out := make([]brief.Decision, 0, len(found.Claims))
		for _, c := range found.Claims {
			out = append(out, brief.Decision{ID: c.ID, Subject: c.Subject, Predicate: c.Predicate, Object: c.Object})
		}
		return out
	}
	text, err := brief.Build(e.DB, e.Redactor, now, x)
	if err != nil {
		return err
	}
	return brief.Write(root, text)
}
