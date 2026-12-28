package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"

	"github.com/spf13/cobra"
)

const workflowPath = ".github/workflows/trace-notes.yml"

// Limit the trigger to a literal branch. GitHub also accepts patterns and
// expressions in workflows.
func notesWorkflow(branch string) (string, error) {
	if branch == "HEAD" || strings.HasPrefix(branch, "-") || strings.HasSuffix(branch, ".") || strings.Contains(branch, "..") {
		return "", fmt.Errorf("invalid target branch %q", branch)
	}
	for part := range strings.SplitSeq(branch, "/") {
		if part == "" || part[0] == '.' || strings.HasSuffix(part, ".lock") {
			return "", fmt.Errorf("invalid target branch %q", branch)
		}
		for _, c := range part {
			if !(c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '.' || c == '-' || c == '_') {
				return "", errors.New("use a literal target branch with letters A-Z or a-z, digits, dots, underscores, hyphens or slashes")
			}
		}
	}
	return fmt.Sprintf(`# Commit trusted public keys in .trace-keys. Set TRACE_NOTES_SIGNING_KEY in
# repository secrets. Publish source notes with trace notes push before merging.
name: Trace attribution
on:
  push:
    branches: ['%s']
permissions:
  contents: write
  pull-requests: read
jobs:
  carry:
    runs-on: ubuntu-latest
    timeout-minutes: 15
    steps:
      - uses: actions/checkout@3d3c42e5aac5ba805825da76410c181273ba90b1
        with:
          fetch-depth: 0
      - uses: UseTrace-SI/trace-cli/actions/notes-carry@87f6e6bbe308ff2089acf2f8bb826c72a1fcc5ab
        with:
          trace-version: v0.0.3
          signing-key: ${{ secrets.TRACE_NOTES_SIGNING_KEY }}
          require-signed: "true"
`, branch), nil
}

func notesGitHubCommand(repoPath *string, jsonOutput *bool) *cobra.Command {
	var branch string
	var write bool
	cmd := &cobra.Command{
		Use: "github", Short: "Preview a GitHub Actions workflow for automatic squash attribution", Args: cobra.NoArgs,
		Long: "Print the workflow for a trusted target branch. --write creates " + workflowPath + " locally. " +
			"Review it, commit public keys in .trace-keys, configure the TRACE_NOTES_SIGNING_KEY Actions secret " +
			"and publish contributor notes before merging. This command never pushes or stages files.",
		RunE: func(c *cobra.Command, _ []string) error {
			content, err := notesWorkflow(branch)
			if err != nil {
				return err
			}
			state := "preview"
			if write {
				root, err := rootFromFlag(*repoPath)
				if err != nil {
					return err
				}
				state, err = saveNotesWorkflow(root, content)
				if err != nil {
					return err
				}
			}
			if *jsonOutput {
				return json.NewEncoder(c.OutOrStdout()).Encode(map[string]string{
					"status": state, "path": workflowPath, "branch": branch, "workflow": content,
				})
			}
			if write {
				_, err = fmt.Fprintf(c.OutOrStdout(), "%s %s\nReview the workflow, commit public keys in .trace-keys and set TRACE_NOTES_SIGNING_KEY in Actions secrets.\n", state, workflowPath)
			} else {
				_, err = fmt.Fprint(c.OutOrStdout(), content)
			}
			return err
		},
	}
	cmd.Flags().StringVar(&branch, "branch", "main", "trusted target branch for the push trigger")
	cmd.Flags().BoolVar(&write, "write", false, "create "+workflowPath+" without replacing an existing workflow")
	return cmd
}

func saveNotesWorkflow(root, content string) (string, error) {
	dir, err := os.OpenRoot(root)
	if err != nil {
		return "", err
	}
	defer dir.Close()
	for _, name := range []string{".github", ".github/workflows"} {
		if err = dir.Mkdir(name, 0755); err == nil {
			continue
		}
		if !errors.Is(err, fs.ErrExist) {
			return "", err
		}
		if info, err := dir.Lstat(name); err != nil || !info.IsDir() {
			return "", fmt.Errorf("expected a directory at %s", name)
		}
	}
	f, err := dir.OpenFile(workflowPath, os.O_EXCL|os.O_CREATE|os.O_WRONLY, 0644)
	if errors.Is(err, fs.ErrExist) {
		if info, err := dir.Lstat(workflowPath); err == nil && info.Mode().IsRegular() && info.Size() == int64(len(content)) {
			if prior, err := dir.ReadFile(workflowPath); err == nil && string(prior) == content {
				return "unchanged", nil
			}
		}
		return "", fmt.Errorf("%s already exists, review the preview before editing it", workflowPath)
	}
	if err != nil {
		return "", err
	}
	_, writeErr := f.WriteString(content)
	if err = errors.Join(writeErr, f.Close()); err != nil {
		return "", errors.Join(err, dir.Remove(workflowPath))
	}
	return "created", nil
}
