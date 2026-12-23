package cli

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"github.com/UseTrace-SI/trace-cli/internal/attribution"
	"github.com/UseTrace-SI/trace-cli/internal/explain"
	"github.com/UseTrace-SI/trace-cli/internal/notesig"
	"github.com/UseTrace-SI/trace-cli/internal/repo"
	"github.com/UseTrace-SI/trace-cli/internal/syncclient"
	"github.com/spf13/cobra"
)

func explainCommand(repoPath *string, jsonOutput *bool) *cobra.Command {
	var rev string
	var conversation, fetch, imported bool
	cmd := &cobra.Command{
		Use:   "explain <file:line | GitHub address>",
		Short: "Show why a line is there: author, request, change, callers, tests, checks and how to undo it",
		Long: `Explain joins what is known about one line: who wrote it and how sure that is,
what the agent was asked to do, the edit that added it, the commit, who uses
the code, which tests reach it and whether they passed, open findings, and how
to take the change back. What is not known is listed with the reason.

The line is FILE:LINE in this checkout or, with --rev, in a commit. The address
of a line on GitHub works too: from a file, a commit or a pull request. Without
--fetch nothing is downloaded. With it, a missing commit and the repository's
Trace notes are fetched from the remote; no branch moves.

In a clone without Trace history the answer comes from Trace notes, Git and
Trace Graph. The conversation is never shown unless --conversation asks for it,
and only on the computer that has it.`,
		Example: "  trace explain src/auth.py:42\n  trace explain src/auth.py:42 --rev main\n  trace explain 'https://github.com/OWNER/REPO/blob/COMMIT/src/auth.py#L42' --fetch",
		Args:    cobra.ExactArgs(1), SilenceUsage: true,
		RunE: func(c *cobra.Command, args []string) error {
			target, err := explain.ParseTarget(args[0])
			if err != nil {
				return err
			}
			if target.Link != nil && rev != "" {
				return errors.New("the address names a commit already; leave out --rev")
			}
			target.Rev = rev
			root, err := rootFromFlag(*repoPath)
			if err != nil {
				return err
			}
			ctx := c.Context()
			target, notes, err := target.Resolve(ctx, root, fetch)
			if err != nil {
				return err
			}
			trust, _ := notesig.RepositoryTrust(root)
			src, err := explain.Open(ctx, root, trust, c.ErrOrStderr(), true)
			if err != nil {
				return err
			}
			defer src.Close()
			place, err := explain.Find(ctx, root, currentDir(), target)
			if err != nil {
				return err
			}
			if imported {
				src.Notes |= attribution.Imported
			}
			answer, err := src.Explain(ctx, place, explain.Options{Conversation: conversation, Notes: notes, TurnURL: turnURL(ctx, root, src.Engine.DB.DB)})
			if err != nil {
				return err
			}
			if *jsonOutput {
				enc := json.NewEncoder(c.OutOrStdout())
				enc.SetEscapeHTML(false)
				return enc.Encode(answer)
			}
			_, err = io.WriteString(c.OutOrStdout(), answer.Text())
			return err
		},
	}
	cmd.Flags().StringVar(&rev, "rev", "", "explain the line in this commit, branch or tag")
	cmd.Flags().BoolVar(&conversation, "conversation", false, fmt.Sprintf("include the turn's messages, at most %d", explain.MaxMessages))
	cmd.Flags().BoolVar(&fetch, "fetch", false, "get a missing commit and the Trace notes from the remote")
	cmd.Flags().BoolVar(&imported, "with-imported", false, "where Trace does not know the author, use imported Git AI notes and Agent Trace records")
	return cmd
}

// turnURL knows the dashboard's page for each turn that was uploaded. It asks
// only what this checkout recorded about its uploads.
func turnURL(ctx context.Context, root string, db *sql.DB) func(session, turn string) string {
	return func(session, turn string) string {
		cfg, err := readSyncConfig(root)
		if err != nil {
			return ""
		}
		state, err := syncclient.ReadState(ctx, db, repo.TraceDir(root), cfg)
		if err != nil {
			return ""
		}
		return state.TurnURL(cfg, session, turn)
	}
}
