package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"time"

	"github.com/UseTrace-SI/trace-cli/internal/engine"
	"github.com/UseTrace-SI/trace-cli/internal/review"
	"github.com/spf13/cobra"
)

const (
	maxGitHubThreadsResponse = 4 << 20
	maxGitHubThreadPages     = 20
	maxGitHubThreads         = 2000
)

// githubReviewThreadsQuery pages through the review threads of one pull
// request. Only the fields needed to match a finding are requested.
const githubReviewThreadsQuery = `query($owner: String!, $name: String!, $number: Int!, $cursor: String) {
  repository(owner: $owner, name: $name) {
    pullRequest(number: $number) {
      headRefOid
      reviewThreads(first: 100, after: $cursor) {
        pageInfo { hasNextPage endCursor }
        nodes { id isResolved isOutdated path line startLine originalLine originalStartLine }
      }
    }
  }
}`

const githubResolveThreadMutation = `mutation($thread: ID!) {
  resolveReviewThread(input: {threadId: $thread}) {
    thread { id isResolved }
  }
}`

// githubReviewThread is one pull request review thread. Line fields are
// zero when GitHub reports null (for example when a thread is outdated).
type githubReviewThread struct {
	ID                string `json:"id"`
	Path              string `json:"path"`
	Line              int    `json:"line,omitempty"`
	StartLine         int    `json:"start_line,omitempty"`
	OriginalLine      int    `json:"original_line,omitempty"`
	OriginalStartLine int    `json:"original_start_line,omitempty"`
	Resolved          bool   `json:"resolved"`
	Outdated          bool   `json:"outdated"`
}

// covers reports whether line falls in a GitHub start..end range. GitHub
// omits start for single-line comments and end for outdated ones.
func (t githubReviewThread) covers(start, end, line int) bool {
	if end == 0 {
		return false
	}
	if start == 0 || start > end {
		start = end
	}
	return line >= start && line <= end
}

type githubThreadNode struct {
	ID                string `json:"id"`
	IsResolved        bool   `json:"isResolved"`
	IsOutdated        bool   `json:"isOutdated"`
	Path              string `json:"path"`
	Line              *int   `json:"line"`
	StartLine         *int   `json:"startLine"`
	OriginalLine      *int   `json:"originalLine"`
	OriginalStartLine *int   `json:"originalStartLine"`
}

func (n githubThreadNode) thread() githubReviewThread {
	deref := func(v *int) int {
		if v == nil {
			return 0
		}
		return *v
	}
	return githubReviewThread{ID: n.ID, Path: n.Path, Line: deref(n.Line), StartLine: deref(n.StartLine),
		OriginalLine: deref(n.OriginalLine), OriginalStartLine: deref(n.OriginalStartLine),
		Resolved: n.IsResolved, Outdated: n.IsOutdated}
}

type githubThreadsResponse struct {
	Data struct {
		Repository struct {
			PullRequest struct {
				HeadRefOid    string `json:"headRefOid"`
				ReviewThreads struct {
					PageInfo struct {
						HasNextPage bool   `json:"hasNextPage"`
						EndCursor   string `json:"endCursor"`
					} `json:"pageInfo"`
					Nodes []githubThreadNode `json:"nodes"`
				} `json:"reviewThreads"`
			} `json:"pullRequest"`
		} `json:"repository"`
	} `json:"data"`
	Errors []struct {
		Message string `json:"message"`
	} `json:"errors"`
}

// runGitHubCLI runs gh in root with prompts and telemetry disabled. External
// error text is never returned: it may contain account information or API
// data.
func runGitHubCLI(parent context.Context, root string, limit int, args ...string) ([]byte, error) {
	gh, err := exec.LookPath("gh")
	if err != nil {
		return nil, fmt.Errorf("GitHub CLI (gh) is required on PATH")
	}
	ctx, cancel := context.WithTimeout(parent, 30*time.Second)
	defer cancel()
	process := exec.CommandContext(ctx, gh, args...)
	process.Dir = root
	process.Env = append(process.Environ(), "GH_PROMPT_DISABLED=1", "GH_NO_UPDATE_NOTIFIER=1",
		"GH_NO_EXTENSION_UPDATE_NOTIFIER=1", "GH_TELEMETRY=0", "GH_DEBUG=", "GH_FORCE_TTY=", "GH_PAGER=cat")
	process.WaitDelay = time.Second
	output := boundedOutput{limit: limit}
	var stderr boundedOutput
	process.Stdout = &output
	process.Stderr = &stderr
	if err := process.Run(); err != nil {
		if ctx.Err() != nil {
			return nil, fmt.Errorf("calling GitHub: %w", ctx.Err())
		}
		return nil, fmt.Errorf("GitHub request failed; check gh auth status, repository access, and your connection")
	}
	if output.truncated {
		return nil, fmt.Errorf("GitHub response exceeds %d MiB", limit>>20)
	}
	return output.data.Bytes(), nil
}

