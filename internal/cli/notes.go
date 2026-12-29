package cli

import (
	"encoding/json"
	"errors"
	"fmt"

	"github.com/UseTrace-SI/trace-cli/internal/engine"
	traceexport "github.com/UseTrace-SI/trace-cli/internal/export"
	"github.com/UseTrace-SI/trace-cli/internal/gitx"
	"github.com/UseTrace-SI/trace-cli/internal/notes"
	"github.com/UseTrace-SI/trace-cli/internal/notesig"
	"github.com/spf13/cobra"
)

func notesCommand(repoPath *string, jsonOutput *bool) *cobra.Command {
	cmd := &cobra.Command{Use: "notes", Short: "Write and read attribution in Git notes (refs/notes/trace)",
		Long: "Trace notes attach each commit's line attribution to the commit as a Git note under " + gitx.NotesRef +
			", in Agent Trace format. A note names agents, models and turn IDs for the lines a commit introduced; it never " +
			"contains prompt or response text. Trace pushes and fetches notes only when you run `trace notes push` or " +
			"`trace notes fetch`; `trace notes setup` makes a plain `git fetch` bring them in. Turn on automatic notes with " +
			"`trace config set notes on`."}

	var rev string
	var dryRun, force, includeHuman bool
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
				res, err := notes.WriteWithOptions(e.DB, e.Blobs, root, sha, notes.WriteOptions{
					Force:        force,
					DryRun:       dryRun,
					IncludeHuman: includeHuman,
				})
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
					if _, err := fmt.Fprintf(c.OutOrStdout(), "%s %s\n%s", shortSHA(res.Commit), res.Status, res.Body); err != nil {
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
	write.Flags().BoolVar(&includeHuman, "include-human", false, "also sign notes for commits without agent-authored lines (for require-signed-notes policies)")

	show := &cobra.Command{Use: "show [COMMIT]", Short: "Print a commit's Trace note", Args: cobra.MaximumNArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			root, err := rootFromFlag(*repoPath)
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
			body, _, ok, err := gitx.ReadAnyNote(root, shas[0])
			if err != nil {
				return err
			}
			if !ok {
				return fmt.Errorf("commit %s has no Trace note", shortSHA(shas[0]))
			}
			_, err = c.OutOrStdout().Write(body)
			return err
		}}

	cmd.AddCommand(write, show, notesFetchCommand(repoPath, jsonOutput), notesPushCommand(repoPath, jsonOutput),
		notesSetupCommand(repoPath, jsonOutput), notesVerifyCommand(repoPath, jsonOutput), notesCarryCommand(repoPath, jsonOutput),
		notesGitHubCommand(repoPath, jsonOutput))
	return cmd
}

type verifiedNote struct {
	Commit string `json:"commit"`
	// Status is a notesig status, or "none" when the commit has no note.
	Status string `json:"status"`
	KeyID  string `json:"key_id,omitempty"`
	Reason string `json:"reason,omitempty"`
	// Ref names the fetched copy the note was read from, when it is not
	// refs/notes/trace.
	Ref string `json:"ref,omitempty"`
}

func notesVerifyCommand(repoPath *string, jsonOutput *bool) *cobra.Command {
	var rev string
	var strict bool
	cmd := &cobra.Command{Use: "verify", Short: "Check the signatures of commits' Trace notes", Args: cobra.NoArgs,
		Long: "Reports each commit's note as valid (signed by a key in " + notesig.TrustFile + " or this install's own key), " +
			"unknown-key, unsigned, invalid or none. It fails when a note is invalid, and with --strict also when one is " +
			"unsigned or signed by an untrusted key.",
		RunE: func(c *cobra.Command, _ []string) error {
			root, err := rootFromFlag(*repoPath)
			if err != nil {
				return err
			}
			shas, err := traceexport.Commits(root, rev)
			if err != nil {
				return err
			}
			trust, problems := notesig.RepositoryTrust(root)
			results := make([]verifiedNote, 0, len(shas))
			failed := 0
			for _, sha := range shas {
				body, ref, ok, err := gitx.ReadAnyNote(root, sha)
				if err != nil {
					return err
				}
				r := verifiedNote{Commit: sha, Status: "none"}
				if ok {
					if ref != gitx.NotesRef {
						r.Ref = ref
					}
					v := notesig.Verify(body, trust)
					r.Status, r.KeyID, r.Reason = string(v.Status), v.KeyID, v.Reason
					if v.Status == notesig.Invalid || (strict && v.Status != notesig.Valid) {
						failed++
					}
				}
				results = append(results, r)
			}
			messages := make([]string, len(problems))
			for i, p := range problems {
				messages[i] = p.Error()
			}
			if *jsonOutput {
				if err := json.NewEncoder(c.OutOrStdout()).Encode(map[string]any{"trust_problems": messages, "commits": results}); err != nil {
					return err
				}
			} else {
				for _, m := range messages {
					fmt.Fprintf(c.ErrOrStderr(), "warning: %s\n", m)
				}
				for _, r := range results {
					line := shortSHA(r.Commit) + " " + r.Status
					if r.KeyID != "" {
						line += " " + r.KeyID
					}
					if r.Reason != "" {
						line += " (" + r.Reason + ")"
					}
					if r.Ref != "" {
						line += " from " + r.Ref
					}
					if _, err := fmt.Fprintln(c.OutOrStdout(), line); err != nil {
						return err
					}
				}
			}
			if failed > 0 {
				c.SilenceUsage = true
				return fmt.Errorf("%d of %d notes failed verification", failed, len(shas))
			}
			return nil
		}}
	cmd.Flags().StringVar(&rev, "rev", "HEAD", "commit or A..B range to verify (merge commits are skipped)")
	cmd.Flags().BoolVar(&strict, "strict", false, "also fail on unsigned notes and notes signed by untrusted keys")
	return cmd
}

