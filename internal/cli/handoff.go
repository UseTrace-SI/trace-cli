package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/UseTrace-SI/trace-cli/internal/engine"
	"github.com/UseTrace-SI/trace-cli/internal/id"
	mcpserver "github.com/UseTrace-SI/trace-cli/internal/mcp"
	"github.com/UseTrace-SI/trace-cli/internal/repo"
	"github.com/spf13/cobra"
)

func handoffCommand(repoPath *string, jsonOutput *bool) *cobra.Command {
	var out string
	var includeExcluded bool
	cmd := &cobra.Command{Use: "handoff", Short: "Export a portable handoff bundle with context for another machine/agent", RunE: func(c *cobra.Command, _ []string) error {
		root, err := initializedRoot(*repoPath)
		if err != nil {
			return err
		}
		// The bundle holds the redacted history and the context file recent
		// prompts. By default both go to a new private directory under the
		// Git-excluded .trace directory, never into the working tree.
		target := out
		var ctxFile string
		if target == "" {
			dir, err := newHandoffDir(root)
			if err != nil {
				return err
			}
			target = filepath.Join(dir, "trace-handoff.tar.gz")
			ctxFile = filepath.Join(dir, "context.md")
		} else {
			ctxFile = handoffContextPath(target)
			// An explicit path inside the working tree is excluded from Git
			// so neither file can be committed by accident.
			for _, path := range []string{target, ctxFile} {
				if err := excludeWorktreeFile(root, path); err != nil {
					return err
				}
			}
		}
		excluded, err := exportBundle(root, target, bundleOptions{IncludeExcludedHistory: includeExcluded})
		if err != nil {
			return err
		}
		e, err := engine.Open(root)
		if err != nil {
			return err
		}
		defer e.Close()
		ctx, err := mcpserver.GetContext(c.Context(), e, mcpserver.ContextInput{Query: "recent work", Limit: 10})
		if err != nil {
			return err
		}
		var b bytes.Buffer
		fmt.Fprintln(&b, "# Trace handoff context")
		for _, s := range ctx.Steps {
			fmt.Fprintf(&b, "- step %d [%s]: %s\n", s.Step, s.Agent, s.Prompt)
		}
		for _, m := range ctx.Brain.Memories {
			fmt.Fprintf(&b, "- memory [%s]: %s\n", m.Scope, m.Content)
		}
		for _, s := range ctx.Graph.Symbols {
			fmt.Fprintf(&b, "- symbol %s:%d %s %s\n", s.File, s.Line, s.Kind, s.Name)
		}
		if err := writePrivateFile(ctxFile, func(w io.Writer) error {
			_, err := w.Write(b.Bytes())
			return err
		}); err != nil {
			return fmt.Errorf("writing handoff context: %w", err)
		}
		if *jsonOutput {
			if err := reportExcludedHistory(nil, c.ErrOrStderr(), excluded, includeExcluded); err != nil {
				return err
			}
			return json.NewEncoder(c.OutOrStdout()).Encode(map[string]any{"path": target, "context": ctxFile, "historical_paths_now_excluded": nonNil(excluded), "excluded_history_included": includeExcluded})
		}
		fmt.Fprintf(c.OutOrStdout(), "handoff bundle: %s\ncontext: %s\n", target, ctxFile)
		return reportExcludedHistory(c.OutOrStdout(), c.ErrOrStderr(), excluded, includeExcluded)
	}}
	cmd.Flags().StringVar(&out, "out", "", "output bundle path (default: a new directory under .trace/handoff)")
	cmd.Flags().BoolVar(&includeExcluded, "include-excluded-history", false, "keep snapshots of since-excluded credential files instead of leaving them out")
	return cmd
}

// newHandoffDir creates .trace/handoff/<ULID> with mode 0700.
func newHandoffDir(root string) (string, error) {
	parent := filepath.Join(repo.TraceDir(root), "handoff")
	if err := os.MkdirAll(parent, 0700); err != nil {
		return "", fmt.Errorf("creating handoff directory: %w", err)
	}
	name, err := id.New()
	if err != nil {
		return "", err
	}
	dir := filepath.Join(parent, name)
	if err := os.Mkdir(dir, 0700); err != nil {
		return "", fmt.Errorf("creating handoff directory: %w", err)
	}
	return dir, nil
}

// handoffContextPath names the context file written beside an explicit
// bundle path: handoff.tar.gz gets handoff-context.md.
func handoffContextPath(bundle string) string {
	base := bundle
	for _, suffix := range []string{".tar.gz", ".tgz"} {
		if strings.HasSuffix(base, suffix) && len(base) > len(suffix) {
			base = strings.TrimSuffix(base, suffix)
			break
		}
	}
	return base + "-context.md"
}

// excludeWorktreeFile adds an anchored pattern for path to the repository's
// Git exclude file when path lies in the working tree outside .trace.
func excludeWorktreeFile(root, path string) error {
	rel, inside, err := worktreeRelative(root, path)
	if err != nil || !inside {
		return err
	}
	if strings.ContainsAny(rel, "\n\r") {
		return fmt.Errorf("refusing to write a handoff file whose name contains a line break inside the repository: %q", rel)
	}
	if rel == ".trace" || strings.HasPrefix(rel, ".trace/") {
		return nil
	}
	return appendGitExclude(root, "/"+gitignoreEscape(rel))
}

// worktreeRelative returns path relative to root, with forward slashes, and
// whether it lies inside root. The parent directory must exist.
func worktreeRelative(root, path string) (string, bool, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", false, err
	}
	dir, err := filepath.EvalSymlinks(filepath.Dir(abs))
	if err != nil {
		return "", false, fmt.Errorf("handoff output directory: %w", err)
	}
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", false, err
	}
	rel, err := filepath.Rel(realRoot, filepath.Join(dir, filepath.Base(abs)))
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", false, nil
	}
	return filepath.ToSlash(rel), true, nil
}

// gitignoreEscape quotes the characters gitignore patterns treat specially.
func gitignoreEscape(rel string) string {
	var b strings.Builder
	for _, r := range rel {
		if strings.ContainsRune(`\*?[`, r) {
			b.WriteByte('\\')
		}
		b.WriteRune(r)
	}
	escaped := b.String()
	trimmed := strings.TrimRight(escaped, " ")
	return trimmed + strings.Repeat(`\ `, len(escaped)-len(trimmed))
}

// appendGitExclude adds line to the repository's Git exclude file unless it
// is already there.
func appendGitExclude(root, line string) error {
	p, err := gitExcludePath(root)
	if err != nil {
		return err
	}
	b, err := os.ReadFile(p)
	if err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("reading git exclude: %w", err)
	}
	for _, existing := range strings.Split(string(b), "\n") {
		if existing == line {
			return nil
		}
	}
	if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
		return fmt.Errorf("creating git info directory: %w", err)
	}
	f, err := os.OpenFile(p, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return fmt.Errorf("opening git exclude: %w", err)
	}
	prefix := ""
	if len(b) > 0 && !bytes.HasSuffix(b, []byte{'\n'}) {
		prefix = "\n"
	}
	if _, err := f.WriteString(prefix + line + "\n"); err != nil {
		f.Close()
		return fmt.Errorf("writing git exclude: %w", err)
	}
	return f.Close()
}
