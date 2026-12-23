package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/UseTrace-SI/trace-cli/internal/checks"
	"github.com/UseTrace-SI/trace-cli/internal/engine"
	"github.com/UseTrace-SI/trace-cli/internal/gitx"
	"github.com/spf13/cobra"
)

type trailOpenResult struct {
	TrailID   string `json:"trail_id"`
	Title     string `json:"title"`
	Branch    string `json:"branch"`
	Worktree  string `json:"worktree"`
	BriefPath string `json:"brief_path"`
	Agent     string `json:"agent,omitempty"`
	Launched  bool   `json:"launched"`
	Reused    bool   `json:"reused"`
}

func sanitizeTrailSlug(raw string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(raw) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '-', r == '_':
			b.WriteRune(r)
		default:
			b.WriteByte('-')
		}
	}
	slug := strings.Trim(b.String(), "-")
	if slug == "" {
		return "trail"
	}
	if len(slug) > 48 {
		slug = slug[:48]
	}
	return slug
}

// resolveTrailSelector loads a trail by exact ID, unique ID prefix, or unique
// case-insensitive title.
func resolveTrailSelector(e *engine.Engine, selector string) (trailDetail, error) {
	if t, err := loadTrailDetail(e, selector); err == nil {
		return t, nil
	}
	rows, err := e.DB.Query(`SELECT id,title FROM trails ORDER BY created_at DESC`)
	if err != nil {
		return trailDetail{}, fmt.Errorf("searching trails: %w", err)
	}
	defer rows.Close()
	var prefixMatches, titleMatches []string
	lower := strings.ToLower(strings.TrimSpace(selector))
	for rows.Next() {
		var idVal, title string
		if err := rows.Scan(&idVal, &title); err != nil {
			return trailDetail{}, err
		}
		if strings.HasPrefix(strings.ToLower(idVal), lower) {
			prefixMatches = append(prefixMatches, idVal)
		}
		if strings.ToLower(strings.TrimSpace(title)) == lower {
			titleMatches = append(titleMatches, idVal)
		}
	}
	if err := rows.Err(); err != nil {
		return trailDetail{}, err
	}
	candidates := prefixMatches
	if len(candidates) == 0 {
		candidates = titleMatches
	}
	switch len(candidates) {
	case 0:
		return trailDetail{}, fmt.Errorf("trail not found: %s", selector)
	case 1:
		return loadTrailDetail(e, candidates[0])
	default:
		return trailDetail{}, fmt.Errorf("ambiguous trail %q matches %d trails (%s)", selector, len(candidates), strings.Join(candidates, ", "))
	}
}

func checkedOutBranches(root string) map[string]string {
	out, err := exec.Command("git", "-C", root, "worktree", "list", "--porcelain").Output()
	if err != nil {
		return nil
	}
	branches := map[string]string{}
	var currentPath string
	for _, line := range strings.Split(string(out), "\n") {
		switch {
		case strings.HasPrefix(line, "worktree "):
			currentPath = filepath.Clean(filepath.FromSlash(strings.TrimPrefix(line, "worktree ")))
		case strings.HasPrefix(line, "branch refs/heads/"):
			b := strings.TrimPrefix(line, "branch refs/heads/")
			if currentPath != "" {
				branches[b] = currentPath
			}
		case line == "":
			currentPath = ""
		}
	}
	return branches
}

func resolveTrailBranchAndStart(ctx context.Context, e *engine.Engine, root string, trail trailRecord, explicitBranch string) (branch string, startRef string, err error) {
	commits, err := trailStackCommits(ctx, e, root, trail)
	if err != nil {
		return "", "", err
	}
	if len(commits) > 0 {
		startRef = commits[len(commits)-1].SHA
	} else {
		head, headErr := gitx.Head(root)
		if headErr != nil {
			return "", "", fmt.Errorf("repository has no commits to create a trail worktree from: %w", headErr)
		}
		startRef = head
	}
	if explicitBranch != "" {
		return explicitBranch, startRef, nil
	}
	checkedOut := checkedOutBranches(root)
	branches := trailStackBranches(ctx, root, startRef)
	for _, candidate := range branches {
		if candidate == "main" || candidate == "master" {
			continue
		}
		if _, busy := checkedOut[candidate]; !busy {
			return candidate, startRef, nil
		}
	}
	slug := sanitizeTrailSlug(trail.ID)
	candidate := "trace/trail-" + slug
	if _, busy := checkedOut[candidate]; busy {
		candidate = "trace/trail-" + slug + "-wt"
	}
	return candidate, startRef, nil
}

