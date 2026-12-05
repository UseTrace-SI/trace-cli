package companions

import (
	"context"
	"path"
	"strings"
	"time"
)

type ReviewLocation struct {
	File string `json:"file"`
	Name string `json:"name"`
	Line int    `json:"line"`
}

type ReviewSide struct {
	ReviewLocation
	Callers          []ReviewLocation `json:"callers"`
	CallersTruncated bool             `json:"callers_truncated"`
	Upstream         *ReviewUpstream  `json:"upstream,omitempty"`
}

type ReviewUpstream struct {
	Paths       [][]ReviewLocation `json:"paths,omitempty"`
	TestPaths   [][]ReviewLocation `json:"test_paths,omitempty"`
	JSTestPaths [][]ReviewLocation `json:"js_test_paths,omitempty"`
	RouteTests  []ReviewRouteTest  `json:"route_tests,omitempty"`
	Truncated   bool               `json:"truncated"`
}

type ReviewRouteTest struct {
	File   string `json:"file"`
	Line   int    `json:"line"`
	Method string `json:"method,omitempty"`
}

type ReviewCallCoverage struct {
	Observed    int                       `json:"observed"`
	Resolved    int                       `json:"resolved"`
	ByExtension []ReviewExtensionCoverage `json:"by_extension,omitempty"`
}

type ReviewExtensionCoverage struct {
	Extension           string `json:"extension"`
	Observed            int    `json:"observed"`
	Resolved            int    `json:"resolved"`
	Typed               int    `json:"typed"`
	Dynamic             int    `json:"dynamic"`
	BuiltinOrConversion int    `json:"builtin_or_conversion"`
}

type ReviewChange struct {
	Kind string          `json:"kind"`
	File string          `json:"file"`
	Name string          `json:"name"`
	Base *ReviewSide     `json:"base"`
	Head *ReviewSide     `json:"head"`
	Move *ReviewFileMove `json:"file_move,omitempty"`
}

type ReviewFileMove struct {
	Evidence          string  `json:"evidence"`
	SimilarityPercent float64 `json:"similarity_percent"`
}

type ReviewCallTargetChange struct {
	Caller ReviewLocation  `json:"caller"`
	Base   *ReviewLocation `json:"base_target"`
	Head   *ReviewLocation `json:"head_target"`
}

type ReviewCallTargetChanges struct {
	ConfigFiles []string                 `json:"config_files"`
	Changes     []ReviewCallTargetChange `json:"changes"`
	Truncated   bool                     `json:"truncated,omitempty"`
}

type ReviewEvidence struct {
	EditedRenameStatus string                   `json:"edited_rename_status,omitempty"`
	ReviewPolicyCommit string                   `json:"review_policy_commit,omitempty"`
	Repo               string                   `json:"repo"`
	Base               string                   `json:"base_commit"`
	Head               string                   `json:"head_commit"`
	SourceMode         string                   `json:"source_mode"`
	Evidence           string                   `json:"evidence"`
	BaseFiles          int                      `json:"base_files"`
	HeadFiles          int                      `json:"head_files"`
	OmittedChanges     int                      `json:"omitted_changes"`
	Changes            []ReviewChange           `json:"changes"`
	BaseCoverage       *ReviewCallCoverage      `json:"base_call_coverage,omitempty"`
	HeadCoverage       *ReviewCallCoverage      `json:"head_call_coverage,omitempty"`
	UpstreamDepth      int                      `json:"upstream_depth,omitempty"`
	UpstreamPartial    bool                     `json:"upstream_partial,omitempty"`
	CallTargetChanges  *ReviewCallTargetChanges `json:"call_target_changes,omitempty"`
}

// CompareForReview only accepts Graph evidence for the exact Git objects and
// repository used by the review. The regular checkout index is never consulted.
func CompareForReview(ctx context.Context, root, base, head, reviewPolicyCommit string, files []string) (ReviewEvidence, State) {
	root, err := canonicalRoot(root)
	if err != nil {
		return ReviewEvidence{}, State{Status: "failed"}
	}
	var report ReviewEvidence
	args := []string{"--repo", root, "compare", "--base", base, "--head", head, "--review-evidence"}
	if reviewPolicyCommit != "" {
		args = append(args, "--review-policy-rev="+reviewPolicyCommit)
	}
	for _, file := range files {
		args = append(args, "--review-file="+file)
	}
	state := run(ctx, root, "trace-graph", 2*time.Minute+2*time.Second, &report, args...)
	if state.Status != "ready" {
		return ReviewEvidence{}, state
	}
	if report.Repo != root || report.Base != base || report.Head != head || report.ReviewPolicyCommit != reviewPolicyCommit || report.SourceMode != "local_git_objects" ||
		report.Evidence != "direct_static_calls" || report.Changes == nil || len(report.Changes) > 24 ||
		report.BaseFiles < 0 || report.HeadFiles < 0 || report.OmittedChanges < 0 ||
		(report.EditedRenameStatus != "" && report.EditedRenameStatus != "complete" && report.EditedRenameStatus != "budget_exceeded") ||
		report.UpstreamDepth < 0 || report.UpstreamDepth > 3 || (report.UpstreamPartial && report.UpstreamDepth == 0) ||
		(report.BaseCoverage == nil) != (report.HeadCoverage == nil) ||
		!validReviewCoverage(report.BaseCoverage) || !validReviewCoverage(report.HeadCoverage) || !validReviewCallTargetChanges(report.CallTargetChanges) {
		return ReviewEvidence{}, State{Status: "invalid_response"}
	}
	for _, change := range report.Changes {
		if change.Move != nil && !validReviewMove(change, report.EditedRenameStatus) {
			return ReviewEvidence{}, State{Status: "invalid_response"}
		}
		for _, side := range []*ReviewSide{change.Base, change.Head} {
			if side != nil && (side.Line < 1 || side.Callers == nil || len(side.Callers) > 6 || !validReviewUpstream(side.Upstream, report.UpstreamDepth)) {
				return ReviewEvidence{}, State{Status: "invalid_response"}
			}
		}
	}
	return report, state
}

