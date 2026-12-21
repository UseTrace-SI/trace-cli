package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/spf13/cobra"
)

// changelogEntry is one released version from the repository's CHANGELOG.md
// (or git tags when the changelog is absent).
type changelogEntry struct {
	Version string `json:"version"`
	Date    string `json:"date,omitempty"`
	Summary string `json:"summary,omitempty"`
}

// changelogCommand prints the release history from the local CHANGELOG.md
// and git tags — Entire's `entire changelog` reads a remote feed; Trace is
// local-first, so this works offline and never phones home. `changelog
// search <query>` filters entries whose summary contains the query.
func changelogCommand(jsonOutput *bool) *cobra.Command {
	var limit int
	var onlyCLI bool
	cmd := &cobra.Command{
		Use:   "changelog [search terms...]",
		Short: "Show local release history from CHANGELOG.md and git tags",
		RunE: func(c *cobra.Command, args []string) error {
			if limit < 1 {
				return fmt.Errorf("limit must be positive")
			}
			root, err := changelogRoot()
			if err != nil {
				return err
			}
			entries, err := changelogEntries(root)
			if err != nil {
				return err
			}
			query := strings.ToLower(strings.Join(args, " "))
			filtered := entries[:0]
			for _, e := range entries {
				if query != "" && !strings.Contains(strings.ToLower(e.Version+" "+e.Summary), query) {
					continue
				}
				filtered = append(filtered, e)
			}
			if len(filtered) > limit {
				filtered = filtered[:limit]
			}
			if *jsonOutput {
				return json.NewEncoder(c.OutOrStdout()).Encode(map[string]any{"entries": filtered})
			}
			if len(filtered) == 0 {
				_, err = fmt.Fprintln(c.OutOrStdout(), "No changelog entries found.")
				return err
			}
			for _, e := range filtered {
				if e.Date != "" {
					if _, err := fmt.Fprintf(c.OutOrStdout(), "%s  %s  %s\n", e.Version, e.Date, e.Summary); err != nil {
						return err
					}
					continue
				}
				_, err = fmt.Fprintf(c.OutOrStdout(), "%s  %s\n", e.Version, e.Summary)
				if err != nil {
					return err
				}
			}
			return nil
		},
	}
	cmd.Flags().IntVar(&limit, "limit", 20, "maximum entries to show")
	cmd.Flags().BoolVar(&onlyCLI, "only-cli", false, "only show releases (default: all local entries)")
	_ = onlyCLI // accepted for Entire parity; Trace's changelog is CLI-only
	return cmd
}

var changelogHeading = regexp.MustCompile(`^## \[(v?\d[^\]]*)\] - (\d{4}-\d{2}-\d{2})`)

// changelogEntries reads CHANGELOG.md headings in the repo root, falling
// back to `git tag --list --sort=-creatordate`.
func changelogEntries(root string) ([]changelogEntry, error) {
	data, err := os.ReadFile(filepath.Join(root, "CHANGELOG.md"))
	if err == nil {
		var entries []changelogEntry
		for _, line := range strings.Split(string(data), "\n") {
			if m := changelogHeading.FindStringSubmatch(line); m != nil {
				entries = append(entries, changelogEntry{Version: m[1], Date: m[2]})
				continue
			}
			// First bullet under a heading is the entry's summary.
			if len(entries) > 0 && entries[len(entries)-1].Summary == "" && strings.HasPrefix(line, "- ") {
				entries[len(entries)-1].Summary = strings.TrimSpace(line[2:])
			}
		}
		if len(entries) > 0 {
			return entries, nil
		}
	}
	out, err := exec.Command("git", "-C", root, "tag", "--list", "--sort=-creatordate").Output()
	if err != nil {
		return nil, fmt.Errorf("reading changelog: %w", err)
	}
	var entries []changelogEntry
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if line != "" {
			entries = append(entries, changelogEntry{Version: line})
		}
	}
	return entries, nil
}

func changelogRoot() (string, error) {
	out, err := exec.Command("git", "rev-parse", "--show-toplevel").Output()
	if err != nil {
		return "", fmt.Errorf("finding repository root: %w", err)
	}
	return strings.TrimSpace(string(out)), nil
}
