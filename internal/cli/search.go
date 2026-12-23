package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/UseTrace-SI/trace-cli/internal/engine"
	"github.com/UseTrace-SI/trace-cli/internal/historysearch"
	"github.com/UseTrace-SI/trace-cli/internal/search"
	"github.com/spf13/cobra"
)

func searchCommand(repoPath *string, jsonOutput *bool) *cobra.Command {
	var limit int
	var scope, editedPath, rank, sourceSpec, typesSpec string
	var fuzzy, allRepos, compact bool
	cmd := &cobra.Command{Use: "search [terms...]", Short: "Search prompts, replies, memories and code", RunE: func(c *cobra.Command, args []string) error {
		// --types is an alias for --source.
		if typesSpec != "" && sourceSpec != "" && sourceSpec != "all" {
			return fmt.Errorf("use --types or --source, not both")
		}
		if typesSpec != "" {
			sourceSpec = typesSpec
		}
		sources, err := search.ParseSources(sourceSpec)
		if err != nil {
			return err
		}
		if limit < 1 {
			return fmt.Errorf("limit must be positive")
		}
		historyRequested := search.Contains(sources, search.History)
		for _, flag := range []string{"scope", "edited-path", "fuzzy", "all-repos", "rank"} {
			if c.Flags().Changed(flag) && !historyRequested {
				return fmt.Errorf("--%s requires --source history", flag)
			}
		}
		query := strings.Join(args, " ")
		if query == "" && !(editedPath != "" && historyRequested) {
			return fmt.Errorf("provide search terms or an edited path")
		}
		var roots []string
		var root string
		if allRepos {
			filepath.Walk(".", func(path string, info os.FileInfo, err error) error {
				if err != nil || !info.IsDir() {
					return nil
				}
				if info.Name() == ".trace" {
					roots = append(roots, filepath.Dir(path))
					return filepath.SkipDir
				}
				return nil
			})
			if len(roots) == 0 {
				roots = append(roots, ".")
			}
		} else {
			root, err = initializedRoot(*repoPath)
			if err != nil {
				return err
			}
			roots = append(roots, root)
		}
		out := search.Output{Query: query}
		if search.Contains(sources, search.Trails) || search.Contains(sources, search.Sessions) {
			if allRepos {
				out.Set(search.Trails, search.Unavailable("not searched across repositories with --all-repos"))
				out.Set(search.Sessions, search.Unavailable("not searched across repositories with --all-repos"))
			} else if query == "" {
				out.Set(search.Trails, search.Unavailable("no search terms"))
				out.Set(search.Sessions, search.Unavailable("no search terms"))
			} else {
				e, err := engine.Open(root)
				if err != nil {
					out.Set(search.Trails, search.Error(err.Error()))
					out.Set(search.Sessions, search.Error(err.Error()))
				} else {
					trails, sessions, err := searchLocalTypes(e.DB.DB, query, limit)
					e.Close()
					if err != nil {
						out.Set(search.Trails, search.Error(err.Error()))
						out.Set(search.Sessions, search.Error(err.Error()))
					} else {
						if search.Contains(sources, search.Trails) {
							out.Set(search.Trails, trails)
						}
						if search.Contains(sources, search.Sessions) {
							out.Set(search.Sessions, sessions)
						}
					}
				}
			}
		}
		if historyRequested {
			hits, err := searchHistory(roots, allRepos, historysearch.Options{
				Query: query, Scope: scope, EditedPath: editedPath, Limit: limit, Fuzzy: fuzzy, Rank: rank, Imported: true,
			})
			if err != nil {
				out.Set(search.History, search.Error(err.Error()))
			} else {
				out.Set(search.History, search.OK(search.FromHistory(hits)))
			}
		}
		for _, name := range []string{search.Memory, search.Code} {
			if !search.Contains(sources, name) {
				continue
			}
			var source search.Source
			switch {
			case allRepos:
				source = search.Unavailable("not searched across repositories with --all-repos")
			case query == "":
				source = search.Unavailable("no search terms")
			case name == search.Memory:
				source = search.MemorySource(c.Context(), root, query, limit)
			default:
				source = search.CodeSource(c.Context(), root, query, limit)
			}
			out.Set(name, source)
		}
		if *jsonOutput {
			if err := json.NewEncoder(c.OutOrStdout()).Encode(out); err != nil {
				return err
			}
			return searchFailure(out, sources)
		}
		if compact {
			lines := search.CompactLines(out, sources)
			if len(lines) == 0 {
				if _, err := fmt.Fprintln(c.OutOrStdout(), "No matches."); err != nil {
					return err
				}
			}
			for _, line := range lines {
				if _, err := fmt.Fprintln(c.OutOrStdout(), line); err != nil {
					return err
				}
			}
			return searchFailure(out, sources)
		}
		total := 0
		if history := out.Get(search.History); history != nil {
			for _, h := range history.Results {
				total++
				line := fmt.Sprintf("%d  %-12s  %s", h.Step, h.Agent, h.Text)
				if h.Kind == "imported_turn" {
					line = fmt.Sprintf("session %s  %-12s  %s", h.ID, h.Agent+" (imported)", h.Text)
				}
				if h.Repo != "" {
					line = h.Repo + "  " + line
				}
				if _, err := fmt.Fprintln(c.OutOrStdout(), line); err != nil {
					return err
				}
				if h.Snippet != "" {
					if _, err := fmt.Fprintf(c.OutOrStdout(), "     %s\n", h.Snippet); err != nil {
						return err
					}
				}
			}
		}
		if memory := out.Get(search.Memory); memory != nil {
			for _, m := range memory.Results {
				total++
				line := m.Text
				if m.ID != "" {
					line = m.ID + "  " + line
				}
				if _, err := fmt.Fprintln(c.OutOrStdout(), "memory  "+line); err != nil {
					return err
				}
			}
		}
		if code := out.Get(search.Code); code != nil {
			for _, r := range code.Results {
				total++
				location := r.Path
				if location != "" && r.Line > 0 {
					location = fmt.Sprintf("%s:%d", r.Path, r.Line)
				}
				line := strings.TrimSpace(strings.Join([]string{location, r.Kind, r.Text}, "  "))
				if _, err := fmt.Fprintln(c.OutOrStdout(), "code  "+line); err != nil {
					return err
				}
			}
		}
		if trails := out.Get(search.Trails); trails != nil {
			for _, r := range trails.Results {
				total++
				if _, err := fmt.Fprintf(c.OutOrStdout(), "trail  %s  %s%s\n", r.ID, r.Text, func() string {
					if r.Snippet != "" {
						return " — " + r.Snippet
					}
					return ""
				}()); err != nil {
					return err
				}
			}
		}
		if sessions := out.Get(search.Sessions); sessions != nil {
			for _, r := range sessions.Results {
				total++
				if _, err := fmt.Fprintf(c.OutOrStdout(), "session  %s  %s  %s\n", r.ID, r.Agent, r.Intent); err != nil {
					return err
				}
			}
		}
		if total == 0 {
			if _, err := fmt.Fprintln(c.OutOrStdout(), "No matches."); err != nil {
				return err
			}
		}
		if c.Flags().Changed("source") {
			for _, name := range sources {
				source := out.Get(name)
				if source == nil || source.Status == search.StatusOK {
					continue
				}
				line := name + ": " + source.Status
				if source.Reason != "" {
					line += " (" + source.Reason + ")"
				}
				if _, err := fmt.Fprintln(c.OutOrStdout(), line); err != nil {
					return err
				}
			}
		}
		return searchFailure(out, sources)
	}}
	cmd.Flags().IntVar(&limit, "limit", 20, "max results per source")
	cmd.Flags().StringVar(&scope, "scope", "all", "search all turn text or only turns or messages")
	cmd.Flags().StringVar(&editedPath, "edited-path", "", "only turns that edited a matching path (glob)")
	cmd.Flags().BoolVar(&fuzzy, "fuzzy", false, "match terms by prefix for typo-tolerant search")
	cmd.Flags().BoolVar(&allRepos, "all-repos", false, "search every repository under the current directory")
	cmd.Flags().StringVar(&rank, "rank", "recency", "rank history results by recency or relevance")
	cmd.Flags().StringVar(&sourceSpec, "source", "all", "sources to search: all, history, memory, code, trails or sessions (comma-separated)")
	cmd.Flags().StringVar(&typesSpec, "types", "", "alias for --source (history, memory, code, trails, sessions)")
	cmd.Flags().BoolVar(&compact, "compact", false, "print one line per result")
	return cmd
}

