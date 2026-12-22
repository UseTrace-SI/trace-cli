package cli

import (
	"encoding/json"
	"fmt"
	"strconv"

	"github.com/UseTrace-SI/trace-cli/internal/engine"
	"github.com/spf13/cobra"
)

func diffCommand(repoPath *string, jsonOutput *bool) *cobra.Command {
	var content bool = true
	cmd := &cobra.Command{Use: "diff <step-a> <step-b>", Short: "Compare the files of two steps", Args: cobra.ExactArgs(2), RunE: func(c *cobra.Command, args []string) error {
		a, err := strconv.ParseInt(args[0], 10, 64)
		if err != nil {
			return fmt.Errorf("invalid step %q: %w", args[0], err)
		}
		b, err := strconv.ParseInt(args[1], 10, 64)
		if err != nil {
			return fmt.Errorf("invalid step %q: %w", args[1], err)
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
		changes, err := e.Compare(a, b)
		if err != nil {
			return err
		}
		if *jsonOutput {
			result := map[string]any{"from": a, "to": b, "added": changes.Added, "modified": changes.Modified, "deleted": changes.Deleted}
			if len(changes.Unstored) > 0 {
				result["files_not_stored"] = changes.Unstored
			}
			return json.NewEncoder(c.OutOrStdout()).Encode(result)
		}
		if len(changes.Paths())+len(changes.Unstored) == 0 {
			_, err = fmt.Fprintf(c.OutOrStdout(), "No file changes between step %d and step %d.\n", a, b)
			return err
		}
		for _, p := range changes.Added {
			if _, err := fmt.Fprintf(c.OutOrStdout(), "A  %s\n", p); err != nil {
				return err
			}
		}
		for _, p := range changes.Modified {
			if _, err := fmt.Fprintf(c.OutOrStdout(), "M  %s\n", p); err != nil {
				return err
			}
			if content {
				oldText, _, err := blobTextLimited(e.Blobs, changes.Before[p].Hash)
				if err != nil {
					return err
				}
				newText, _, err := blobTextLimited(e.Blobs, changes.After[p].Hash)
				if err != nil {
					return err
				}
				if d := unifiedDiff(p, oldText, newText); d != "" {
					if _, err := fmt.Fprint(c.OutOrStdout(), d); err != nil {
						return err
					}
				}
			}
		}
		for _, p := range changes.Deleted {
			if _, err := fmt.Fprintf(c.OutOrStdout(), "D  %s\n", p); err != nil {
				return err
			}
		}
		for _, file := range changes.Unstored {
			if _, err := fmt.Fprintf(c.OutOrStdout(), "?  %s: changed, but not recorded\n", file); err != nil {
				return err
			}
		}
		return nil
	}}
	cmd.Flags().BoolVar(&content, "content", true, "show unified diffs for modified files")
	return cmd
}