// trailGitHubTarget selects a pull request from a saved response or a URL.
func trailGitHubTarget(ctx context.Context, root, prFile, prURL string) (reviewTarget, error) {
	switch {
	case prFile != "" && prURL != "":
		return reviewTarget{}, fmt.Errorf("use either --github-pr or --github-pr-url")
	case prFile != "":
		return githubPRReviewTarget(ctx, root, prFile)
	case prURL != "":
		return githubPRURLReviewTarget(ctx, root, prURL)
	default:
		return reviewTarget{}, fmt.Errorf("--github-pr or --github-pr-url is required")
	}
}

// fetchGitHubReviewThreads lists every review thread of the pull request and
// verifies that its head is still the reviewed commit.
func fetchGitHubReviewThreads(ctx context.Context, root, repository string, number int64, head string) ([]githubReviewThread, error) {
	owner, name, ok := strings.Cut(repository, "/")
	if !ok || owner == "" || name == "" {
		return nil, fmt.Errorf("invalid GitHub repository %q", repository)
	}
	threads := make([]githubReviewThread, 0, 16)
	cursor := ""
	for page := 0; page < maxGitHubThreadPages; page++ {
		args := []string{"api", "graphql", "--hostname", "github.com",
			"-f", "query=" + githubReviewThreadsQuery,
			"-f", "owner=" + owner, "-f", "name=" + name,
			"-F", fmt.Sprintf("number=%d", number)}
		if cursor != "" {
			args = append(args, "-f", "cursor="+cursor)
		}
		data, err := runGitHubCLI(ctx, root, maxGitHubThreadsResponse, args...)
		if err != nil {
			return nil, err
		}
		var response githubThreadsResponse
		if err := json.Unmarshal(data, &response); err != nil {
			return nil, fmt.Errorf("reading GitHub review threads: %w", err)
		}
		if len(response.Errors) > 0 {
			return nil, fmt.Errorf("GitHub review thread query failed; check gh auth status and repository access")
		}
		pr := response.Data.Repository.PullRequest
		if pr.HeadRefOid == "" {
			return nil, fmt.Errorf("GitHub returned no pull request head for review threads")
		}
		if head != "" && pr.HeadRefOid != head {
			return nil, fmt.Errorf("the pull request head moved to %s; refresh its metadata and retry", pr.HeadRefOid)
		}
		for _, node := range pr.ReviewThreads.Nodes {
			threads = append(threads, node.thread())
		}
		if len(threads) > maxGitHubThreads {
			return nil, fmt.Errorf("the pull request has more than %d review threads", maxGitHubThreads)
		}
		if !pr.ReviewThreads.PageInfo.HasNextPage {
			return threads, nil
		}
		next := pr.ReviewThreads.PageInfo.EndCursor
		if next == "" || next == cursor {
			return nil, fmt.Errorf("GitHub returned an invalid review thread page")
		}
		cursor = next
	}
	return nil, fmt.Errorf("the pull request has more than %d review thread pages", maxGitHubThreadPages)
}

