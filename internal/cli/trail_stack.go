package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os/exec"
	"sort"
	"strings"

	"github.com/UseTrace-SI/trace-cli/internal/engine"
	"github.com/spf13/cobra"
)

const (
	maxGitHubPRListResponse = 4 << 20
	maxGitHubPRList         = 200
	maxTrailStackCommits    = 200
)

// trailStackCommit is one recorded commit in the trail's step range.
type trailStackCommit struct {
	Step    int64  `json:"step"`
	SHA     string `json:"sha"`
	Subject string `json:"subject,omitempty"`
}

// trailStackPull is a pull request resolved from the trail's commits, with
// its place in a base-ref chain.
type trailStackPull struct {
	Number  int64  `json:"number"`
	Title   string `json:"title"`
	State   string `json:"state"`
	HeadRef string `json:"head_ref"`
	BaseRef string `json:"base_ref"`
	HeadSHA string `json:"head_sha,omitempty"`
	BaseSHA string `json:"base_sha,omitempty"`
	URL     string `json:"url,omitempty"`
	Draft   bool   `json:"draft,omitempty"`
	Parent  int64  `json:"parent,omitempty"`
	Depth   int    `json:"depth"`
	InTrail bool   `json:"in_trail"`
}

type trailStackReport struct {
	TrailID      string             `json:"trail_id"`
	Title        string             `json:"title"`
	BaseStep     int64              `json:"base_step"`
	HeadStep     int64              `json:"head_step"`
	Base         string             `json:"base,omitempty"`
	Head         string             `json:"head,omitempty"`
	Branches     []string           `json:"branches,omitempty"`
	Commits      []trailStackCommit `json:"commits"`
	Source       string             `json:"source"`
	PullRequests []trailStackPull   `json:"pull_requests"`
	Note         string             `json:"note,omitempty"`
}

