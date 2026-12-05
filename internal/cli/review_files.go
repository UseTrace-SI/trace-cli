package cli

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"strconv"
	"strings"

	"github.com/UseTrace-SI/trace-cli/internal/manifest"
	"github.com/UseTrace-SI/trace-cli/internal/redact"
	"github.com/UseTrace-SI/trace-cli/internal/review"
	"github.com/spf13/cobra"
)

const maxReviewCatalogFiles = 4096

var errReviewPatchLimit = errors.New("review diff exceeds 64 KiB; use --list-files and select a smaller set with --file")

type reviewPaths struct {
	changed  []string
	eligible []string
}

func listReviewPaths(ctx context.Context, root string, target reviewTarget) (reviewPaths, error) {
	var result reviewPaths
	output, err := readReviewGitDiff(ctx, root, target, 0, "--name-only", "-z", "--")
	if err != nil {
		return result, fmt.Errorf("listing review changes: %w", err)
	}
	if output.truncated {
		return result, fmt.Errorf("changed path list exceeds 64 KiB")
	}
	for file := range strings.SplitSeq(output.data.String(), "\x00") {
		if file == "" {
			continue
		}
		result.changed = append(result.changed, file)
		if manifest.Excluded(file) || target.excluded != nil && target.excluded(file) {
			continue
		}
		result.eligible = append(result.eligible, file)
	}
	return result, nil
}

func readReviewGitDiff(ctx context.Context, root string, target reviewTarget, limit int, args ...string) (*boundedOutput, error) {
	diffArgs := []string{"-C", root, "-c", "core.fsmonitor=false", "-c", "diff.suppressBlankEmpty=false",
		"diff", "--no-ext-diff", "--no-textconv", "--no-renames", "--no-color", "--no-relative",
		"--src-prefix=a/", "--dst-prefix=b/"}
	switch {
	case target.revision != nil:
		diffArgs = append(diffArgs, target.revision.Base, target.revision.Head)
	case target.staged:
		diffArgs = append(diffArgs, "--cached")
	}
	cmd := exec.CommandContext(ctx, "git", append(diffArgs, args...)...)
	cmd.Env = append(cmd.Environ(), "GIT_OPTIONAL_LOCKS=0", "GIT_NO_LAZY_FETCH=1", "GIT_LITERAL_PATHSPECS=0",
		"GIT_GLOB_PATHSPECS=0", "GIT_NOGLOB_PATHSPECS=0", "GIT_ICASE_PATHSPECS=0")
	if target.revision != nil {
		cmd.Env = append(cmd.Env, "GIT_NO_REPLACE_OBJECTS=1")
	}
	var gitErrors boundedOutput
	output := &boundedOutput{limit: limit}
	cmd.Stdout, cmd.Stderr = output, &gitErrors
	return output, cmd.Run()
}

// Git's literal pathspecs still match descendants when a changed file on one
// side of a diff occupies a directory on the other. Exclude every unselected
// changed descendant before asking Git to read patch or line-count content.
func reviewPathspecs(changed, selected []string) []string {
	specs := []string{"--"}
	included := make(map[string]bool, len(selected))
	for _, file := range selected {
		specs = append(specs, ":(top,literal)"+file)
		included[file] = true
	}
	for _, file := range changed {
		if included[file] {
			continue
		}
		for i := 0; i < len(file); i++ {
			if file[i] == '/' && included[file[:i]] {
				specs = append(specs, ":(top,literal,exclude)"+file)
				break
			}
		}
	}
	return specs
}

func readReviewPatch(ctx context.Context, root string, target reviewTarget, changed, selected []string) (string, error) {
	output, err := readReviewGitDiff(ctx, root, target, 0, reviewPathspecs(changed, selected)...)
	if err != nil {
		return "", fmt.Errorf("reading review diff: %w", err)
	}
	if output.truncated {
		return "", errReviewPatchLimit
	}
	return output.data.String(), nil
}

type reviewCatalogFile struct {
	ID      string `json:"id"`
	Path    string `json:"path"`
	Added   int    `json:"added"`
	Removed int    `json:"removed"`
	Binary  bool   `json:"binary"`
}

type reviewFileCatalog struct {
	Protocol int                 `json:"protocol"`
	Revision *reviewRevision     `json:"revision"`
	Files    []reviewCatalogFile `json:"files"`
}

func reviewFileID(revision *reviewRevision, file string) string {
	snapshot := revision.Base + "\x00" + revision.Head
	if pr := revision.PullRequest; pr != nil {
		snapshot += fmt.Sprintf("\x00%s\x00%d\x00%s", pr.Repository, pr.Number, pr.BaseTip)
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte(snapshot+"\x00"+file)))
}

