package cli

import (
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/UseTrace-SI/trace-cli/internal/attribution"
	"github.com/UseTrace-SI/trace-cli/internal/notesig"
	"github.com/UseTrace-SI/trace-cli/internal/report"
	"github.com/spf13/cobra"
)

func reportCommand(repoPath *string, jsonOutput *bool) *cobra.Command {
	var rev, since, path, format, trustRev string
	var depth int
	var imported bool
	cmd := &cobra.Command{Use: "report", Short: "Report the AI share of committed lines by agent, model and path, and how long AI lines last",
		Long: "Attributes every line the range's commits added, as `trace blame` does: from this machine's recorded turns, " +
			"then from Trace notes (and imported git-ai notes and Agent Trace records with --with-imported). It reports the share of AI, human and unknown " +
			"lines by agent, model and directory; the AI lines still present at the range's tip 7, 30 and 90 days after " +
			"they were committed; and, with local history, how many lines recorded turns wrote compared with how many " +
			"AI lines were committed. Everything is computed locally. --rev takes a commit (its history) or A..B, such as " +
			"origin/main..HEAD for a pull request; --since (default 30d for a commit, none for a range) bounds it.",
		Args: cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			if *jsonOutput {
				format = "json"
			}
			if format != "text" && format != "json" && format != "markdown" {
				return errors.New("--format must be text, json or markdown")
			}
			opts := report.Options{Rev: rev, Depth: depth, Now: time.Now()}
			if since == "" && !strings.Contains(rev, "..") {
				since = "30d"
			}
			if since != "" && since != "all" {
				t, err := report.ParseSince(since, opts.Now)
				if err != nil {
					return err
				}
				opts.Since = t
			}
			var trustFor func(string) (notesig.Trust, error)
			if trustRev != "" {
				trustFor = committedTrust(trustRev, c.ErrOrStderr())
			}
			src, err := openAttributionWith(c.Context(), *repoPath, c.ErrOrStderr(), trustFor)
			if err != nil {
				return err
			}
			defer src.Close()
			if path != "" {
				if opts.Path, err = attribution.ResolvePath(src.Root, path); err != nil {
					return err
				}
			}
			if imported {
				src.Notes |= attribution.Imported
			}
			e := src.Engine
			r, err := report.Build(src.Root, src.Commit, opts)
			if err != nil {
				return err
			}
			if !src.NotesOnly {
				if err := r.AddAcceptance(src.Root, e.DB, e.Blobs, opts.Path); err != nil {
					return err
				}
				if err := r.AddCost(e.DB); err != nil {
					return err
				}
			}
			switch format {
			case "json":
				return json.NewEncoder(c.OutOrStdout()).Encode(r)
			case "markdown":
				return r.WriteMarkdown(c.OutOrStdout())
			}
			return r.WriteText(c.OutOrStdout())
		}}
	cmd.Flags().StringVar(&rev, "rev", "HEAD", "a commit (its history) or an A..B range")
	cmd.Flags().StringVar(&since, "since", "", "leave out older commits: a number of days (30d), a date (2026-11-01) or all")
	cmd.Flags().StringVar(&path, "path", "", "only files under this path")
	cmd.Flags().IntVar(&depth, "depth", 1, "directory levels to group by_path by")
	cmd.Flags().StringVar(&format, "format", "text", "text, json or markdown (for a pull request comment)")
	cmd.Flags().BoolVar(&imported, "with-imported", false, "also use imported git-ai notes and Agent Trace records")
	cmd.Flags().StringVar(&trustRev, "trust-rev", "", "verify notes against "+notesig.TrustFile+" as committed at this revision, such as a pull request's base")
	return cmd
}
