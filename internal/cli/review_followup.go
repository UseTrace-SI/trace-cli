package cli

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"
	"syscall"

	"github.com/UseTrace-SI/trace-cli/internal/gitx"
	"github.com/UseTrace-SI/trace-cli/internal/review"
	"github.com/spf13/cobra"
)

const maxPreviousReviewBytes = 4 << 20

type reviewFollowUp struct {
	PullRequestBase string `json:"pull_request_base"`
}

type reviewCoverage struct {
	Version int    `json:"version"`
	Files   int    `json:"file_count"`
	Digest  string `json:"changes_sha256"`
}

type completedPreviousReview struct {
	Protocol int                    `json:"protocol"`
	Revision *reviewRevision        `json:"revision"`
	Coverage *reviewCoverage        `json:"coverage"`
	Preview  json.RawMessage        `json:"preview"`
	Scope    json.RawMessage        `json:"scope"`
	Section  json.RawMessage        `json:"section"`
	Results  []previousReviewResult `json:"results"`
	Judge    *previousReviewResult  `json:"judge"`
	Findings json.RawMessage        `json:"findings"`
}

type previousReviewResult struct {
	Status       string          `json:"status"`
	Unstructured bool            `json:"unstructured"`
	Findings     json.RawMessage `json:"findings"`
}

func (r previousReviewResult) completed() bool {
	return r.Status == "completed" && !r.Unstructured && len(r.Findings) >= 2 && r.Findings[0] == '['
}

func readPreviousReview(path string) (completedPreviousReview, error) {
	var report completedPreviousReview
	file, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return report, fmt.Errorf("opening --since-review report: %w", err)
	}
	defer file.Close()
	stat, err := file.Stat()
	if err != nil || !stat.Mode().IsRegular() {
		return report, fmt.Errorf("--since-review requires a regular JSON report file")
	}
	data, err := io.ReadAll(io.LimitReader(file, maxPreviousReviewBytes+1))
	if err != nil {
		return report, fmt.Errorf("reading --since-review report: %w", err)
	}
	if len(data) > maxPreviousReviewBytes {
		return report, fmt.Errorf("--since-review report exceeds 4 MiB")
	}
	if err := json.Unmarshal(data, &report); err != nil {
		return report, fmt.Errorf("--since-review requires a Trace review JSON report")
	}
	revision, coverage := report.Revision, report.Coverage
	if report.Protocol != 1 || revision == nil || revision.PullRequest == nil ||
		!validGitHubReviewID(revision.Base) || !validGitHubReviewID(revision.Head) ||
		!validGitHubReviewID(revision.PullRequest.BaseTip) ||
		coverage == nil || coverage.Version != 1 || coverage.Files < 1 ||
		len(coverage.Digest) != 64 || !gitx.ValidSHA(coverage.Digest) ||
		report.Preview != nil || report.Scope != nil || report.Section != nil ||
		len(report.Results) < 1 || len(report.Results) > 4 {
		return report, fmt.Errorf("--since-review requires a completed, unscoped GitHub PR report with coverage metadata")
	}
	if revision.FollowUp != nil && !validGitHubReviewID(revision.FollowUp.PullRequestBase) {
		return report, fmt.Errorf("--since-review has an invalid pull request merge base")
	}
	for _, result := range report.Results {
		if !result.completed() {
			return report, fmt.Errorf("--since-review requires structured results from every reviewer")
		}
	}
	if report.Judge != nil && !report.Judge.completed() {
		return report, fmt.Errorf("--since-review requires a successful structured judge result")
	}
	return report, nil
}

func validGitHubReviewID(id string) bool {
	return len(id) == 40 && gitx.ValidSHA(id) && !gitx.ZeroSHA(id)
}

func reviewCoverageFor(ctx context.Context, root string, target reviewTarget, paths reviewPaths) (*reviewCoverage, error) {
	if len(paths.eligible) == 0 {
		return nil, nil
	}
	stats, err := readReviewFileStats(ctx, root, target, paths)
	if err != nil {
		return nil, err
	}
	return coverageForStats(stats), nil
}

func coverageForShownDiff(files []review.FileDiff) *reviewCoverage {
	stats := make(map[string]reviewCatalogFile, len(files))
	for _, file := range files {
		stats[file.Path] = reviewCatalogFile{Added: file.Additions(), Removed: file.Deletions(), Binary: file.Binary}
	}
	return coverageForStats(stats)
}

func coverageForStats(stats map[string]reviewCatalogFile) *reviewCoverage {
	if len(stats) == 0 {
		return nil
	}
	names := make([]string, 0, len(stats))
	for name := range stats {
		names = append(names, name)
	}
	slices.Sort(names)
	digest := sha256.New()
	for _, name := range names {
		change := stats[name]
		fmt.Fprintf(digest, "%s\x00%d\x00%d\x00%t\x00", name, change.Added, change.Removed, change.Binary)
	}
	return &reviewCoverage{Version: 1, Files: len(names), Digest: fmt.Sprintf("%x", digest.Sum(nil))}
}

