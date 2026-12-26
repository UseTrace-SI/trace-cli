package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/UseTrace-SI/trace-cli/internal/evidence"
	"github.com/UseTrace-SI/trace-cli/internal/explain"
	"github.com/UseTrace-SI/trace-cli/internal/gitx"
	"github.com/UseTrace-SI/trace-cli/internal/notesig"
	"github.com/UseTrace-SI/trace-cli/internal/oplog"
	"github.com/UseTrace-SI/trace-cli/internal/policy"
	"github.com/UseTrace-SI/trace-cli/internal/share"
	"github.com/spf13/cobra"
)

func evidenceCommand(repoPath *string, jsonOutput *bool) *cobra.Command {
	cmd := &cobra.Command{Use: "evidence", Short: "Share findings, check results and decisions about a change, without its conversations",
		Long: "A team can see what a review found and what became of it, how the checks ended, who wrote how many lines and what a reviewer decided, " +
			"while prompts, messages, code and commands stay on the computer that recorded them.\n\n" +
			"`trace evidence push` sends signed statements to the repository's own remote (" + gitx.EvidenceRef + "), where everybody who can read the repository can read them; " +
			"`trace evidence export` writes them to a file instead. Both show what they would share with --dry-run. " +
			"Trace sends nothing by itself, and `trace sync` never carries these statements.\n\n" +
			"A finding is closed only when somebody who knew all reports of it closed it, so an update from an offline computer cannot hide a newer report. " +
			"Anybody may report a finding; only you and the keys in .trace-keys can close one."}
	cmd.AddCommand(evidenceListCommand(repoPath, jsonOutput), evidenceExportCommand(repoPath, jsonOutput), evidenceImportCommand(repoPath, jsonOutput),
		evidencePushCommand(repoPath, jsonOutput), evidenceFetchCommand(repoPath, jsonOutput),
		evidenceDecideCommand(repoPath, jsonOutput, "approve", "approved", "Say that a commit is good"),
		evidenceDecideCommand(repoPath, jsonOutput, "request-changes", "changes_requested", "Say that a commit needs changes"),
		evidenceWithdrawCommand(repoPath, jsonOutput))
	return cmd
}

// openEvidence opens the history with the keys that this repository trusts.
// Only a computer that uses Trace here can add to it.
func openEvidence(c *cobra.Command, repoPath string, writes bool) (*explain.Source, error) {
	locate := rootFromFlag
	if writes {
		locate = initializedRoot
	}
	root, err := locate(repoPath)
	if err != nil {
		return nil, err
	}
	trust, problems := notesig.TeamTrust(root)
	for _, problem := range problems {
		fmt.Fprintf(c.ErrOrStderr(), "warning: %v\n", problem)
	}
	return explain.Open(c.Context(), root, trust, c.ErrOrStderr(), true)
}

// changeRange resolves --rev, by default to what this branch added since it
// left the main branch.
func changeRange(root, rev string) (base, head string, err error) {
	if rev == "" {
		if base, _, err = gitx.TrustedBase(root); err != nil {
			return "", "", err
		}
		rev = base + "..HEAD"
	}
	reportRev, base, err := policyRange(root, rev)
	if err != nil {
		return "", "", err
	}
	return base, rangeHead(reportRev), nil
}

// emptyChange explains a range without commits, which is what the default is
// on the main branch.
func emptyChange(rev, base, head string) error {
	switch {
	case base != head:
		return nil
	case rev == "":
		return errors.New("this branch has no commits of its own; name a change with --rev BASE..HEAD or --rev COMMIT")
	}
	return fmt.Errorf("there are no commits in %s", rev)
}

const revHelp = "BASE..HEAD or one commit (default: since this branch left the main branch)"