// matchGitHubThread finds the one thread that corresponds to a finding. It
// prefers an unresolved thread whose current range contains the finding's
// line, then the original (outdated) range, then resolved threads, and only
// then a path-only match. ambiguity is the number of equally good threads.
func matchGitHubThread(f trailFinding, threads []githubReviewThread) (thread *githubReviewThread, kind string, ambiguity int) {
	if f.File == "" {
		return nil, "", 0
	}
	var current, original, resolvedCurrent, resolvedOriginal, pathOnly, resolvedPath []*githubReviewThread
	for i := range threads {
		candidate := &threads[i]
		if candidate.Path != f.File {
			continue
		}
		if f.Line == 0 {
			if candidate.Resolved {
				resolvedPath = append(resolvedPath, candidate)
			} else {
				pathOnly = append(pathOnly, candidate)
			}
			continue
		}
		inCurrent := candidate.covers(candidate.StartLine, candidate.Line, f.Line)
		inOriginal := candidate.covers(candidate.OriginalStartLine, candidate.OriginalLine, f.Line)
		switch {
		case !candidate.Resolved && inCurrent:
			current = append(current, candidate)
		case !candidate.Resolved && inOriginal:
			original = append(original, candidate)
		case candidate.Resolved && inCurrent:
			resolvedCurrent = append(resolvedCurrent, candidate)
		case candidate.Resolved && inOriginal:
			resolvedOriginal = append(resolvedOriginal, candidate)
		}
	}
	for _, tier := range []struct {
		kind  string
		items []*githubReviewThread
	}{
		{"current", current}, {"outdated", original},
		{"current", resolvedCurrent}, {"outdated", resolvedOriginal},
		{"path", pathOnly}, {"path", resolvedPath},
	} {
		if len(tier.items) == 0 {
			continue
		}
		if len(tier.items) > 1 {
			return nil, "", len(tier.items)
		}
		return tier.items[0], tier.kind, 0
	}
	return nil, "", 0
}

type trailGitHubFinding struct {
	FindingID string              `json:"finding_id"`
	Summary   string              `json:"summary"`
	Status    string              `json:"status"`
	File      string              `json:"file,omitempty"`
	Line      int                 `json:"line,omitempty"`
	Match     string              `json:"match,omitempty"`
	Thread    *githubReviewThread `json:"thread,omitempty"`
	Ambiguous int                 `json:"ambiguous_threads,omitempty"`
}

// matchTrailThreads pairs every stored finding with at most one thread.
func matchTrailThreads(findings []trailFinding, threads []githubReviewThread) []trailGitHubFinding {
	matches := make([]trailGitHubFinding, 0, len(findings))
	for _, f := range findings {
		m := trailGitHubFinding{FindingID: f.FindingID, Summary: f.Summary, Status: f.Status, File: f.File, Line: f.Line}
		m.Thread, m.Match, m.Ambiguous = matchGitHubThread(f, threads)
		matches = append(matches, m)
	}
	return matches
}

func printTrailGitHubMatches(out io.Writer, matches []trailGitHubFinding) error {
	for _, m := range matches {
		line := m.FindingID + " (" + m.Status + ")"
		if m.File != "" {
			line = fmt.Sprintf("%s %s:%d", line, m.File, m.Line)
		}
		line += " " + m.Summary
		if _, err := fmt.Fprintln(out, line); err != nil {
			return err
		}
		switch {
		case m.Thread != nil:
			state := m.Match
			if m.Thread.Outdated {
				state += ", outdated"
			}
			if m.Thread.Resolved {
				state += ", resolved"
			}
			if _, err := fmt.Fprintf(out, "  thread %s (%s)\n", m.Thread.ID, state); err != nil {
				return err
			}
		case m.Ambiguous > 0:
			if _, err := fmt.Fprintf(out, "  %d matching threads; not selected\n", m.Ambiguous); err != nil {
				return err
			}
		default:
			if _, err := fmt.Fprintln(out, "  no matching GitHub review thread"); err != nil {
				return err
			}
		}
	}
	return nil
}