// trailStackCommits collects the distinct Git heads recorded by the trail's
// keyframes, oldest step first, with their commit subjects.
func trailStackCommits(ctx context.Context, e *engine.Engine, root string, trail trailRecord) ([]trailStackCommit, error) {
	rows, err := e.DB.Query(`SELECT seq,git_head FROM keyframes
WHERE seq BETWEEN ? AND ? AND git_head IS NOT NULL AND git_head<>'' ORDER BY seq LIMIT ?`,
		trail.BaseStep, trail.HeadStep, maxTrailStackCommits+1)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	commits := []trailStackCommit{}
	seen := map[string]bool{}
	for rows.Next() {
		var step int64
		var sha string
		if err := rows.Scan(&step, &sha); err != nil {
			return nil, err
		}
		if seen[sha] {
			continue
		}
		seen[sha] = true
		commits = append(commits, trailStackCommit{Step: step, SHA: sha})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(commits) > maxTrailStackCommits {
		return nil, fmt.Errorf("the trail records more than %d commits; narrow its step range", maxTrailStackCommits)
	}
	for i := range commits {
		if subject, err := reviewGit(ctx, root, "show", "-s", "--format=%s", commits[i].SHA); err == nil {
			commits[i].Subject = strings.TrimSpace(subject)
		}
	}
	return commits, nil
}

// trailStackBranches lists the local branches that contain head. It only
// reads refs.
func trailStackBranches(ctx context.Context, root, head string) []string {
	if head == "" {
		return nil
	}
	out, err := reviewGit(ctx, root, "branch", "--contains", head, "--format=%(refname:short)")
	if err != nil {
		return nil
	}
	branches := []string{}
	for line := range strings.Lines(out) {
		if name := strings.TrimSpace(line); name != "" {
			branches = append(branches, name)
		}
	}
	sort.Strings(branches)
	return branches
}

// fetchGitHubPullRequests lists recent pull requests with one read-only gh
// call. It never changes GitHub or Git.
func fetchGitHubPullRequests(ctx context.Context, root string) ([]trailStackPull, error) {
	data, err := runGitHubCLI(ctx, root, maxGitHubPRListResponse, "pr", "list",
		"--state", "all", "--limit", fmt.Sprint(maxGitHubPRList),
		"--json", "number,title,state,headRefName,baseRefName,headRefOid,baseRefOid,url,isDraft")
	if err != nil {
		return nil, err
	}
	var raw []struct {
		Number      int64  `json:"number"`
		Title       string `json:"title"`
		State       string `json:"state"`
		HeadRefName string `json:"headRefName"`
		BaseRefName string `json:"baseRefName"`
		HeadRefOid  string `json:"headRefOid"`
		BaseRefOid  string `json:"baseRefOid"`
		URL         string `json:"url"`
		IsDraft     bool   `json:"isDraft"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("reading GitHub pull requests: %w", err)
	}
	pulls := make([]trailStackPull, 0, len(raw))
	for _, pr := range raw {
		if pr.Number <= 0 {
			continue
		}
		pulls = append(pulls, trailStackPull{
			Number: pr.Number, Title: pr.Title, State: pr.State,
			HeadRef: pr.HeadRefName, BaseRef: pr.BaseRefName,
			HeadSHA: pr.HeadRefOid, BaseSHA: pr.BaseRefOid, URL: pr.URL, Draft: pr.IsDraft,
		})
	}
	sort.Slice(pulls, func(i, j int) bool { return pulls[i].Number < pulls[j].Number })
	return pulls, nil
}

// stackPullRequests marks the pull requests the trail reached and links
// parent/child pull requests when one's base is another's head.
func stackPullRequests(pulls []trailStackPull, commits []trailStackCommit, branches []string) []trailStackPull {
	if len(pulls) == 0 {
		return []trailStackPull{}
	}
	commitSet := make(map[string]bool, len(commits))
	for _, c := range commits {
		commitSet[c.SHA] = true
	}
	branchSet := make(map[string]bool, len(branches))
	for _, b := range branches {
		branchSet[b] = true
	}
	matched := false
	for i := range pulls {
		p := &pulls[i]
		p.InTrail = commitSet[p.HeadSHA] || branchSet[p.HeadRef]
		matched = matched || p.InTrail
	}
	if !matched {
		return []trailStackPull{}
	}
	parentOf := make([]int, len(pulls))
	for i := range parentOf {
		parentOf[i] = -1
	}
	for i := range pulls {
		// An exact commit match is stronger than a branch name.
		for j := range pulls {
			if i != j && pulls[i].BaseSHA != "" && pulls[j].HeadSHA == pulls[i].BaseSHA {
				parentOf[i] = j
				break
			}
		}
		if parentOf[i] == -1 {
			for j := range pulls {
				if i != j && pulls[i].BaseRef != "" && pulls[j].HeadRef == pulls[i].BaseRef {
					parentOf[i] = j
					break
				}
			}
		}
	}
	// Cut cycles so depth and the tree walk terminate.
	for i := range parentOf {
		seen := map[int]bool{i: true}
		for cur := i; parentOf[cur] != -1; {
			next := parentOf[cur]
			if seen[next] {
				parentOf[i] = -1
				break
			}
			seen[next] = true
			cur = next
		}
	}
	// Keep the whole chain around a matched pull request, not unrelated ones.
	keep := make([]bool, len(pulls))
	queue := []int{}
	for i := range pulls {
		if pulls[i].InTrail {
			keep[i] = true
			queue = append(queue, i)
		}
	}
	for len(queue) > 0 {
		i := queue[0]
		queue = queue[1:]
		if parentOf[i] != -1 && !keep[parentOf[i]] {
			keep[parentOf[i]] = true
			queue = append(queue, parentOf[i])
		}
		for j := range pulls {
			if parentOf[j] == i && !keep[j] {
				keep[j] = true
				queue = append(queue, j)
			}
		}
	}
	children := make(map[int][]int, len(pulls))
	roots := []int{}
	for i := range pulls {
		if !keep[i] {
			continue
		}
		if parentOf[i] != -1 && keep[parentOf[i]] {
			children[parentOf[i]] = append(children[parentOf[i]], i)
		} else {
			roots = append(roots, i)
		}
	}
	out := make([]trailStackPull, 0, len(pulls))
	visited := make([]bool, len(pulls))
	var visit func(i, depth int)
	visit = func(i, depth int) {
		if visited[i] {
			return
		}
		visited[i] = true
		p := pulls[i]
		p.Depth = depth
		if parentOf[i] != -1 && keep[parentOf[i]] {
			p.Parent = pulls[parentOf[i]].Number
		}
		out = append(out, p)
		for _, child := range children[i] {
			visit(child, depth+1)
		}
	}
	for _, root := range roots {
		visit(root, 0)
	}
	return out
}

// trailStackCommand shows the trail's recorded commits as branches and
// stacked pull requests. Every Git and GitHub call is read-only.
func trailStackCommand(repoPath *string, jsonOutput *bool) *cobra.Command {
	var local bool
	cmd := &cobra.Command{
		Use:   "stack <trail>",
		Args:  cobra.ExactArgs(1),
		Short: "Show a trail's commits as branches and stacked pull requests (read-only)",
		Long: "Resolve the commits recorded in a trail's step range to local branches and GitHub pull " +
			"requests. Pull requests are shown as a tree when one's base ref is another's head ref. " +
			"Without gh (or with --local) the local commit range is shown instead. Nothing is changed: " +
			"no branch, commit or pull request is created or updated.",
		RunE: func(c *cobra.Command, args []string) error {
			root, err := initializedRoot(*repoPath)
			if err != nil {
				return err
			}
			e, err := engine.Open(root)
			if err != nil {
				return err
			}
			defer e.Close()
			trail, err := loadTrail(e, args[0])
			if err != nil {
				return err
			}
			commits, err := trailStackCommits(c.Context(), e, root, trail)
			if err != nil {
				return fmt.Errorf("reading trail commits: %w", err)
			}
			report := trailStackReport{TrailID: trail.ID, Title: trail.Title, BaseStep: trail.BaseStep,
				HeadStep: trail.HeadStep, Commits: commits, Source: "local", PullRequests: []trailStackPull{}}
			if len(commits) > 0 {
				report.Base, report.Head = commits[0].SHA, commits[len(commits)-1].SHA
				report.Branches = trailStackBranches(c.Context(), root, report.Head)
			}
			if local {
				report.Note = "local view requested"
			} else if len(commits) == 0 {
				report.Note = "no commits recorded in this trail's step range"
			} else if _, err := exec.LookPath("gh"); err != nil {
				report.Note = "GitHub CLI (gh) not found"
			} else {
				pulls, err := fetchGitHubPullRequests(c.Context(), root)
				if err != nil {
					return err
				}
				report.Source = "github"
				report.PullRequests = stackPullRequests(pulls, commits, report.Branches)
			}
			if *jsonOutput {
				return json.NewEncoder(c.OutOrStdout()).Encode(report)
			}
			return printTrailStack(c.OutOrStdout(), report)
		},
	}
	cmd.Flags().BoolVar(&local, "local", false, "skip GitHub and show the local commit range")
	return cmd
}

func printTrailStack(w io.Writer, report trailStackReport) error {
	if _, err := fmt.Fprintf(w, "Trail %s: %s (steps %d..%d)\n", report.TrailID, report.Title, report.BaseStep, report.HeadStep); err != nil {
		return err
	}
	if report.Base != "" {
		if _, err := fmt.Fprintf(w, "Commits %s..%s (%d)\n", shortHead(report.Base), shortHead(report.Head), len(report.Commits)); err != nil {
			return err
		}
	}
	if len(report.Branches) > 0 {
		if _, err := fmt.Fprintf(w, "Branches: %s\n", strings.Join(report.Branches, ", ")); err != nil {
			return err
		}
	}
	switch report.Source {
	case "github":
		if _, err := fmt.Fprintln(w, "Source: GitHub pull requests (read-only)"); err != nil {
			return err
		}
		if len(report.PullRequests) == 0 {
			if _, err := fmt.Fprintln(w, "No pull requests matched the trail's commits."); err != nil {
				return err
			}
		}
		for _, pr := range report.PullRequests {
			state := strings.ToUpper(pr.State)
			if pr.Draft {
				state += " draft"
			}
			marker := ""
			if pr.InTrail {
				marker = " [trail]"
			}
			if _, err := fmt.Fprintf(w, "%s#%d  %s -> %s  %s  %s%s\n",
				strings.Repeat("  ", pr.Depth), pr.Number, pr.HeadRef, pr.BaseRef, state, pr.Title, marker); err != nil {
				return err
			}
		}
	default:
		if report.Note != "" {
			if _, err := fmt.Fprintf(w, "Source: local (%s)\n", report.Note); err != nil {
				return err
			}
		} else {
			if _, err := fmt.Fprintln(w, "Source: local"); err != nil {
				return err
			}
		}
	}
	if len(report.Commits) == 0 {
		_, err := fmt.Fprintln(w, "No commits recorded in this trail's step range.")
		return err
	}
	if report.Source != "github" || len(report.PullRequests) == 0 {
		if _, err := fmt.Fprintln(w, "Commits:"); err != nil {
			return err
		}
		const display = 50
		for i, commit := range report.Commits {
			if i == display {
				if _, err := fmt.Fprintf(w, "  ... %d more\n", len(report.Commits)-display); err != nil {
					return err
				}
				break
			}
			if _, err := fmt.Fprintf(w, "  step %-4d %s  %s\n", commit.Step, shortHead(commit.SHA), commit.Subject); err != nil {
				return err
			}
		}
	}
	return nil
}