func attachReviewCoverage(report *reviewReport, coverage *reviewCoverage) {
	if report.Revision == nil || report.Revision.PullRequest == nil || coverage == nil ||
		report.Scope != nil || report.Section != nil || len(report.Results) == 0 || report.Findings == nil {
		return
	}
	for _, result := range report.Results {
		if result.Status != "completed" || result.Findings == nil {
			return
		}
	}
	if report.Judge != nil && (report.Judge.Status != "completed" || report.Judge.Findings == nil) {
		return
	}
	report.Coverage = coverage
}

func followUpReviewTarget(ctx context.Context, root string, full reviewTarget, previousPath string) (reviewTarget, reviewPaths, error) {
	var paths reviewPaths
	report, err := readPreviousReview(previousPath)
	if err != nil {
		return reviewTarget{}, paths, err
	}
	previous, current := report.Revision, full.revision
	priorPR, currentPR := previous.PullRequest, current.PullRequest
	if !strings.EqualFold(priorPR.Repository, currentPR.Repository) || priorPR.Number != currentPR.Number {
		return reviewTarget{}, paths, fmt.Errorf("--since-review belongs to a different GitHub pull request")
	}
	for _, id := range []string{priorPR.BaseTip, previous.Base, previous.Head} {
		if resolved, err := resolveReviewCommit(ctx, root, id); err != nil || resolved != id {
			return reviewTarget{}, paths, fmt.Errorf("the previous review's commit %s is unavailable locally. Fetch its commits and retry", id)
		}
	}
	priorMerge, err := resolveReviewRevision(ctx, root, priorPR.BaseTip+"..."+previous.Head)
	if err != nil {
		return reviewTarget{}, paths, fmt.Errorf("verifying the previous review's Git objects: %w", err)
	}
	reportedBase := previous.Base
	if previous.FollowUp != nil {
		reportedBase = previous.FollowUp.PullRequestBase
		if err := reviewAncestor(ctx, root, reportedBase, previous.Base); err != nil {
			return reviewTarget{}, paths, err
		}
		if err := reviewAncestor(ctx, root, previous.Base, previous.Head); err != nil {
			return reviewTarget{}, paths, err
		}
	}
	if priorMerge.Base != reportedBase || priorMerge.Base != current.Base {
		return reviewTarget{}, paths, fmt.Errorf("the pull request merge base changed or did not match the earlier report. Run a full review")
	}
	if err := reviewAncestor(ctx, root, previous.Head, current.Head); err != nil {
		return reviewTarget{}, paths, err
	}
	priorScope := reviewTarget{revision: priorMerge, excluded: full.excluded}
	priorPaths, err := listReviewPaths(ctx, root, priorScope)
	if err != nil {
		return reviewTarget{}, paths, err
	}
	coverage, err := reviewCoverageFor(ctx, root, priorScope, priorPaths)
	if err != nil {
		return reviewTarget{}, paths, err
	}
	if coverage == nil || *coverage != *report.Coverage {
		return reviewTarget{}, paths, fmt.Errorf("review coverage changed since the earlier report. Run a full review")
	}
	revision := &reviewRevision{Base: previous.Head, Head: current.Head, PullRequest: currentPR,
		FollowUp: &reviewFollowUp{PullRequestBase: current.Base}}
	delta, err := newCommittedReviewTarget(ctx, root, revision)
	if err != nil {
		return reviewTarget{}, paths, err
	}
	deltaPolicy := delta.excluded
	delta.excluded = func(file string) bool { return full.excluded(file) || deltaPolicy(file) }
	paths, err = listReviewPaths(ctx, root, reviewTarget{revision: revision, excluded: full.excluded})
	if err != nil {
		return reviewTarget{}, paths, err
	}
	for _, file := range paths.eligible {
		if delta.excluded(file) {
			return reviewTarget{}, reviewPaths{}, fmt.Errorf("the previous head's exclusions hide a new reviewable change. Run a full review")
		}
	}
	return delta, paths, nil
}

func reviewAncestor(ctx context.Context, root, base, head string) error {
	_, err := reviewGit(ctx, root, "merge-base", "--is-ancestor", base, head)
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 1 {
		return fmt.Errorf("review history was rewritten or the earlier head is not an ancestor. Run a full review")
	}
	if err != nil {
		return fmt.Errorf("verifying review ancestry: %w", err)
	}
	return nil
}

func printUnchangedFollowUp(c *cobra.Command, revision *reviewRevision, format string, jsonOutput bool) error {
	report := reviewReport{Protocol: 1, Status: "unchanged", Revision: revision, Results: []reviewResult{}}
	out := c.OutOrStdout()
	if jsonOutput {
		return json.NewEncoder(out).Encode(report)
	}
	if format == "sarif" {
		result := renderableReport(report, nil, "", nil)
		result.Unchanged = true
		data, err := review.SARIF(result)
		if err != nil {
			return err
		}
		_, err = out.Write(data)
		return err
	}
	_, err := fmt.Fprintf(out, "No reviewable changes since %s. Current head %s.\n", revision.Base, revision.Head)
	return err
}