// trailFindingsGitHubCommand maps stored findings to review threads without
// changing anything.
func trailFindingsGitHubCommand(repoPath *string, jsonOutput *bool) *cobra.Command {
	var prFile, prURL string
	cmd := &cobra.Command{
		Use:   "github <trail>",
		Args:  cobra.ExactArgs(1),
		Short: "Match a trail's findings to GitHub pull request review threads",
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
			if _, err := loadTrail(e, args[0]); err != nil {
				return err
			}
			target, err := trailGitHubTarget(c.Context(), root, prFile, prURL)
			if err != nil {
				return err
			}
			pr := target.revision.PullRequest
			threads, err := fetchGitHubReviewThreads(c.Context(), root, pr.Repository, pr.Number, target.revision.Head)
			if err != nil {
				return err
			}
			findings, err := queryTrailFindings(e.DB.DB, args[0], "")
			if err != nil {
				return err
			}
			matches := matchTrailThreads(findings, threads)
			if *jsonOutput {
				return json.NewEncoder(c.OutOrStdout()).Encode(matches)
			}
			return printTrailGitHubMatches(c.OutOrStdout(), matches)
		},
	}
	cmd.Flags().StringVar(&prFile, "github-pr", "", "read the pull request from this saved GitHub response or event JSON")
	cmd.Flags().StringVar(&prURL, "github-pr-url", "", "look up this github.com pull request URL with gh")
	return cmd
}

