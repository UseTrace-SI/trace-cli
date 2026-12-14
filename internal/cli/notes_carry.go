package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	traceexport "github.com/UseTrace-SI/trace-cli/internal/export"
	"github.com/UseTrace-SI/trace-cli/internal/gitx"
	"github.com/UseTrace-SI/trace-cli/internal/notes"
	"github.com/UseTrace-SI/trace-cli/internal/notesig"
	"github.com/spf13/cobra"
)

func notesCarryCommand(repoPath *string, jsonOutput *bool) *cobra.Command {
	var from, to string
	var opts notes.CarryOptions
	cmd := &cobra.Command{Use: "carry --from BASE..HEAD [--to COMMIT]",
		Short: "Copy a pull request's notes onto the commits a squash or rebase merge created",
		Long: "A hosting service's squash or rebase merge makes new commits that no Trace install recorded. carry builds their " +
			"notes from the notes of the pull request's commits (BASE..HEAD): each line a target commit added is matched by " +
			"content to the pull request head, and takes the attribution of the pull request commit that wrote it. Carried " +
			"ranges are inferred and name their source commit. Only notes signed by a key in " + notesig.TrustFile +
			" (or this install's) are used unless --include-unverified is given, and a note built from unverified ranges is " +
			"left unsigned. With --from HEAD alone, BASE is the merge base of HEAD and the first target's parent. A merge " +
			"commit or fast-forward needs nothing: its history already has the pull request's notes.",
		Args: cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			if from == "" {
				return errors.New("--from is required")
			}
			root, err := rootFromFlag(*repoPath)
			if err != nil {
				return err
			}
			targets, err := traceexport.Commits(root, to)
			if err != nil {
				return err
			}
			if len(targets) == 0 {
				return fmt.Errorf("%s names no commits", to)
			}
			if opts.Base, opts.Head, err = carrySource(root, from, targets[0]); err != nil {
				return err
			}
			var problems []error
			opts.Trust, problems = notesig.RepositoryTrust(root)
			for _, p := range problems {
				fmt.Fprintf(c.ErrOrStderr(), "warning: %s\n", p)
			}
			carrier, err := notes.NewCarrier(root, opts)
			if err != nil {
				return err
			}
			results := make([]notes.CarryResult, 0, len(targets))
			for _, sha := range targets {
				res, err := carrier.Carry(sha)
				if err != nil {
					return err
				}
				if !opts.DryRun {
					res.Record = nil
				}
				results = append(results, res)
			}
			skipped := carrier.Skipped()
			if *jsonOutput {
				return json.NewEncoder(c.OutOrStdout()).Encode(map[string]any{"base": opts.Base, "head": opts.Head,
					"dry_run": opts.DryRun, "commits": results, "skipped_notes": skipped})
			}
			for _, s := range skipped {
				fmt.Fprintf(c.ErrOrStderr(), "skipped the note on %s: %s\n", shortSHA(s.Commit), s.Reason)
			}
			if len(skipped) > 0 && !opts.IncludeUnverified {
				fmt.Fprintf(c.ErrOrStderr(), "hint: list trusted keys in %s (`trace keys export`), or pass --include-unverified\n", notesig.TrustFile)
			}
			for _, r := range results {
				line := shortSHA(r.Commit) + " " + string(r.Status)
				if r.Lines > 0 {
					line += fmt.Sprintf(" %d lines from %d commits", r.Lines, len(r.Sources))
				}
				switch {
				case r.KeyID != "":
					line += " signed " + r.KeyID
				case r.Status == notes.Written || r.Status == notes.WouldWrite:
					line += " unsigned"
				}
				if _, err := fmt.Fprintln(c.OutOrStdout(), line); err != nil {
					return err
				}
				if opts.DryRun && len(r.Body) > 0 {
					if _, err := c.OutOrStdout().Write(r.Body); err != nil {
						return err
					}
				}
			}
			return nil
		}}
	cmd.Flags().StringVar(&from, "from", "", "the pull request's commits as BASE..HEAD, or its HEAD alone")
	cmd.Flags().StringVar(&to, "to", "HEAD", "the squash commit, or A..B for a rebase merge's commits")
	cmd.Flags().BoolVar(&opts.IncludeUnverified, "include-unverified", false,
		"also carry ranges from unsigned notes and untrusted keys (the new note is then unsigned)")
	cmd.Flags().BoolVar(&opts.Force, "force", false, "replace existing notes on the targets")
	cmd.Flags().BoolVar(&opts.DryRun, "dry-run", false, "print the notes that would be written without writing them")
	return cmd
}

// carrySource resolves --from to full commit IDs.
func carrySource(root, from, firstTarget string) (base, head string, err error) {
	baseRev, headRev, isRange := strings.Cut(from, "..")
	if isRange && (baseRev == "" || headRev == "" || strings.HasPrefix(headRev, ".")) {
		return "", "", errors.New("--from takes BASE..HEAD or HEAD")
	}
	if !isRange {
		headRev = from
	}
	if head, err = resolveOne(root, headRev); err != nil {
		return "", "", err
	}
	if isRange {
		base, err = resolveOne(root, baseRev)
		return base, head, err
	}
	parents, err := gitx.Parents(root, firstTarget)
	if err != nil {
		return "", "", err
	}
	if len(parents) == 0 {
		return "", "", fmt.Errorf("%s has no parent; pass --from BASE..HEAD", shortSHA(firstTarget))
	}
	base, err = gitx.MergeBase(root, head, parents[0])
	return base, head, err
}

func resolveOne(root, rev string) (string, error) {
	shas, err := traceexport.Commits(root, rev)
	if err != nil {
		return "", fmt.Errorf("resolving %q: %w", rev, err)
	}
	if len(shas) != 1 {
		return "", fmt.Errorf("%q is not one commit", rev)
	}
	return shas[0], nil
}
