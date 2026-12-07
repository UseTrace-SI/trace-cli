package cli

import (
	"context"
	"fmt"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/UseTrace-SI/trace-cli/internal/gitx"
	"github.com/UseTrace-SI/trace-cli/internal/manifest"
	"github.com/UseTrace-SI/trace-cli/internal/redact"
	"github.com/UseTrace-SI/trace-cli/internal/review"
)

const (
	maxReviewRulesPathBytes = 4096
	// maxReviewRulesBytes bounds the merged, redacted criteria text: rules are
	// repository-supplied and cannot grow a prompt without limit.
	maxReviewRulesBytes = 16 << 10
	// maxReviewRuleFiles bounds a rules directory.
	maxReviewRuleFiles = 64
	// maxReviewRulesListing bounds the git ls-tree output used to enumerate
	// a rules directory before the file count is checked.
	maxReviewRulesListing = 1 << 20
)

// reviewCriteriaSource is the JSON preview of the rules that governed a
// review. Rules lists each applied block in merge order; it is omitted when
// no block matched the reviewed paths.
type reviewCriteriaSource struct {
	Path   string             `json:"path"`
	Commit string             `json:"commit"`
	Rules  []reviewRuleSource `json:"rules,omitempty"`
}

type reviewRuleSource struct {
	Path  string `json:"path"`
	Scope string `json:"scope"`
}

type reviewRuleFile struct {
	Path         string
	Text         string
	DefaultScope string
}

// reviewCriteria reads review rules from the comparison's base revision, or
// from HEAD for a working-tree or staged review, so a pull request cannot
// inject rules with its own changes. path may name a regular file or a
// directory; a directory's files are merged broadest scope first.
func reviewCriteria(ctx context.Context, root, path string, target reviewTarget, reviewed []string, redactor redact.Redactor) (string, *reviewCriteriaSource, error) {
	if len(path) > maxReviewRulesPathBytes || !utf8.ValidString(path) || strings.ContainsRune(path, 0) ||
		!filepath.IsLocal(path) || filepath.Clean(path) == "." {
		return "", nil, fmt.Errorf("--rules requires a repository-relative file or directory path of at most 4096 bytes")
	}
	path = filepath.ToSlash(filepath.Clean(path))
	var base string
	var excluded func(string) bool
	if target.revision != nil {
		base = target.revision.Base
		if target.revision.FollowUp != nil {
			base = target.revision.FollowUp.PullRequestBase
		}
		excluded = target.excluded
	} else {
		var err error
		excluded, err = manifest.PathExclusions(root)
		if err != nil {
			return "", nil, fmt.Errorf("reading review rules exclusions: %w", err)
		}
		base, err = resolveReviewCommit(ctx, root, "HEAD")
		if err != nil {
			return "", nil, fmt.Errorf("resolving the review rules revision: %w", err)
		}
	}
	files, err := readReviewRuleFiles(ctx, root, base, path, excluded)
	if err != nil {
		return "", nil, err
	}
	text, applied, err := mergeReviewRules(files, reviewed, redactor)
	if err != nil {
		return "", nil, err
	}
	displayPath := clipBytes(reviewDisplayPath(path, redactor), maxReviewRulesPathBytes)
	source := &reviewCriteriaSource{Path: displayPath, Commit: base, Rules: applied}
	return review.Fence(text), source, nil
}

