package cli

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"

	"github.com/UseTrace-SI/trace-cli/internal/gitx"
	"github.com/UseTrace-SI/trace-cli/internal/manifest"
)

type reviewTarget struct {
	staged   bool
	revision *reviewRevision
	excluded func(string) bool
}

// reviewRevision holds the immutable snapshots used for diffing, attribution
// and findings. Base is the merge base for a three-dot range.
type reviewRevision struct {
	Base        string             `json:"base"`
	Head        string             `json:"head"`
	PullRequest *reviewPullRequest `json:"pull_request,omitempty"`
	FollowUp    *reviewFollowUp    `json:"follow_up,omitempty"`
}

func committedReviewTarget(ctx context.Context, root, value string) (reviewTarget, error) {
	revision, err := resolveReviewRevision(ctx, root, value)
	if err != nil {
		return reviewTarget{}, err
	}
	return newCommittedReviewTarget(ctx, root, revision)
}

func newCommittedReviewTarget(ctx context.Context, root string, revision *reviewRevision) (reviewTarget, error) {
	base, err := gitx.CommittedPathPolicy(ctx, root, revision.Base)
	if err != nil {
		return reviewTarget{}, fmt.Errorf("reading base .traceignore: %w", err)
	}
	head, err := gitx.CommittedPathPolicy(ctx, root, revision.Head)
	if err != nil {
		return reviewTarget{}, fmt.Errorf("reading head .traceignore: %w", err)
	}
	excluded, err := manifest.PathExclusions(root, base, head)
	if err != nil {
		return reviewTarget{}, fmt.Errorf("reading committed review exclusions: %w", err)
	}
	return reviewTarget{revision: revision, excluded: excluded}, nil
}

func committedRegularBlob(ctx context.Context, root, commit, file string) (string, error) {
	entry, err := reviewGit(ctx, root, "--literal-pathspecs", "ls-tree", "--full-tree", "-z", commit, "--", file)
	if err != nil {
		return "", err
	}
	meta, name, ok := strings.Cut(strings.TrimSuffix(entry, "\x00"), "\t")
	fields := strings.Fields(meta)
	if !ok || name != file || len(fields) != 3 || (fields[0] != "100644" && fields[0] != "100755") ||
		fields[1] != "blob" || !gitx.ValidSHA(fields[2]) {
		return "", fmt.Errorf("the commit does not contain a regular file at that path")
	}
	return fields[2], nil
}

func resolveReviewRevision(ctx context.Context, root, value string) (*reviewRevision, error) {
	left, right, mergeBase := strings.Cut(value, "...")
	if !mergeBase {
		var ok bool
		left, right, ok = strings.Cut(value, "..")
		if !ok {
			return nil, fmt.Errorf("--rev requires a range A..B or A...B")
		}
	}
	if left == "" || right == "" || strings.Contains(left, "..") || strings.Contains(right, "..") {
		return nil, fmt.Errorf("--rev requires two commit references in A..B or A...B")
	}
	base, err := resolveReviewCommit(ctx, root, left)
	if err != nil {
		return nil, err
	}
	head, err := resolveReviewCommit(ctx, root, right)
	if err != nil {
		return nil, err
	}
	if mergeBase {
		out, err := reviewGit(ctx, root, "merge-base", "--all", base, head)
		if err != nil {
			return nil, fmt.Errorf("finding a merge base for %q: %w", value, err)
		}
		bases := strings.Fields(out)
		if len(bases) != 1 || !gitx.ValidSHA(bases[0]) {
			return nil, fmt.Errorf("range %q has no unique merge base; specify the base commit with A..B", value)
		}
		base = bases[0]
	}
	return &reviewRevision{Base: base, Head: head}, nil
}

func resolveReviewCommit(ctx context.Context, root, ref string) (string, error) {
	out, err := reviewGit(ctx, root, "rev-parse", "--verify", "--end-of-options", ref+"^{commit}")
	if err != nil {
		return "", fmt.Errorf("resolving commit %q: %w", ref, err)
	}
	sha := strings.TrimSpace(out)
	if !gitx.ValidSHA(sha) {
		return "", fmt.Errorf("invalid commit for %q", ref)
	}
	return sha, nil
}

func reviewGit(ctx context.Context, root string, args ...string) (string, error) {
	return reviewGitLimited(ctx, root, 64<<10, args...)
}

func reviewGitLimited(ctx context.Context, root string, limit int, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", root}, args...)...)
	cmd.Env = append(cmd.Environ(), "GIT_OPTIONAL_LOCKS=0", "GIT_NO_LAZY_FETCH=1", "GIT_NO_REPLACE_OBJECTS=1", "GIT_GRAFT_FILE="+os.DevNull)
	out := boundedOutput{limit: limit}
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		return "", err
	}
	if out.truncated {
		return "", fmt.Errorf("git output exceeds %d KiB", limit>>10)
	}
	return out.data.String(), nil
}