func notesRemote(args []string) string {
	if len(args) == 1 {
		return args[0]
	}
	return "origin"
}

func notesFetchCommand(repoPath *string, jsonOutput *bool) *cobra.Command {
	return &cobra.Command{Use: "fetch [REMOTE]", Short: "Fetch a remote's Trace notes and merge them into yours", Args: cobra.MaximumNArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			root, err := rootFromFlag(*repoPath)
			if err != nil {
				return err
			}
			remote := notesRemote(args)
			status, err := gitx.FetchNotes(c.Context(), root, remote)
			if err != nil {
				return err
			}
			if *jsonOutput {
				return json.NewEncoder(c.OutOrStdout()).Encode(map[string]any{"remote": remote, "status": status})
			}
			_, err = fmt.Fprintln(c.OutOrStdout(), fetchMessage(remote, status))
			return err
		}}
}

func fetchMessage(remote string, status gitx.FetchStatus) string {
	switch status {
	case gitx.NoRemoteNotes:
		return remote + " has no Trace notes"
	case gitx.NotesCreated:
		return "fetched Trace notes from " + remote
	case gitx.NotesUpToDate:
		return "Trace notes already include " + remote + "'s"
	}
	return "merged Trace notes from " + remote + " (a local note wins on conflict)"
}

func notesPushCommand(repoPath *string, jsonOutput *bool) *cobra.Command {
	var dryRun bool
	cmd := &cobra.Command{Use: "push [REMOTE]", Short: "Merge a remote's Trace notes, then push yours to it", Args: cobra.MaximumNArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			root, err := rootFromFlag(*repoPath)
			if err != nil {
				return err
			}
			remote := notesRemote(args)
			status, err := gitx.PushNotes(c.Context(), root, remote, dryRun)
			if err != nil {
				return err
			}
			if *jsonOutput {
				return json.NewEncoder(c.OutOrStdout()).Encode(map[string]any{"remote": remote, "fetch": status, "dry_run": dryRun, "pushed": !dryRun})
			}
			if dryRun {
				_, err = fmt.Fprintf(c.OutOrStdout(), "would push %s to %s (nothing fetched or sent)\n", gitx.NotesRef, remote)
				return err
			}
			if status != gitx.NoRemoteNotes {
				if _, err := fmt.Fprintln(c.OutOrStdout(), fetchMessage(remote, status)); err != nil {
					return err
				}
			}
			_, err = fmt.Fprintf(c.OutOrStdout(), "pushed %s to %s\n", gitx.NotesRef, remote)
			return err
		}}
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "check the push without fetching, merging or sending anything")
	return cmd
}

func notesSetupCommand(repoPath *string, jsonOutput *bool) *cobra.Command {
	var dryRun, remove bool
	cmd := &cobra.Command{Use: "setup [REMOTE]", Short: "Make git fetch bring in a remote's Trace notes and keep notes across rewrites",
		Long: "Adds " + gitx.NotesRefspec("REMOTE") + " to the remote's fetch refspecs, so `git fetch` copies its notes next to, " +
			"never over, yours, and adds " + gitx.NotesRef + " to notes.rewriteRef, so Git copies notes on amend and rebase. " +
			"`trace why` and `trace blame` read fetched notes too. --remove (or `trace uninstall`) takes both out.",
		Args: cobra.MaximumNArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			if remove && (dryRun || len(args) > 0) {
				return errors.New("--remove takes no remote and cannot be combined with --dry-run")
			}
			root, err := rootFromFlag(*repoPath)
			if err != nil {
				return err
			}
			var changes []gitx.SetupChange
			verb := "added"
			if remove {
				changes, err = gitx.RemoveNotesSetup(c.Context(), root)
				verb = "removed"
			} else {
				changes, err = gitx.NotesSetup(c.Context(), root, notesRemote(args), dryRun)
				if dryRun {
					verb = "would add"
				}
			}
			if err != nil {
				return err
			}
			if *jsonOutput {
				if changes == nil {
					changes = []gitx.SetupChange{}
				}
				return json.NewEncoder(c.OutOrStdout()).Encode(map[string]any{"dry_run": dryRun, "removed": remove, "changes": changes})
			}
			if len(changes) == 0 {
				_, err = fmt.Fprintln(c.OutOrStdout(), "no Trace notes setup to remove")
				return err
			}
			for _, ch := range changes {
				line := fmt.Sprintf("%s %s = %s", verb, ch.Key, ch.Value)
				if !ch.Applied {
					line = fmt.Sprintf("already set %s = %s", ch.Key, ch.Value)
				}
				if _, err := fmt.Fprintln(c.OutOrStdout(), line); err != nil {
					return err
				}
			}
			return nil
		}}
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "show the Git config changes without making them")
	cmd.Flags().BoolVar(&remove, "remove", false, "remove the Trace notes fetch refspecs of every remote and the notes.rewriteRef value setup added")
	return cmd
}