// searchHistory keeps the existing multi-repository behavior: with
// --all-repos an unreadable repository is skipped, otherwise its error is
// returned.
func searchHistory(roots []string, allRepos bool, opt historysearch.Options) ([]historysearch.Hit, error) {
	allHits := []historysearch.Hit{}
	for _, root := range roots {
		e, err := engine.Open(root)
		if err != nil {
			if !allRepos {
				return nil, err
			}
			continue
		}
		hits, err := historysearch.Search(e.DB.DB, opt)
		e.Close()
		if err != nil {
			if !allRepos {
				return nil, err
			}
			continue
		}
		for i := range hits {
			hits[i].Repo = root
		}
		allHits = append(allHits, hits...)
	}
	return allHits, nil
}

// searchFailure reports an error only when no requested source succeeded and
// at least one failed outright. A missing companion stays a graceful result.
func searchFailure(out search.Output, sources []string) error {
	succeeded, failed := 0, 0
	var reasons []string
	for _, name := range sources {
		source := out.Get(name)
		if source == nil {
			continue
		}
		switch source.Status {
		case search.StatusOK:
			succeeded++
		case search.StatusError:
			failed++
			reason := name
			if source.Reason != "" {
				reason += ": " + source.Reason
			}
			reasons = append(reasons, reason)
		}
	}
	if succeeded == 0 && failed > 0 {
		return fmt.Errorf("search failed in every requested source (%s)", strings.Join(reasons, "; "))
	}
	return nil
}