func validReviewCallTargetChanges(changes *ReviewCallTargetChanges) bool {
	if changes == nil {
		return true
	}
	if len(changes.ConfigFiles) == 0 || len(changes.ConfigFiles) > 16 || len(changes.Changes) == 0 || len(changes.Changes) > 16 {
		return false
	}
	seen := map[string]bool{}
	for _, file := range changes.ConfigFiles {
		if !strings.HasSuffix(file, ".json") || seen[file] {
			return false
		}
		seen[file] = true
	}
	validLocation := func(location *ReviewLocation) bool {
		return location == nil || (location.File != "" && location.Name != "" && location.Line > 0 && location.Line <= 1<<20)
	}
	for _, change := range changes.Changes {
		if !validLocation(&change.Caller) || !validLocation(change.Base) || !validLocation(change.Head) ||
			(change.Base == nil && change.Head == nil) || (change.Base != nil && change.Head != nil && *change.Base == *change.Head) {
			return false
		}
	}
	return true
}

func validReviewMove(change ReviewChange, status string) bool {
	if change.Base == nil || change.Head == nil || change.Base.File == change.Head.File ||
		(change.File != change.Base.File && change.File != change.Head.File) ||
		!strings.EqualFold(path.Ext(change.Base.File), path.Ext(change.Head.File)) {
		return false
	}
	move := change.Move
	return move.Evidence == "exact" && move.SimilarityPercent == 100 ||
		move.Evidence == "edited" && status == "complete" && move.SimilarityPercent >= 70 && move.SimilarityPercent <= 100
}

func validReviewCoverage(c *ReviewCallCoverage) bool {
	if c == nil {
		return true
	}
	if c.Resolved < 0 || c.Resolved > c.Observed || c.Observed > 100000 || len(c.ByExtension) > 64 {
		return false
	}
	var observed, resolved int
	seen := map[string]bool{}
	for _, row := range c.ByExtension {
		ext := row.Extension
		if len(ext) < 2 || len(ext) > 16 || ext[0] != '.' || seen[ext] ||
			strings.ContainsFunc(ext[1:], func(r rune) bool { return (r < 'a' || r > 'z') && (r < '0' || r > '9') }) ||
			row.Observed < 1 || row.Observed > c.Observed || row.Resolved < 0 || row.Resolved > row.Observed ||
			row.Typed < 0 || row.Typed > row.Resolved || row.Dynamic < 0 || row.Dynamic > row.Observed-row.Resolved ||
			row.BuiltinOrConversion < 0 || row.BuiltinOrConversion > row.Observed-row.Resolved-row.Dynamic {
			return false
		}
		seen[ext] = true
		observed += row.Observed
		resolved += row.Resolved
	}
	return c.ByExtension == nil || observed == c.Observed && resolved == c.Resolved
}

func validReviewUpstream(upstream *ReviewUpstream, depth int) bool {
	if upstream == nil {
		return true
	}
	if depth == 0 || len(upstream.Paths) > 3 || len(upstream.TestPaths)+len(upstream.JSTestPaths) > 3 || len(upstream.RouteTests) > 3 {
		return false
	}
	for _, request := range upstream.RouteTests {
		if request.Line < 1 || !jsReviewTestFile(request.File) {
			return false
		}
		switch request.Method {
		case "", "GET", "HEAD", "POST", "PUT", "DELETE", "OPTIONS", "PATCH":
		default:
			return false
		}
	}
	for _, category := range []struct {
		paths     [][]ReviewLocation
		minHops   int
		validFile func(string) bool
	}{
		{upstream.Paths, 2, nil},
		{upstream.TestPaths, 1, func(file string) bool { return strings.HasSuffix(file, "_test.go") }},
		{upstream.JSTestPaths, 1, jsReviewTestFile},
	} {
		for _, chain := range category.paths {
			if len(chain) < category.minHops || len(chain) > depth ||
				(category.validFile != nil && !category.validFile(chain[len(chain)-1].File)) {
				return false
			}
			for _, hop := range chain {
				if hop.Line < 1 || hop.File == "" || hop.Name == "" {
					return false
				}
			}
		}
	}
	return true
}

func jsReviewTestFile(file string) bool {
	ext := path.Ext(file)
	switch ext {
	case ".js", ".jsx", ".mjs", ".cjs", ".ts", ".tsx", ".mts", ".cts":
		name := strings.TrimSuffix(path.Base(file), ext)
		return strings.HasSuffix(name, ".test") || strings.HasSuffix(name, ".spec")
	}
	return false
}