func buildTrailBriefMarkdown(e *engine.Engine, detail trailDetail, evals []checks.Eval, branch string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# Trail %s: %s\n\n", detail.ID, e.Redactor.Text(detail.Title))
	fmt.Fprintf(&b, "- **Kind:** %s\n", detail.Kind)
	fmt.Fprintf(&b, "- **Status:** %s\n", detail.Status)
	fmt.Fprintf(&b, "- **Branch:** %s\n", branch)
	fmt.Fprintf(&b, "- **Steps:** %d..%d\n", detail.BaseStep, detail.HeadStep)
	if strings.TrimSpace(detail.Goal) != "" {
		fmt.Fprintf(&b, "\n## Goal\n\n%s\n", e.Redactor.Text(detail.Goal))
	}
	var openFindings []trailFinding
	for _, f := range detail.Findings {
		if f.Status == "open" || f.Status == "addressed" || f.Status == "" {
			openFindings = append(openFindings, f)
		}
	}
	fmt.Fprintf(&b, "\n## Open Findings (%d)\n\n", len(openFindings))
	if len(openFindings) == 0 {
		b.WriteString("None recorded.\n")
	} else {
		for _, f := range openFindings {
			loc := f.File
			if f.Line > 0 {
				loc = fmt.Sprintf("%s:%d", loc, f.Line)
			}
			if loc != "" {
				fmt.Fprintf(&b, "- [%s] `%s` (%s): %s\n", f.Severity, loc, f.Status, e.Redactor.Text(f.Summary))
			} else {
				fmt.Fprintf(&b, "- [%s] (%s): %s\n", f.Severity, f.Status, e.Redactor.Text(f.Summary))
			}
		}
	}
	required := latestRequiredEvals(evals)
	if len(required) > 0 {
		b.WriteString("\n## Latest Required Evals\n\n")
		for _, ev := range required {
			fmt.Fprintf(&b, "- `%s`: %s (exit %d)\n", ev.Name, ev.Status, ev.ExitCode)
		}
	}
	return b.String()
}