func evidenceListCommand(repoPath *string, jsonOutput *bool) *cobra.Command {
	var rev string
	var all bool
	cmd := &cobra.Command{Use: "list", Short: "Show what is known about a change, from you and from others", Args: cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			src, err := openEvidence(c, *repoPath, false)
			if err != nil {
				return err
			}
			defer src.Close()
			base, head, err := changeRange(src.Root, rev)
			if err == nil && !all {
				err = emptyChange(rev, base, head)
			}
			if err != nil {
				return err
			}
			view, err := share.Known(c.Context(), src, src.Evidence(), base, head, all)
			if err != nil {
				return err
			}
			if *jsonOutput {
				return json.NewEncoder(c.OutOrStdout()).Encode(view)
			}
			_, err = io.WriteString(c.OutOrStdout(), view.Text())
			return err
		}}
	cmd.Flags().StringVar(&rev, "rev", "", revHelp)
	cmd.Flags().BoolVar(&all, "all", false, "everything that is known, not only about this change")
	return cmd
}

// sharing holds the flags of the commands that share.
type sharing struct {
	rev, expires               string
	withoutText, again, dryRun bool
}

func (s *sharing) flags(cmd *cobra.Command) {
	cmd.Flags().StringVar(&s.rev, "rev", "", revHelp)
	cmd.Flags().BoolVar(&s.dryRun, "dry-run", false, "preview without sharing. Add --json to inspect each statement")
	cmd.Flags().StringVar(&s.expires, "expires", "", "when receivers drop newly signed statements, such as 30d or 12h from now")
	cmd.Flags().BoolVar(&s.withoutText, "without-text", false, "omit titles, reasons and failed test names when signing. Use --again for your earlier statements. Forwarded statements can still contain text")
	cmd.Flags().BoolVar(&s.again, "again", false, "sign your earlier statements again with the current options. Forwarded statements keep their original signatures and content")
}

func (s *sharing) options(root, audience string) (o share.Options, err error) {
	o = share.Options{Audience: audience, WithoutText: s.withoutText, Again: s.again, Preview: s.dryRun}
	if o.ExpiresAt, err = share.Expiry(s.expires, time.Now()); err != nil {
		return o, fmt.Errorf("--expires: %w", err)
	}
	if o.Base, o.Head, err = changeRange(root, s.rev); err != nil {
		return o, err
	}
	return o, emptyChange(s.rev, o.Base, o.Head)
}

// preview prints what a bundle holds, for people or as the exact lines.
func preview(w io.Writer, b *share.Bundle, o share.Options, to string, asJSON bool) error {
	if asJSON {
		return json.NewEncoder(w).Encode(map[string]any{"dry_run": true, "to": to, "base": o.Base, "head": o.Head, "audience": o.Audience, "expires_at": o.ExpiresAt, "shares": b})
	}
	who := "everybody who can read the repository"
	if o.Audience == evidence.ForRecipients {
		who = "whoever gets the file; Trace does not pass it on"
	}
	until := "without an end date"
	if o.ExpiresAt > 0 {
		until = "until " + time.UnixMilli(o.ExpiresAt).Format("2006-01-02 15:04")
	}
	fmt.Fprintf(w, "Would share about %s with %s\nReaders: %s, %s\n", share.Change(o.Base, o.Head), to, who, until)
	fmt.Fprintf(w, "%s, %d of them new\n", count(len(b.Statements), "statement"), b.New)
	fmt.Fprintf(w, "\n%s\nNever part of it: prompts, messages, code, commands and other files of this computer.\n", b.Text())
	key := "with the key " + notesig.KeyID(b.Key)
	if b.Unsaved {
		key = "with a key that Trace makes the first time you share"
	}
	_, err := fmt.Fprintf(w, "Your statements are signed %s. Nothing was shared; --json shows the exact lines.\n", key)
	return err
}

