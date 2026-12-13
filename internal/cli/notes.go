package cli

import (
	"encoding/json"
	"errors"
	"fmt"

	"github.com/UseTrace-SI/trace-cli/internal/engine"
	traceexport "github.com/UseTrace-SI/trace-cli/internal/export"
	"github.com/UseTrace-SI/trace-cli/internal/gitx"
	"github.com/UseTrace-SI/trace-cli/internal/notes"
	"github.com/spf13/cobra"
)

func notesCommand(repoPath *string, jsonOutput *bool) *cobra.Command {
	cmd := &cobra.Command{Use: "notes", Short: "Write and read attribution in Git notes (refs/notes/trace)",
		Long: "Trace notes attach each commit's line attribution to the commit as a Git note under " + gitx.NotesRef +
			", in Agent Trace format. A note names agents, models and turn IDs for the lines a commit introduced; it never " +
			"contains prompt or response text. Trace does not push or fetch notes by itself. Turn on automatic notes with " +
			"`trace config set notes on`."}

	var rev string
	var dryRun, force bool
	write := &cobra.Command{Use: "write", Short: "Write notes for commits from local attribution", Args: cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			root, err := initializedRoot(*repoPath)
			if err != nil {
				return err
			}
			shas, err := traceexport.Commits(root, rev)
			if err != nil {
				return err
			}
			e, err := engine.Open(root)
			if err != nil {
				return err
			}
			defer e.Close()
			results := make([]notes.Result, 0, len(shas))
			for _, sha := range shas {
				res, err := notes.Write(e.DB, e.Blobs, root, sha, force, dryRun)
				if err != nil {
					return err
				}
				if !dryRun {
					res.Record = nil
				}
				results = append(results, res)
			}
			if *jsonOutput {
				return json.NewEncoder(c.OutOrStdout()).Encode(map[string]any{"ref": gitx.NotesRef, "dry_run": dryRun, "commits": results})
			}
			for _, res := range results {
				if dryRun && res.Record != nil {
					body, err := notes.Encode(*res.Record)
					if err != nil {
						return err
					}
					if _, err := fmt.Fprintf(c.OutOrStdout(), "%s %s\n%s", shortSHA(res.Commit), res.Status, body); err != nil {
						return err
					}
					continue
				}
				if _, err := fmt.Fprintf(c.OutOrStdout(), "%s %s\n", shortSHA(res.Commit), res.Status); err != nil {
					return err
				}
			}
			return nil
		}}
	write.Flags().StringVar(&rev, "rev", "HEAD", "commit or A..B range to write notes for (merge commits are skipped)")
	write.Flags().BoolVar(&dryRun, "dry-run", false, "print the notes that would be written without writing them")
	write.Flags().BoolVar(&force, "force", false, "replace existing notes")

	show := &cobra.Command{Use: "show [COMMIT]", Short: "Print a commit's Trace note", Args: cobra.MaximumNArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			root, err := initializedRoot(*repoPath)
			if err != nil {
				return err
			}
			target := "HEAD"
			if len(args) == 1 {
				target = args[0]
			}
			shas, err := traceexport.Commits(root, target)
			if err != nil {
				return err
			}
			if len(shas) != 1 {
				return errors.New("show takes one commit")
			}
			body, ok, err := gitx.ReadNote(root, shas[0])
			if err != nil {
				return err
			}
			if !ok {
				return fmt.Errorf("commit %s has no Trace note", shortSHA(shas[0]))
			}
			_, err = c.OutOrStdout().Write(body)
			return err
		}}

	cmd.AddCommand(write, show)
	return cmd
}