func trailOpenCommand(repoPath *string, jsonOutput *bool) *cobra.Command {
	var branchFlag, dirFlag, agentFlag string
	var noLaunch bool
	cmd := &cobra.Command{
		Use:   "open <trail-id-or-title>",
		Args:  cobra.ExactArgs(1),
		Short: "Open a Git worktree for a trail, write a brief, and launch an agent",
		RunE: func(c *cobra.Command, args []string) error {
			root, err := initializedRoot(*repoPath)
			if err != nil {
				return err
			}
			if err := addExclude(root); err != nil {
				return err
			}
			e, err := engine.Open(root)
			if err != nil {
				return err
			}
			defer e.Close()

			detail, err := resolveTrailSelector(e, args[0])
			if err != nil {
				return err
			}
			if branchFlag != "" {
				if strings.HasPrefix(branchFlag, "-") {
					return fmt.Errorf("invalid branch name %q: must not start with '-'", branchFlag)
				}
				if err := exec.Command("git", "check-ref-format", "--branch", branchFlag).Run(); err != nil {
					return fmt.Errorf("invalid branch name %q", branchFlag)
				}
			}
			if strings.HasPrefix(dirFlag, "-") {
				return fmt.Errorf("invalid worktree directory %q: must not start with '-'", dirFlag)
			}
			selectedAgent := agentFlag
			if selectedAgent == "" && !noLaunch {
				if candidates := selectLaunchCandidates(discoverLaunchableAgents(root)); len(candidates) > 0 {
					selectedAgent = candidates[0].Name
				} else {
					selectedAgent = "claude-code"
				}
			}
			if !noLaunch {
				if _, _, err := agentLaunchCommand(selectedAgent, ""); err != nil {
					return err
				}
			}
			branch, startRef, err := resolveTrailBranchAndStart(c.Context(), e, root, detail.trailRecord, branchFlag)
			if err != nil {
				return err
			}
			slug := sanitizeTrailSlug(detail.ID)
			worktreeDir := dirFlag
			if worktreeDir == "" {
				worktreeDir = filepath.Join(root, ".trace", "worktrees", "trail-"+slug)
			} else if !filepath.IsAbs(worktreeDir) {
				worktreeDir = filepath.Join(root, worktreeDir)
			}
			worktreeDir = filepath.Clean(worktreeDir)
			canonicalTarget := worktreeDir
			if resolved, err := filepath.EvalSymlinks(worktreeDir); err == nil {
				canonicalTarget = resolved
			}

			existingWorktrees, err := gitx.WorktreeList(root)
			if err != nil {
				return err
			}
			reused := false
			for _, wt := range existingWorktrees {
				cleanWT := filepath.Clean(wt)
				if resolved, err := filepath.EvalSymlinks(cleanWT); err == nil {
					cleanWT = resolved
				}
				if cleanWT == canonicalTarget {
					reused = true
					break
				}
			}
			if !reused {
				if _, statErr := os.Stat(worktreeDir); statErr == nil {
					return fmt.Errorf("worktree path already exists and is not a registered worktree: %s", worktreeDir)
				}
				if err := os.MkdirAll(filepath.Dir(worktreeDir), 0700); err != nil {
					return fmt.Errorf("creating worktree parent: %w", err)
				}
				branchExists := exec.Command("git", "-C", root, "rev-parse", "--verify", "refs/heads/"+branch).Run() == nil
				var wtArgs []string
				if branchExists {
					wtArgs = []string{"-C", root, "worktree", "add", "--", worktreeDir, branch}
				} else {
					wtArgs = []string{"-C", root, "worktree", "add", "-b", branch, "--", worktreeDir, startRef}
				}
				if out, err := exec.Command("git", wtArgs...).CombinedOutput(); err != nil {
					return fmt.Errorf("creating trail worktree: %s: %w", strings.TrimSpace(string(out)), err)
				}
			}
			if err := addExclude(worktreeDir); err != nil {
				return err
			}
			evals, err := checks.List(c.Context(), e.DB, detail.ID)
			if err != nil {
				return err
			}
			briefDir := filepath.Join(worktreeDir, ".trace")
			if err := os.MkdirAll(briefDir, 0700); err != nil {
				return fmt.Errorf("creating brief directory: %w", err)
			}
			_ = os.WriteFile(filepath.Join(briefDir, "trail-worktree"), []byte(detail.ID+"\n"), 0600)
			briefPath := filepath.Join(briefDir, "trail-brief-"+slug+".md")
			briefBody := buildTrailBriefMarkdown(e, detail, evals, branch)
			if err := os.WriteFile(briefPath, []byte(briefBody), 0600); err != nil {
				return fmt.Errorf("writing trail brief: %w", err)
			}

			result := trailOpenResult{
				TrailID:   detail.ID,
				Title:     detail.Title,
				Branch:    branch,
				Worktree:  worktreeDir,
				BriefPath: briefPath,
				Agent:     selectedAgent,
				Launched:  !noLaunch,
				Reused:    reused,
			}
			if *jsonOutput {
				if err := json.NewEncoder(c.OutOrStdout()).Encode(result); err != nil {
					return err
				}
			} else {
				if _, err := fmt.Fprintf(c.OutOrStdout(), "Trail %s opened on %s at %s\nBrief: %s\n",
					result.TrailID, result.Branch, result.Worktree, result.BriefPath); err != nil {
					return err
				}
			}
			if noLaunch {
				return nil
			}
			prompt := fmt.Sprintf("Continue trail %s (%s). Review the trail brief at %s.", detail.ID, e.Redactor.Text(detail.Title), briefPath)
			return launchInteractiveAgent(selectedAgent, worktreeDir, prompt)
		},
	}
	cmd.Flags().StringVar(&branchFlag, "branch", "", "branch name to check out or create in the worktree")
	cmd.Flags().StringVar(&dirFlag, "dir", "", "worktree directory (default .trace/worktrees/trail-<id>)")
	cmd.Flags().StringVar(&agentFlag, "agent", "", "agent to launch in the worktree")
	cmd.Flags().BoolVar(&noLaunch, "no-launch", false, "prepare worktree and brief without launching an agent")
	return cmd
}