func evidenceExportCommand(repoPath *string, jsonOutput *bool) *cobra.Command {
	var s sharing
	var out string
	var recipients bool
	cmd := &cobra.Command{Use: "export", Short: "Write the evidence about a change to a file or the standard output", Args: cobra.NoArgs,
		Long: "Writes one signed statement per line. What is printed or written is exactly what is shared. " +
			"With --recipients-only, a receiver's Trace keeps newly signed statements private. " +
			"Reused and forwarded statements keep their original audience. Inspect each statement with --dry-run --json.",
		RunE: func(c *cobra.Command, _ []string) error {
			src, err := openEvidence(c, *repoPath, true)
			if err != nil {
				return err
			}
			defer src.Close()
			audience := evidence.ForRepository
			if recipients {
				audience = evidence.ForRecipients
			}
			o, err := s.options(src.Root, audience)
			if err != nil {
				return err
			}
			b, err := share.Collect(c.Context(), src, o)
			if err != nil {
				return err
			}
			to := out
			if to == "" {
				to = "the standard output"
			}
			if s.dryRun {
				return preview(c.OutOrStdout(), b, o, to, *jsonOutput)
			}
			if len(b.Statements) == 0 {
				return fmt.Errorf("there is nothing to share about %s; --dry-run says what stays here", share.Change(o.Base, o.Head))
			}
			if out == "" {
				_, err = c.OutOrStdout().Write(b.Lines())
				return err
			}
			if err := writeNew(out, b.Lines()); err != nil {
				return err
			}
			if *jsonOutput {
				return json.NewEncoder(c.OutOrStdout()).Encode(map[string]any{"file": out, "statements": len(b.Statements), "withheld": len(b.Withheld)})
			}
			_, err = fmt.Fprintf(c.OutOrStdout(), "wrote %s about %s to %s\n", count(len(b.Statements), "statement"), share.Change(o.Base, o.Head), out)
			return err
		}}
	s.flags(cmd)
	cmd.Flags().StringVarP(&out, "out", "o", "", "new file to write")
	cmd.Flags().BoolVar(&recipients, "recipients-only", false, "mark newly signed statements for the file's readers only")
	return cmd
}

// writeNew writes a file that must not exist yet, readable by its owner.
func writeNew(path string, data []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		return errors.Join(err, f.Close(), os.Remove(path))
	}
	return f.Close()
}

func evidenceImportCommand(repoPath *string, jsonOutput *bool) *cobra.Command {
	return &cobra.Command{Use: "import FILE", Short: "Take in a file of evidence that somebody exported (- reads the standard input)", Args: cobra.ExactArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			src, err := openEvidence(c, *repoPath, true)
			if err != nil {
				return err
			}
			defer src.Close()
			in := c.InOrStdin()
			if args[0] != "-" {
				f, err := os.Open(args[0])
				if err != nil {
					return err
				}
				defer f.Close()
				in = f
			}
			got, err := share.Import(c.Context(), src, in)
			if err != nil {
				return err
			}
			if *jsonOutput {
				return json.NewEncoder(c.OutOrStdout()).Encode(got)
			}
			return printReceived(c.OutOrStdout(), got)
		}}
}

// printRefused says how many shared statements were left out, and why.
func printRefused(w io.Writer, refused map[string]int) {
	for _, reason := range slices.Sorted(maps.Keys(refused)) {
		fmt.Fprintf(w, "left out %s: %s\n", count(refused[reason], "statement"), reason)
	}
}

func printReceived(w io.Writer, got evidence.Received) error {
	fmt.Fprintf(w, "%s new, %d known already", count(got.Added, "statement"), got.Known)
	if got.Withdrawn > 0 {
		fmt.Fprintf(w, ", %d taken back by their signer", got.Withdrawn)
	}
	fmt.Fprintln(w)
	printRefused(w, got.Refused)
	const shown = 20
	for _, change := range got.Changed[:min(shown, len(got.Changed))] {
		was := change.Before
		if was == "" {
			was = "new"
		}
		fmt.Fprintf(w, "finding %s %s: %s -> %s\n", change.Trail, change.Finding, was, change.After)
	}
	if n := len(got.Changed) - shown; n > 0 {
		fmt.Fprintf(w, "and %s: `trace evidence list --all`\n", count(n, "more finding"))
	}
	return nil
}