// trailFindingAddressCommand records that a later review of the same pull
// request no longer reports a finding. It is the only way to reach the
// addressed status, and it never resolves a GitHub thread.
func trailFindingAddressCommand(repoPath *string, jsonOutput *bool) *cobra.Command {
	var reportPath string
	cmd := &cobra.Command{
		Use:   "address <trail> <finding-id>",
		Args:  cobra.ExactArgs(2),
		Short: "Mark a finding addressed after a confirming follow-up review",
		Long: "Check a completed, structured follow-up review of the same pull request: its head must " +
			"descend from the review that recorded the finding and it must no longer report the finding. " +
			"Only then is the status changed to addressed. This does not resolve a GitHub thread.",
		RunE: func(c *cobra.Command, args []string) error {
			if reportPath == "" {
				return fmt.Errorf("--review REPORT.json is required")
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
			if _, err := loadTrail(e, args[0]); err != nil {
				return err
			}
			f, err := loadTrailFinding(e.DB.DB, args[0], args[1])
			if err != nil {
				return err
			}
			if f.Status == "resolved" || f.Status == "dismissed" {
				return fmt.Errorf("finding %s is already %s", f.FindingID, f.Status)
			}
			if f.ReviewHead == "" || f.ReviewRepository == "" || f.ReviewPullNumber == 0 {
				return fmt.Errorf("finding %s has no completed GitHub pull request review to confirm against", f.FindingID)
			}
			if f.File == "" {
				return fmt.Errorf("finding %s has no file location; address requires a located finding", f.FindingID)
			}
			report, err := readPreviousReview(reportPath)
			if err != nil {
				return err
			}
			pr := report.Revision.PullRequest
			if !strings.EqualFold(pr.Repository, f.ReviewRepository) || pr.Number != f.ReviewPullNumber {
				return fmt.Errorf("the follow-up review belongs to a different GitHub pull request")
			}
			head := report.Revision.Head
			if head == f.ReviewHead {
				return fmt.Errorf("the report is not a follow-up: its head is the finding's review head")
			}
			if err := reviewAncestor(c.Context(), root, f.ReviewHead, head); err != nil {
				return err
			}
			if err := reviewAncestor(c.Context(), root, report.Revision.Base, head); err != nil {
				return fmt.Errorf("the follow-up review base is not an ancestor of its head: %w", err)
			}
			// Absence from a follow-up only confirms the finding when that
			// review actually saw the file: a delta review that skipped it
			// could not have reported it again.
			followTarget, err := newCommittedReviewTarget(c.Context(), root, report.Revision)
			if err != nil {
				return err
			}
			followed, err := listReviewPaths(c.Context(), root, followTarget)
			if err != nil {
				return err
			}
			covered := false
			for _, name := range followed.eligible {
				if name == f.File {
					covered = true
					break
				}
			}
			if !covered {
				return fmt.Errorf("the follow-up review did not cover %s; run a full review or one that includes the finding's file", f.File)
			}
			var findings []review.Finding
			if len(report.Findings) == 0 || json.Unmarshal(report.Findings, &findings) != nil {
				return fmt.Errorf("the follow-up report has no consolidated findings")
			}
			for _, candidate := range findings {
				if trailFindingID(candidate) == f.FindingID {
					return fmt.Errorf("the follow-up review still reports finding %s; it is not addressed", f.FindingID)
				}
			}
			reportResult := trailFindingLifecycle{TrailID: args[0], FindingID: f.FindingID, PreviousStatus: f.Status, Status: f.Status, AddressedHead: f.AddressedHead}
			if f.Status == "addressed" && f.AddressedHead == head {
				reportResult.Unchanged = true
			} else {
				if _, err := e.DB.Exec("UPDATE trail_findings SET status='addressed', addressed_head=?, addressed_at=? WHERE trail_id=? AND finding_id=?",
					head, time.Now().UnixMilli(), args[0], f.FindingID); err != nil {
					return fmt.Errorf("updating finding: %w", err)
				}
				if _, err := e.DB.Exec("UPDATE trails SET updated_at=? WHERE id=?", time.Now().UnixMilli(), args[0]); err != nil {
					return fmt.Errorf("updating trail: %w", err)
				}
				reportResult.Status, reportResult.AddressedHead, reportResult.Changed = "addressed", head, true
			}
			if *jsonOutput {
				return json.NewEncoder(c.OutOrStdout()).Encode(reportResult)
			}
			if !reportResult.Changed {
				_, err := fmt.Fprintf(c.OutOrStdout(), "Finding %s is already addressed by review %s. Nothing changed.\n", f.FindingID, head)
				return err
			}
			_, err = fmt.Fprintf(c.OutOrStdout(), "Finding %s: %s -> addressed by follow-up review %s\n", f.FindingID, f.Status, head)
			return err
		},
	}
	cmd.Flags().StringVar(&reportPath, "review", "", "completed structured JSON report from a later review of the pull request")
	return cmd
}

// trailFindingLifecycle is the explicit before/after record of an addressed
// update.
type trailFindingLifecycle struct {
	TrailID        string `json:"trail_id,omitempty"`
	FindingID      string `json:"finding_id"`
	PreviousStatus string `json:"previous_status"`
	Status         string `json:"status"`
	AddressedHead  string `json:"addressed_head,omitempty"`
	// ClosedHead is the commit that was checked out when a person closed it,
	// and Reason is why.
	ClosedHead string `json:"closed_head,omitempty"`
	Reason     string `json:"reason,omitempty"`
	Changed    bool   `json:"changed"`
	Unchanged  bool   `json:"unchanged,omitempty"`
}

// trailGitHubResolution is the explicit before/after record of a thread
// resolution.
type trailGitHubResolution struct {
	TrailID          string `json:"trail_id"`
	FindingID        string `json:"finding_id"`
	ThreadID         string `json:"thread_id"`
	Match            string `json:"match"`
	Outdated         bool   `json:"outdated"`
	PreviousResolved bool   `json:"previous_resolved"`
	Resolved         bool   `json:"resolved"`
	DryRun           bool   `json:"dry_run,omitempty"`
	Changed          bool   `json:"changed"`
}

// resolveGitHubReviewThread performs the one GitHub mutation and verifies its
// answer.
func resolveGitHubReviewThread(ctx context.Context, root, threadID string) error {
	data, err := runGitHubCLI(ctx, root, maxGitHubThreadsResponse, "api", "graphql", "--hostname", "github.com",
		"-f", "query="+githubResolveThreadMutation, "-f", "thread="+threadID)
	if err != nil {
		return err
	}
	var response struct {
		Data struct {
			ResolveReviewThread struct {
				Thread struct {
					ID         string `json:"id"`
					IsResolved bool   `json:"isResolved"`
				} `json:"thread"`
			} `json:"resolveReviewThread"`
		} `json:"data"`
		Errors []json.RawMessage `json:"errors"`
	}
	if err := json.Unmarshal(data, &response); err != nil {
		return fmt.Errorf("reading GitHub thread resolution: %w", err)
	}
	thread := response.Data.ResolveReviewThread.Thread
	if len(response.Errors) > 0 || thread.ID != threadID || !thread.IsResolved {
		return fmt.Errorf("GitHub did not resolve review thread %s", threadID)
	}
	return nil
}

// trailFindingResolveGitHubCommand resolves one mapped thread. It requires an
// addressed finding, a matching pull request, and one unambiguous thread; it
// never runs as part of a review or mapping command.
func trailFindingResolveGitHubCommand(repoPath *string, jsonOutput *bool) *cobra.Command {
	var prFile, prURL string
	var dryRun bool
	cmd := &cobra.Command{
		Use:   "resolve-github <trail> <finding-id>",
		Args:  cobra.ExactArgs(2),
		Short: "Resolve the GitHub review thread of an addressed finding",
		Long: "Resolve the single GitHub review thread that matches an addressed finding. The finding " +
			"must have been marked addressed by a confirming follow-up review, the pull request must " +
			"be the one that review belonged to, and the thread must match exactly one finding. " +
			"Use --dry-run to inspect the match without changing GitHub.",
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
			if _, err := loadTrail(e, args[0]); err != nil {
				return err
			}
			f, err := loadTrailFinding(e.DB.DB, args[0], args[1])
			if err != nil {
				return err
			}
			if f.Status != "addressed" {
				return fmt.Errorf("finding %s is %s; a confirming follow-up review must mark it addressed before its thread can be resolved", f.FindingID, f.Status)
			}
			if f.ReviewHead == "" || f.ReviewRepository == "" || f.ReviewPullNumber == 0 {
				return fmt.Errorf("finding %s has no GitHub pull request review origin", f.FindingID)
			}
			target, err := trailGitHubTarget(c.Context(), root, prFile, prURL)
			if err != nil {
				return err
			}
			pr := target.revision.PullRequest
			if !strings.EqualFold(pr.Repository, f.ReviewRepository) || pr.Number != f.ReviewPullNumber {
				return fmt.Errorf("the selected pull request is not the finding's review pull request")
			}
			if err := reviewAncestor(c.Context(), root, f.ReviewHead, target.revision.Head); err != nil {
				return err
			}
			threads, err := fetchGitHubReviewThreads(c.Context(), root, pr.Repository, pr.Number, target.revision.Head)
			if err != nil {
				return err
			}
			thread, kind, ambiguous := matchGitHubThread(f, threads)
			if ambiguous > 0 {
				return fmt.Errorf("%d GitHub review threads match finding %s; resolve the duplicate threads on GitHub first", ambiguous, f.FindingID)
			}
			if thread == nil {
				return fmt.Errorf("no GitHub review thread matches finding %s at %s", f.FindingID, trailFindingLocation(f))
			}
			findings, err := queryTrailFindings(e.DB.DB, args[0], "")
			if err != nil {
				return err
			}
			for _, other := range findings {
				if other.FindingID == f.FindingID {
					continue
				}
				if shared, _, _ := matchGitHubThread(other, threads); shared != nil && shared.ID == thread.ID {
					return fmt.Errorf("GitHub thread %s is also matched by finding %s; it is not unique", thread.ID, other.FindingID)
				}
			}
			result := trailGitHubResolution{TrailID: args[0], FindingID: f.FindingID, ThreadID: thread.ID,
				Match: kind, Outdated: thread.Outdated || kind == "outdated",
				PreviousResolved: thread.Resolved, Resolved: thread.Resolved, DryRun: dryRun}
			if !thread.Resolved && !dryRun {
				if err := resolveGitHubReviewThread(c.Context(), root, thread.ID); err != nil {
					return err
				}
				result.Resolved, result.Changed = true, true
			}
			if *jsonOutput {
				return json.NewEncoder(c.OutOrStdout()).Encode(result)
			}
			switch {
			case dryRun && !thread.Resolved:
				_, err = fmt.Fprintf(c.OutOrStdout(), "Would resolve thread %s (%s, outdated=%t) for finding %s. Nothing changed.\n", thread.ID, kind, result.Outdated, f.FindingID)
			case thread.Resolved:
				_, err = fmt.Fprintf(c.OutOrStdout(), "Thread %s for finding %s is already resolved. Nothing changed.\n", thread.ID, f.FindingID)
			default:
				_, err = fmt.Fprintf(c.OutOrStdout(), "Resolved thread %s (%s, outdated=%t) for finding %s.\n", thread.ID, kind, result.Outdated, f.FindingID)
			}
			return err
		},
	}
	cmd.Flags().StringVar(&prFile, "github-pr", "", "read the pull request from this saved GitHub response or event JSON")
	cmd.Flags().StringVar(&prURL, "github-pr-url", "", "look up this github.com pull request URL with gh")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "report the matching thread without changing GitHub")
	return cmd
}