// readReviewRuleFiles lists path in commit and reads each regular, non-excluded
// blob. A file path is strict: it must be one regular file and not excluded.
// A directory skips symlinks, submodules and excluded files, and is ordered by
// scope depth (broader first) and then by path.
func readReviewRuleFiles(ctx context.Context, root, commit, rulesPath string, excluded func(string) bool) ([]reviewRuleFile, error) {
	listing, err := reviewGitLimited(ctx, root, maxReviewRulesListing,
		"--literal-pathspecs", "ls-tree", "-r", "-z", "--full-tree", commit, "--", rulesPath)
	if err != nil {
		return nil, fmt.Errorf("listing review rules at the base revision: %w", err)
	}
	entries := strings.Split(strings.TrimSuffix(listing, "\x00"), "\x00")
	if len(entries) == 1 && entries[0] == "" {
		return nil, fmt.Errorf("review rules %q were not found at the base revision", rulesPath)
	}
	files := make([]reviewRuleFile, 0, len(entries))
	for _, entry := range entries {
		meta, name, ok := strings.Cut(entry, "\t")
		fields := strings.Fields(meta)
		if !ok || len(fields) != 3 || !gitx.ValidSHA(fields[2]) {
			return nil, fmt.Errorf("reading review rules from the base revision: unexpected Git tree entry")
		}
		mode, kind, object := fields[0], fields[1], fields[2]
		if name != rulesPath && !strings.HasPrefix(name, rulesPath+"/") {
			return nil, fmt.Errorf("reading review rules from the base revision: Git returned an unrelated path")
		}
		if mode != "100644" && mode != "100755" {
			if name == rulesPath {
				return nil, fmt.Errorf("reading review rules from the base revision: the commit does not contain a regular file at that path")
			}
			continue
		}
		if kind != "blob" || !gitx.ValidSHA(object) {
			continue
		}
		if excluded(name) {
			if name == rulesPath {
				return nil, fmt.Errorf("review rules file is excluded from Trace")
			}
			continue
		}
		if len(name) > maxReviewRulesPathBytes || !utf8.ValidString(name) || strings.ContainsRune(name, 0) {
			continue
		}
		text, err := gitBlobLimitedContext(ctx, root, object, maxReviewRulesBytes)
		if err != nil {
			return nil, fmt.Errorf("reading review rules from the base revision: %w", err)
		}
		if !utf8.ValidString(text) || strings.ContainsRune(text, 0) {
			return nil, fmt.Errorf("review rules must be UTF-8 text")
		}
		files = append(files, reviewRuleFile{Path: name, Text: text, DefaultScope: reviewRuleDefaultScope(rulesPath, name)})
		if len(files) > maxReviewRuleFiles {
			return nil, fmt.Errorf("review rules directory has more than %d files", maxReviewRuleFiles)
		}
	}
	if len(files) == 0 {
		return nil, fmt.Errorf("review rules %q have no readable files at the base revision", rulesPath)
	}
	sort.SliceStable(files, func(i, j int) bool {
		di, dj := strings.Count(files[i].DefaultScope, "/"), strings.Count(files[j].DefaultScope, "/")
		if di != dj {
			return di < dj
		}
		return files[i].Path < files[j].Path
	})
	return files, nil
}

// reviewRuleDefaultScope maps a rules file to the repository paths it covers
// by default: a file at the rules root covers everything and one in a
// subdirectory covers that directory's tree.
func reviewRuleDefaultScope(rulesRoot, file string) string {
	if file == rulesRoot {
		return "**"
	}
	dir := path.Dir(strings.TrimPrefix(file, rulesRoot+"/"))
	if dir == "." {
		return "**"
	}
	return dir + "/**"
}

// mergeReviewRules renders the sections that apply to at least one reviewed
// path, in source order, with a generated provenance header for each. The
// merged text, including headers, is bounded by maxReviewRulesBytes.
func mergeReviewRules(files []reviewRuleFile, reviewed []string, redactor redact.Redactor) (string, []reviewRuleSource, error) {
	var text strings.Builder
	applied := make([]reviewRuleSource, 0, len(files))
	for _, file := range files {
		sections, err := review.SplitRuleSections(file.Text, file.DefaultScope)
		if err != nil {
			return "", nil, fmt.Errorf("review rules in %s: %w", reviewDisplayPath(file.Path, redactor), err)
		}
		display := clipBytes(reviewDisplayPath(file.Path, redactor), maxReviewRulesPathBytes)
		for _, section := range sections {
			matches := false
			for _, name := range reviewed {
				if review.MatchRulePath(section.Glob, name) {
					matches = true
					break
				}
			}
			if !matches {
				continue
			}
			scope := clipBytes(reviewDisplayPath(section.Glob, redactor), maxReviewRulesPathBytes)
			body := strings.ToValidUTF8(redactor.Text(section.Text), "\uFFFD")
			block := fmt.Sprintf("### %s (applies to %s)\n%s\n\n", display, scope, body)
			if text.Len()+len(block) > maxReviewRulesBytes {
				return "", nil, fmt.Errorf("review rules exceed 16 KiB after merging; narrow the rules directory or split the review")
			}
			text.WriteString(block)
			applied = append(applied, reviewRuleSource{Path: display, Scope: scope})
		}
	}
	// A single unscoped source is fully described by path and commit; list
	// the entries only when scoping or merging makes them interesting.
	if len(applied) == 1 && applied[0].Scope == "**" {
		applied = nil
	}
	return text.String(), applied, nil
}
