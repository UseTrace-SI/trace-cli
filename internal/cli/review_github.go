package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/UseTrace-SI/trace-cli/internal/gitx"
)

const maxGitHubPRMetadata = 1 << 20
const maxGitHubPRNumber = 1<<53 - 1

type reviewPullRequest struct {
	Repository string `json:"repository"`
	Number     int64  `json:"number"`
	BaseTip    string `json:"base_tip"`
}

type githubPRRepository struct {
	Name string `json:"full_name"`
}

type githubPREvent struct {
	Number      int64              `json:"number"`
	Repository  githubPRRepository `json:"repository"`
	PullRequest json.RawMessage    `json:"pull_request"`
}

type githubPRResponse struct {
	Number int64 `json:"number"`
	Base   struct {
		SHA        string             `json:"sha"`
		Repository githubPRRepository `json:"repo"`
	} `json:"base"`
	Head struct {
		SHA string `json:"sha"`
	} `json:"head"`
}

func readGitHubPR(path string) (githubPRResponse, error) {
	var pr githubPRResponse
	// Opening non-blocking prevents special files such as a FIFO from hanging.
	file, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return pr, fmt.Errorf("opening --github-pr metadata: %w", err)
	}
	defer file.Close()
	stat, err := file.Stat()
	if err != nil || !stat.Mode().IsRegular() {
		return pr, fmt.Errorf("--github-pr requires a regular JSON file")
	}
	data, err := io.ReadAll(io.LimitReader(file, maxGitHubPRMetadata+1))
	if err != nil {
		return pr, fmt.Errorf("reading --github-pr metadata: %w", err)
	}
	return decodeGitHubPR(data, "--github-pr")
}

func decodeGitHubPR(data []byte, option string) (githubPRResponse, error) {
	var pr githubPRResponse
	if len(data) > maxGitHubPRMetadata {
		return pr, fmt.Errorf("%s metadata exceeds 1 MiB", option)
	}
	var event githubPREvent
	if err := json.Unmarshal(data, &event); err != nil {
		return pr, fmt.Errorf("%s requires a GitHub pull request response or event JSON", option)
	}
	if event.PullRequest != nil {
		data = event.PullRequest
	}
	if err := json.Unmarshal(data, &pr); err != nil || pr.Number < 1 || pr.Number > maxGitHubPRNumber ||
		!githubPRName(pr.Base.Repository.Name) || len(pr.Base.SHA) != 40 || !gitx.ValidSHA(pr.Base.SHA) ||
		len(pr.Head.SHA) != 40 || !gitx.ValidSHA(pr.Head.SHA) {
		return pr, fmt.Errorf("%s metadata needs a PR number, base repository, and full base and head commit IDs", option)
	}
	if event.PullRequest != nil && ((event.Number != 0 && event.Number != pr.Number) ||
		!strings.EqualFold(event.Repository.Name, pr.Base.Repository.Name)) {
		return pr, fmt.Errorf("%s event repository or number differs from its pull request", option)
	}
	return pr, nil
}

func githubPRName(name string) bool {
	if len(name) > 200 || !remoteName.MatchString(name) {
		return false
	}
	owner, repo, _ := strings.Cut(name, "/")
	return owner != "." && owner != ".." && repo != "." && repo != ".."
}

func checkoutMatchesGitHubPR(ctx context.Context, root, repository, option string) error {
	remotes, err := reviewGit(ctx, root, "remote")
	if err != nil {
		return fmt.Errorf("listing local Git remotes for %s: %w", option, err)
	}
	for name := range strings.Lines(remotes) {
		rawURL, err := reviewGit(ctx, root, "remote", "get-url", "--", strings.TrimSuffix(name, "\n"))
		if err != nil {
			continue
		}
		if match, err := githubRemote(rawURL); err == nil && strings.EqualFold(repository, match) {
			shallow, err := reviewGit(ctx, root, "rev-parse", "--is-shallow-repository")
			if err != nil {
				return fmt.Errorf("checking Git history for %s: %w", option, err)
			}
			if strings.TrimSpace(shallow) != "false" {
				return fmt.Errorf("%s needs complete Git history; fetch the full history and retry", option)
			}
			return nil
		}
	}
	return fmt.Errorf("%s base repository %s does not match any local GitHub fetch remote", option, repository)
}

func githubPRReviewTarget(ctx context.Context, root, path string) (reviewTarget, error) {
	pr, err := readGitHubPR(path)
	if err != nil {
		return reviewTarget{}, err
	}
	if err := checkoutMatchesGitHubPR(ctx, root, pr.Base.Repository.Name, "--github-pr"); err != nil {
		return reviewTarget{}, err
	}
	return pinnedGitHubPRTarget(ctx, root, pr, "--github-pr")
}