func evidencePushCommand(repoPath *string, jsonOutput *bool) *cobra.Command {
	var s sharing
	cmd := &cobra.Command{Use: "push [REMOTE]", Short: "Share the evidence about a change with everybody who can read the repository", Args: cobra.MaximumNArgs(1),
		Long: "Fetches what others shared, merges it and sends signed statements to " + gitx.EvidenceRef + " on the remote. It never force-pushes, and when somebody else pushes in between it starts over. " +
			"The remote keeps the history of that ref: what was pushed once can be found there after it expired or was taken back.",
		RunE: func(c *cobra.Command, args []string) error {
			src, err := openEvidence(c, *repoPath, true)
			if err != nil {
				return err
			}
			defer src.Close()
			o, err := s.options(src.Root, evidence.ForRepository)
			if err != nil {
				return err
			}
			remote := notesRemote(args)
			if s.dryRun {
				b, err := share.Collect(c.Context(), src, o)
				if err != nil {
					return err
				}
				return preview(c.OutOrStdout(), b, o, remote+" ("+gitx.EvidenceRef+")", *jsonOutput)
			}
			b, sent, err := share.Push(c.Context(), src, remote, o)
			if err != nil {
				return err
			}
			if sent.Added+sent.Removed > 0 {
				if err := recordShare(c.Context(), src, "evidence push", fmt.Sprintf("%s sent to %s about %s, %d removed",
					count(sent.Added, "statement"), remote, share.Change(o.Base, o.Head), sent.Removed)); err != nil {
					return err
				}
			}
			if *jsonOutput {
				return json.NewEncoder(c.OutOrStdout()).Encode(map[string]any{"remote": remote, "base": o.Base, "head": o.Head, "sent": sent, "withheld": len(b.Withheld)})
			}
			w := c.OutOrStdout()
			switch {
			case sent.Added+sent.Removed > 0:
				fmt.Fprintf(w, "sent %s to %s", count(sent.Added, "new statement"), remote)
				if sent.Removed > 0 {
					fmt.Fprintf(w, ", removed %d", sent.Removed)
				}
				fmt.Fprintln(w)
			default:
				fmt.Fprintf(w, "%s has everything there is to share about %s\n", remote, share.Change(o.Base, o.Head))
			}
			if len(b.Withheld) > 0 {
				fmt.Fprintf(w, "%s stayed here; --dry-run says why\n", count(len(b.Withheld), "item"))
			}
			others := sent.Received
			if others.Added -= others.Own; others.Added > 0 || len(others.Changed)+len(others.Refused) > 0 {
				fmt.Fprintf(w, "from others: ")
				return printReceived(w, others)
			}
			return nil
		}}
	s.flags(cmd)
	return cmd
}

// recordShare notes in the operation log that something left this computer.
func recordShare(ctx context.Context, src *explain.Source, command, summary string) error {
	_, err := oplog.Record(ctx, src.Engine.DB, oplog.Input{Command: command, Kind: "share", Summary: summary})
	return err
}

func evidenceFetchCommand(repoPath *string, jsonOutput *bool) *cobra.Command {
	return &cobra.Command{Use: "fetch [REMOTE]", Short: "Get the evidence that others shared", Args: cobra.MaximumNArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			src, err := openEvidence(c, *repoPath, false)
			if err != nil {
				return err
			}
			defer src.Close()
			remote := notesRemote(args)
			status, got, err := share.Fetch(c.Context(), src, remote)
			if err != nil {
				return err
			}
			if *jsonOutput {
				return json.NewEncoder(c.OutOrStdout()).Encode(map[string]any{"remote": remote, "status": status, "received": got})
			}
			if status == gitx.NoRemoteNotes {
				_, err = fmt.Fprintf(c.OutOrStdout(), "%s has no shared evidence\n", remote)
				return err
			}
			return printReceived(c.OutOrStdout(), got)
		}}
}

