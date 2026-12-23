package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/UseTrace-SI/trace-cli/internal/gitx"
	"github.com/spf13/cobra"
)

// keptWorktree is a clean worktree that holds commits nothing else does.
type keptWorktree struct {
	Path   string `json:"path"`
	Commit string `json:"commit,omitempty"`
	Reason string `json:"reason"`
}

func worktreeCommand(repoPath *string, jsonOutput *bool) *cobra.Command {
	cmd := &cobra.Command{Use: "worktree", Short: "Manage worktrees Trace created", Hidden: true}
	gc := &cobra.Command{Use: "gc", Short: "Remove worktrees Trace created and nobody uses", RunE: func(c *cobra.Command, _ []string) error {
		dryRun, _ := c.Flags().GetBool("dry-run")
		root, err := initializedRoot(*repoPath)
		if err != nil {
			return err
		}
		paths, err := gitx.WorktreeList(root)
		if err != nil {
			return err
		}
		canonicalRoot := filepath.Clean(root)
		if resolved, err := filepath.EvalSymlinks(canonicalRoot); err == nil {
			canonicalRoot = resolved
		}
		candidates, kept := []string{}, []keptWorktree{}
		for _, p := range paths {
			cleanP := filepath.Clean(p)
			if resolved, err := filepath.EvalSymlinks(cleanP); err == nil {
				cleanP = resolved
			}
			if cleanP == canonicalRoot {
				continue
			}
			_, forkErr := os.Stat(filepath.Join(p, ".trace", "forked-from"))
			_, trailErr := os.Stat(filepath.Join(p, ".trace", "trail-worktree"))
			if forkErr != nil && trailErr != nil {
				continue
			}
			if !gitx.IsClean(p) {
				continue
			}
			if commit, err := gitx.UnreachableHead(p); err != nil {
				kept = append(kept, keptWorktree{Path: p, Reason: err.Error()})
				continue
			} else if commit != "" {
				kept = append(kept, keptWorktree{Path: p, Commit: commit, Reason: "its commit " + shortHead(commit) + " is on no branch or tag; keep it with: git branch NAME " + shortHead(commit)})
				continue
			}
			candidates = append(candidates, p)
		}
		printKept := func() error {
			for _, k := range kept {
				if _, err := fmt.Fprintf(c.OutOrStdout(), "kept: %s (%s)\n", k.Path, k.Reason); err != nil {
					return err
				}
			}
			return nil
		}
		if dryRun {
			if *jsonOutput {
				return json.NewEncoder(c.OutOrStdout()).Encode(map[string]any{"candidates": candidates, "kept": kept, "dry_run": true})
			}
			if err := printKept(); err != nil {
				return err
			}
			if len(candidates) == 0 {
				_, err = fmt.Fprintln(c.OutOrStdout(), "No Trace-created worktrees to clean.")
				return err
			}
			for _, p := range candidates {
				if _, err := fmt.Fprintf(c.OutOrStdout(), "would remove: %s\n", p); err != nil {
					return err
				}
			}
			return nil
		}
		removed := []string{}
		for _, p := range candidates {
			if err := gitx.WorktreeRemove(root, p, false); err != nil {
				if _, e := fmt.Fprintf(c.ErrOrStderr(), "failed to remove %s: %v\n", p, err); e != nil {
					return e
				}
				continue
			}
			removed = append(removed, p)
		}
		if *jsonOutput {
			return json.NewEncoder(c.OutOrStdout()).Encode(map[string]any{"removed": removed, "kept": kept})
		}
		if err := printKept(); err != nil {
			return err
		}
		if len(removed) == 0 {
			_, err = fmt.Fprintln(c.OutOrStdout(), "No Trace-created worktrees removed.")
			return err
		}
		for _, p := range removed {
			if _, err := fmt.Fprintf(c.OutOrStdout(), "removed: %s\n", p); err != nil {
				return err
			}
		}
		return nil
	}}
	gc.Flags().Bool("dry-run", false, "preview without removing")
	cmd.AddCommand(gc)
	return cmd
}