func parseGitHubPRURL(raw string) (repository string, number int64, err error) {
	invalid := errors.New("--github-pr-url requires an HTTPS github.com/OWNER/REPO/pull/NUMBER URL")
	if len(raw) > 4096 {
		return "", 0, invalid
	}
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme != "https" || !strings.EqualFold(u.Host, "github.com") || u.User != nil {
		return "", 0, invalid
	}
	parts := strings.Split(strings.TrimSuffix(u.EscapedPath(), "/"), "/")
	if len(parts) == 6 {
		switch parts[5] {
		case "files", "commits", "checks", "conversation":
			parts = parts[:5]
		}
	}
	if len(parts) != 5 || parts[0] != "" || parts[3] != "pull" {
		return "", 0, invalid
	}
	repository = parts[1] + "/" + parts[2]
	number, err = strconv.ParseInt(parts[4], 10, 64)
	if !githubPRName(repository) || err != nil || number < 1 || number > maxGitHubPRNumber || strconv.FormatInt(number, 10) != parts[4] {
		return "", 0, invalid
	}
	return repository, number, nil
}

func githubPRURLReviewTarget(ctx context.Context, root, raw string) (reviewTarget, error) {
	const option = "--github-pr-url"
	repository, number, err := parseGitHubPRURL(raw)
	if err != nil {
		return reviewTarget{}, err
	}
	if err := checkoutMatchesGitHubPR(ctx, root, repository, option); err != nil {
		return reviewTarget{}, err
	}
	data, err := fetchGitHubPRMetadata(ctx, root, repository, number)
	if err != nil {
		return reviewTarget{}, err
	}
	pr, err := decodeGitHubPR(data, option)
	if err != nil {
		return reviewTarget{}, err
	}
	if pr.Number != number || !strings.EqualFold(pr.Base.Repository.Name, repository) {
		return reviewTarget{}, fmt.Errorf("%s response repository or PR number differs from the requested URL", option)
	}
	return pinnedGitHubPRTarget(ctx, root, pr, option)
}

func fetchGitHubPRMetadata(parent context.Context, root, repository string, number int64) ([]byte, error) {
	gh, err := exec.LookPath("gh")
	if err != nil {
		return nil, fmt.Errorf("--github-pr-url requires GitHub CLI (gh) on PATH; use --github-pr with saved JSON for offline review")
	}
	ctx, cancel := context.WithTimeout(parent, 15*time.Second)
	defer cancel()
	endpoint := fmt.Sprintf("repos/%s/pulls/%d", repository, number)
	process := exec.CommandContext(ctx, gh, "api", "--hostname", "github.com", "--method", "GET", endpoint)
	process.Dir = root
	process.Env = append(process.Environ(), "GH_PROMPT_DISABLED=1", "GH_NO_UPDATE_NOTIFIER=1",
		"GH_NO_EXTENSION_UPDATE_NOTIFIER=1", "GH_TELEMETRY=0", "GH_DEBUG=", "GH_FORCE_TTY=", "GH_PAGER=cat")
	process.WaitDelay = time.Second
	output := boundedOutput{limit: maxGitHubPRMetadata}
	process.Stdout = &output
	if err := process.Run(); err != nil {
		if ctx.Err() != nil {
			return nil, fmt.Errorf("looking up pull request metadata with gh: %w", ctx.Err())
		}
		// External error output may contain account information or API data.
		return nil, fmt.Errorf("GitHub pull request lookup failed; check gh auth status, repository access, and your connection")
	}
	if output.truncated {
		return nil, fmt.Errorf("--github-pr-url metadata exceeds 1 MiB")
	}
	return output.data.Bytes(), nil
}

func pinnedGitHubPRTarget(ctx context.Context, root string, pr githubPRResponse, option string) (reviewTarget, error) {
	for _, sha := range []string{pr.Base.SHA, pr.Head.SHA} {
		resolved, err := resolveReviewCommit(ctx, root, sha)
		if err != nil || resolved != sha {
			return reviewTarget{}, fmt.Errorf("%s commit %s is unavailable as a local commit; fetch the PR commits and retry", option, sha)
		}
	}
	target, err := committedReviewTarget(ctx, root, pr.Base.SHA+"..."+pr.Head.SHA)
	if err != nil {
		return target, err
	}
	target.revision.PullRequest = &reviewPullRequest{Repository: strings.ToLower(pr.Base.Repository.Name), Number: pr.Number, BaseTip: pr.Base.SHA}
	return target, nil
}
