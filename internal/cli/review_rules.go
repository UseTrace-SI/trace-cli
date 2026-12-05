package cli

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/UseTrace-SI/trace-cli/internal/manifest"
	"github.com/UseTrace-SI/trace-cli/internal/redact"
	"github.com/UseTrace-SI/trace-cli/internal/review"
)

const maxReviewRulesPathBytes = 4096
const maxReviewRulesBytes = 16 << 10

type reviewCriteriaSource struct {
	Path   string `json:"path"`
	Commit string `json:"commit"`
}

func reviewCriteria(ctx context.Context, root, path string, target reviewTarget, redactor redact.Redactor) (string, *reviewCriteriaSource, error) {
	if len(path) > maxReviewRulesPathBytes || !utf8.ValidString(path) || strings.ContainsRune(path, 0) ||
		!filepath.IsLocal(path) || filepath.Clean(path) == "." {
		return "", nil, fmt.Errorf("--rules requires a repository-relative file path of at most 4096 bytes")
	}
	path = filepath.ToSlash(filepath.Clean(path))
	var base string
	var excluded bool
	if target.revision != nil {
		base = target.revision.Base
		if target.revision.FollowUp != nil {
			base = target.revision.FollowUp.PullRequestBase
		}
		excluded = target.excluded(path)
	} else {
		var err error
		excluded, err = manifest.CaptureExcluded(root, path)
		if err != nil {
			return "", nil, fmt.Errorf("reading review rules exclusions: %w", err)
		}
		base, err = resolveReviewCommit(ctx, root, "HEAD")
		if err != nil {
			return "", nil, fmt.Errorf("resolving the review rules revision: %w", err)
		}
	}
	if excluded {
		return "", nil, fmt.Errorf("review rules file is excluded from Trace")
	}
	blob, err := committedRegularBlob(ctx, root, base, path)
	if err != nil {
		return "", nil, fmt.Errorf("reading review rules from the base revision: %w", err)
	}
	rules, err := gitBlobLimitedContext(ctx, root, blob, maxReviewRulesBytes)
	if err != nil {
		return "", nil, fmt.Errorf("reading review rules from the base revision: %w", err)
	}
	if !utf8.ValidString(rules) || strings.ContainsRune(rules, 0) {
		return "", nil, fmt.Errorf("review rules must be UTF-8 text")
	}
	displayPath := clipBytes(reviewDisplayPath(path, redactor), maxReviewRulesPathBytes)
	source := &reviewCriteriaSource{Path: displayPath, Commit: base}
	return review.Fence(redactor.Text(rules)) + "\n", source, nil
}
