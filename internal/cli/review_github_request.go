package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"reflect"
	"slices"
	"strings"
	"syscall"

	"github.com/UseTrace-SI/trace-cli/internal/gitx"
	"github.com/UseTrace-SI/trace-cli/internal/review"
	"github.com/spf13/cobra"
)

const maxGitHubReviewRequest = 1 << 20

type githubReviewFinding struct {
	File     string `json:"file,omitempty"`
	Start    int    `json:"start_line,omitempty"`
	End      int    `json:"end_line,omitempty"`
	Severity string `json:"severity"`
	Title    string `json:"title"`
	Detail   string `json:"detail,omitempty"`
}

type githubReviewReport struct {
	Protocol int                    `json:"protocol"`
	Revision *reviewRevision        `json:"revision"`
	Findings *[]githubReviewFinding `json:"findings"`
	Scope    *review.FileScope      `json:"scope,omitempty"`
	Section  *review.LineScope      `json:"section,omitempty"`
}

func reviewGitHubRequestCommand() *cobra.Command {
	var previewFile string
	var findingNumbers []int
	cmd := &cobra.Command{
		Use:   "github-request REPORT.json",
		Short: "Prepare a GitHub inline review request from a saved structured report",
		Args:  cobra.ExactArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			var saved struct {
				githubReviewReport
				Preview json.RawMessage        `json:"preview"`
				Status  string                 `json:"status"`
				Results []previousReviewResult `json:"results"`
				Judge   *previousReviewResult  `json:"judge"`
			}
			if err := readReviewRequestFile(args[0], "review report", maxPreviousReviewBytes, &saved); err != nil {
				return err
			}
			report := saved.githubReviewReport
			if saved.Preview != nil || saved.Status != "" || !validGitHubPublicationReport(report) ||
				len(saved.Results) == 0 || len(saved.Results) > 4 {
				return fmt.Errorf("use a completed structured GitHub PR report from trace review --github-pr FILE --structured --json")
			}
			if len(*report.Findings) > review.MaxFindings {
				return fmt.Errorf("GitHub review accepts at most %d findings. Review a smaller file or section and try again", review.MaxFindings)
			}
			for _, result := range saved.Results {
				if !result.completed() {
					return fmt.Errorf("GitHub publication requires structured results from every reviewer")
				}
			}
			if saved.Judge != nil && !saved.Judge.completed() {
				return fmt.Errorf("GitHub publication requires a successful structured judge result")
			}
			if c.Flags().Changed("finding") {
				selected, err := selectGitHubReviewFindings(*report.Findings, findingNumbers)
				if err != nil {
					return err
				}
				report.Findings = &selected
			}

			request := struct {
				Repository    string             `json:"repo"`
				PullNumber    int64              `json:"pull_number"`
				Report        githubReviewReport `json:"report"`
				Selected      []int              `json:"selected_findings,omitempty"`
				PreviewDigest string             `json:"preview_digest,omitempty"`
			}{Repository: report.Revision.PullRequest.Repository, PullNumber: report.Revision.PullRequest.Number, Report: report, Selected: findingNumbers}
			if c.Flags().Changed("preview") {
				var preview struct {
					Revision *reviewRevision   `json:"revision"`
					Commit   string            `json:"commit_id"`
					Event    string            `json:"event"`
					Digest   string            `json:"preview_digest"`
					Comments []json.RawMessage `json:"comments"`
					Selected []int             `json:"selected_findings"`
				}
				if err := readReviewRequestFile(previewFile, "GitHub review preview", maxGitHubReviewRequest, &preview); err != nil {
					return err
				}
				if preview.Event != "COMMENT" || preview.Commit != report.Revision.Head || !reflect.DeepEqual(preview.Revision, report.Revision) ||
					len(preview.Digest) != 64 || !gitx.ValidSHA(preview.Digest) || preview.Digest != strings.ToLower(preview.Digest) {
					return fmt.Errorf("the GitHub review preview does not match the saved report revision")
				}
				if !slices.Equal(preview.Selected, request.Selected) {
					return fmt.Errorf("the GitHub review preview does not match this finding selection. Prepare a new preview with the same --finding numbers")
				}
				if len(preview.Comments) == 0 {
					return fmt.Errorf("the GitHub review preview has no publishable inline findings")
				}
				request.PreviewDigest = preview.Digest
			}
			var encoded bytes.Buffer
			encoder := json.NewEncoder(&encoded)
			encoder.SetEscapeHTML(false)
			if err := encoder.Encode(request); err != nil {
				return err
			}
			if encoded.Len() > maxGitHubReviewRequest {
				return fmt.Errorf("GitHub review request exceeds 1 MiB. Review a smaller file or section and try again")
			}
			_, err := encoded.WriteTo(c.OutOrStdout())
			return err
		},
	}
	cmd.Flags().IntSliceVar(&findingNumbers, "finding", nil, "include only these 1-based findings from the saved report (repeatable)")
	cmd.Flags().StringVar(&previewFile, "preview", "", "include the approval digest from this saved Platform preview response")
	return cmd
}

func selectGitHubReviewFindings(findings []githubReviewFinding, numbers []int) ([]githubReviewFinding, error) {
	if len(numbers) == 0 {
		return nil, fmt.Errorf("--finding requires at least one finding number from the saved report")
	}
	if len(findings) == 0 {
		return nil, fmt.Errorf("the saved report has no findings to select")
	}
	slices.Sort(numbers)
	selected := make([]githubReviewFinding, 0, len(numbers))
	for i, number := range numbers {
		if number < 1 || number > len(findings) {
			return nil, fmt.Errorf("finding %d is outside the saved report's range of 1 to %d", number, len(findings))
		}
		if i > 0 && number == numbers[i-1] {
			return nil, fmt.Errorf("finding %d was selected more than once", number)
		}
		selected = append(selected, findings[number-1])
	}
	return selected, nil
}

func validGitHubPublicationReport(report githubReviewReport) bool {
	revision := report.Revision
	if report.Protocol != 1 || report.Findings == nil ||
		revision == nil || revision.PullRequest == nil || !validGitHubReviewID(revision.Base) || !validGitHubReviewID(revision.Head) {
		return false
	}
	pr := revision.PullRequest
	return githubPRName(pr.Repository) && pr.Number > 0 && pr.Number <= 1<<53-1 && validGitHubReviewID(pr.BaseTip) &&
		(revision.FollowUp == nil || validGitHubReviewID(revision.FollowUp.PullRequestBase))
}

func readReviewRequestFile(path, name string, limit int64, dst any) error {
	file, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return fmt.Errorf("opening %s: %w", name, err)
	}
	defer file.Close()
	stat, err := file.Stat()
	if err != nil || !stat.Mode().IsRegular() {
		return fmt.Errorf("%s must be a regular file", name)
	}
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil {
		return fmt.Errorf("reading %s: %w", name, err)
	}
	if int64(len(data)) > limit {
		return fmt.Errorf("%s exceeds %d MiB", name, limit>>20)
	}
	if err := json.Unmarshal(data, dst); err != nil {
		return fmt.Errorf("%s must contain valid JSON", name)
	}
	return nil
}