func selectReviewPaths(eligible, files, ids []string, revision *reviewRevision) ([]string, *review.FileScope, error) {
	if len(files)+len(ids) == 0 {
		return eligible, nil, nil
	}
	requestedFiles, requestedIDs := map[string]bool{}, map[string]bool{}
	for _, file := range files {
		requestedFiles[file] = true
	}
	for _, id := range ids {
		requestedIDs[id] = true
	}
	var selected []string
	for _, file := range eligible {
		include := requestedFiles[file]
		delete(requestedFiles, file)
		if len(requestedIDs) > 0 {
			id := reviewFileID(revision, file)
			include = include || requestedIDs[id]
			delete(requestedIDs, id)
		}
		if include {
			selected = append(selected, file)
		}
	}
	if len(requestedFiles) != 0 || len(requestedIDs) != 0 {
		return nil, nil, fmt.Errorf("a selected file is unavailable in this review range; run --list-files and select again")
	}
	scope := &review.FileScope{Selected: len(selected), Available: len(eligible), Paths: []string{}}
	redactor := redact.Redactor{}
	remaining := maxReviewPreviewPathBytes
	for _, file := range selected {
		display := reviewDisplayPath(file, redactor)
		if len(scope.Paths) == maxReviewPreviewFiles || len(display) > remaining {
			break
		}
		scope.Paths = append(scope.Paths, display)
		remaining -= len(display)
	}
	return selected, scope, nil
}

func printReviewFileCatalog(c *cobra.Command, root string, target reviewTarget, paths reviewPaths, jsonOutput bool) error {
	report := reviewFileCatalog{Protocol: 1, Revision: target.revision, Files: []reviewCatalogFile{}}
	if len(paths.eligible) > maxReviewCatalogFiles {
		return fmt.Errorf("changed file listing exceeds %d reviewable files", maxReviewCatalogFiles)
	}
	if len(paths.eligible) > 0 {
		stats, err := readReviewFileStats(c.Context(), root, target, paths)
		if err != nil {
			return err
		}
		for _, file := range paths.eligible {
			entry := stats[file]
			entry.ID = reviewFileID(target.revision, file)
			entry.Path = reviewDisplayPath(file, redact.Redactor{})
			report.Files = append(report.Files, entry)
		}
	}
	out := c.OutOrStdout()
	if jsonOutput {
		return json.NewEncoder(out).Encode(report)
	}
	fmt.Fprintf(out, "%d reviewable files at %s..%s\n", len(report.Files), report.Revision.Base, report.Revision.Head)
	for _, file := range report.Files {
		if file.Binary {
			fmt.Fprintf(out, "binary\t%q\t%s\n", file.Path, file.ID)
		} else {
			fmt.Fprintf(out, "+%d -%d\t%q\t%s\n", file.Added, file.Removed, file.Path, file.ID)
		}
	}
	return nil
}

func readReviewFileStats(ctx context.Context, root string, target reviewTarget, paths reviewPaths) (map[string]reviewCatalogFile, error) {
	if len(paths.eligible) == 0 {
		return nil, nil
	}
	args := append([]string{"--numstat", "-z"}, reviewPathspecs(paths.changed, paths.eligible)...)
	output, err := readReviewGitDiff(ctx, root, target, 192<<10, args...)
	if err != nil {
		return nil, fmt.Errorf("counting review lines: %w", err)
	}
	if output.truncated {
		return nil, fmt.Errorf("changed file metadata exceeds 192 KiB")
	}
	return parseReviewFileStats(output.data.String(), paths.eligible)
}

func parseReviewFileStats(raw string, eligible []string) (map[string]reviewCatalogFile, error) {
	entries := make(map[string]reviewCatalogFile, len(eligible))
	for row := range strings.SplitSeq(raw, "\x00") {
		if row == "" {
			continue
		}
		added, rest, ok := strings.Cut(row, "\t")
		removed, file, separated := strings.Cut(rest, "\t")
		if !ok || !separated || file == "" {
			return nil, fmt.Errorf("invalid Git diff line counts")
		}
		entry := reviewCatalogFile{Binary: added == "-" && removed == "-"}
		if !entry.Binary {
			a, aErr := strconv.Atoi(added)
			d, dErr := strconv.Atoi(removed)
			if aErr != nil || dErr != nil || a < 0 || d < 0 {
				return nil, fmt.Errorf("invalid Git diff line counts")
			}
			entry.Added, entry.Removed = a, d
		}
		if _, duplicate := entries[file]; duplicate {
			return nil, fmt.Errorf("duplicate Git diff line counts")
		}
		entries[file] = entry
	}
	for _, file := range eligible {
		_, found := entries[file]
		if !found || len(entries) != len(eligible) {
			return nil, fmt.Errorf("changed file metadata no longer matches the reviewed paths")
		}
	}
	return entries, nil
}