func evidenceDecideCommand(repoPath *string, jsonOutput *bool, use, verdict, short string) *cobra.Command {
	var rev, reason string
	cmd := &cobra.Command{Use: use, Short: short, Args: cobra.NoArgs,
		Long: short + ". The decision is for that commit only: after a new commit it shows as outdated. It stays here until you share it, and it does not replace a review that " +
			policy.File + " or GitHub asks for.",
		RunE: func(c *cobra.Command, _ []string) error {
			src, err := openEvidence(c, *repoPath, true)
			if err != nil {
				return err
			}
			defer src.Close()
			sha, err := resolveOne(src.Root, rev)
			if err != nil {
				return err
			}
			s, err := addStatement(c.Context(), src, evidence.Statement{Kind: evidence.Decision, Revision: sha,
				Decision: &evidence.ReviewDecision{Verdict: verdict, Reason: src.Engine.Redactor.Text(reason)}})
			if err != nil {
				return err
			}
			if *jsonOutput {
				return json.NewEncoder(c.OutOrStdout()).Encode(map[string]any{"id": s.ID, "verdict": verdict, "revision": sha, "shared": false})
			}
			_, err = fmt.Fprintf(c.OutOrStdout(), "noted for %s. Share it with `trace evidence push`.\n", shortHead(sha))
			return err
		}}
	cmd.Flags().StringVar(&rev, "rev", "HEAD", "the commit you looked at")
	cmd.Flags().StringVar(&reason, "reason", "", "why, in your words; it is shared too")
	return cmd
}

// addStatement stores a statement of this computer.
func addStatement(ctx context.Context, src *explain.Source, s evidence.Statement) (evidence.Statement, error) {
	tx, err := src.Engine.DB.BeginTx(ctx, nil)
	if err != nil {
		return s, err
	}
	defer tx.Rollback()
	if s, err = evidence.Add(ctx, tx, s, time.Now()); err != nil {
		return s, err
	}
	return s, tx.Commit()
}

func evidenceWithdrawCommand(repoPath *string, jsonOutput *bool) *cobra.Command {
	var all bool
	cmd := &cobra.Command{Use: "withdraw (ID | TRAIL/FINDING)... | --all", Short: "Take back statements that you shared",
		Long: "Marks your own statements as taken back. The next `trace evidence push` removes them from the remote's current notes, and other computers drop them when they fetch. " +
			"Your own history keeps them, and they are not shared again. Nobody can take back what others have copied, and the remote's history of the ref still holds it.",
		RunE: func(c *cobra.Command, args []string) error {
			if all == (len(args) > 0) {
				return errors.New("name the statements or findings to take back, or use --all")
			}
			src, err := openEvidence(c, *repoPath, true)
			if err != nil {
				return err
			}
			defer src.Close()
			ids, err := share.Own(c.Context(), src, args)
			if err != nil {
				return err
			}
			if len(ids) == 0 {
				_, err := fmt.Fprintln(c.OutOrStdout(), "there is nothing of yours to take back")
				return err
			}
			for chunk := range slices.Chunk(ids, evidence.MaxIDs) {
				if _, err := addStatement(c.Context(), src, evidence.Statement{Kind: evidence.Withdrawal, Withdrawal: &evidence.WithdrawnIDs{IDs: chunk}}); err != nil {
					return err
				}
			}
			if *jsonOutput {
				return json.NewEncoder(c.OutOrStdout()).Encode(map[string]any{"withdrawn": ids})
			}
			_, err = fmt.Fprintf(c.OutOrStdout(), "took back %s here. Run `trace evidence push` to tell the others.\n", count(len(ids), "statement"))
			return err
		}}
	cmd.Flags().BoolVar(&all, "all", false, "take back everything that you shared from here")
	cmd.Args = func(_ *cobra.Command, args []string) error {
		for _, a := range args {
			if strings.HasPrefix(a, "-") {
				return fmt.Errorf("invalid ID %q", a)
			}
		}
		return nil
	}
	return cmd
}
