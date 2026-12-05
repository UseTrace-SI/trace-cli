package cli

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"

	"github.com/UseTrace-SI/trace-cli/internal/gitx"
	"github.com/UseTrace-SI/trace-cli/internal/redact"
	"github.com/UseTrace-SI/trace-cli/internal/review"
	"github.com/spf13/cobra"
)

const maxReviewSectionSource = 8 << 20

type reviewSectionEntry struct {
	review.LineScope
	ID        string `json:"id"`
	PatchSize int    `json:"patch_bytes"`
}

type reviewSectionCatalog struct {
	Protocol int                  `json:"protocol"`
	Revision *reviewRevision      `json:"revision"`
	Path     string               `json:"path"`
	FileID   string               `json:"file_id"`
	Sections []reviewSectionEntry `json:"sections"`
}

func readReviewSections(ctx context.Context, root string, target reviewTarget, changed []string, file string, redactor redact.Redactor) ([]review.PatchSection, error) {
	flags := []string{"--full-index", "--unified=3", "--no-indent-heuristic", "--diff-algorithm=myers", "--submodule=short",
		"--output-indicator-old=-", "--output-indicator-new=+", "--output-indicator-context= "}
	output, err := readReviewGitDiff(ctx, root, target, maxReviewSectionSource, append(flags, reviewPathspecs(changed, []string{file})...)...)
	if err != nil {
		return nil, fmt.Errorf("reading file sections: %w", err)
	}
	if output.truncated {
		return nil, fmt.Errorf("file patch exceeds the 8 MiB section analysis limit")
	}
	patch := output.data.String()
	header, oldID, headID, err := review.SectionPatchHeader(patch)
	if err != nil {
		return nil, err
	}
	read := func(id string) (string, error) {
		if !gitx.ValidSHA(id) || len(id) != len(target.revision.Head) {
			return "", fmt.Errorf("invalid full blob ID in Git patch")
		}
		if gitx.ZeroSHA(id) {
			return "", nil
		}
		return gitBlobLimitedContext(ctx, root, id, maxReviewSectionSource)
	}
	old, err := read(oldID)
	if err != nil {
		return nil, fmt.Errorf("opening base section source: %w", err)
	}
	head, err := read(headID)
	if err != nil {
		return nil, fmt.Errorf("opening head section source: %w", err)
	}
	return review.SplitReviewPatch(patch[len(header):], redactor.LineText(header), old, head, redactor.LineText(old), redactor.LineText(head))
}

func newReviewSectionCatalog(target reviewTarget, file string, sections []review.PatchSection, redactor redact.Redactor) reviewSectionCatalog {
	report := reviewSectionCatalog{Protocol: 1, Revision: target.revision, Path: reviewDisplayPath(file, redactor),
		FileID: reviewFileID(target.revision, file), Sections: make([]reviewSectionEntry, 0, len(sections))}
	for i, part := range sections {
		scope := review.LineScope{SectionRange: part.SectionRange, Number: i + 1, Total: len(sections)}
		identity := fmt.Sprintf("trace-review-section-v1\x00%s\x00%d\x00%d,%d:%d,%d",
			report.FileID, scope.Number, scope.OldStart, scope.OldCount, scope.NewStart, scope.NewCount)
		report.Sections = append(report.Sections, reviewSectionEntry{LineScope: scope,
			ID: fmt.Sprintf("%x", sha256.Sum256([]byte(identity))), PatchSize: len(part.Patch)})
	}
	return report
}

func printReviewSections(c *cobra.Command, report reviewSectionCatalog, jsonOutput bool) error {
	out := c.OutOrStdout()
	if jsonOutput {
		return json.NewEncoder(out).Encode(report)
	}
	fmt.Fprintf(out, "%q at %s..%s\n", report.Path, report.Revision.Base, report.Revision.Head)
	for _, section := range report.Sections {
		if section.PatchSize == 0 {
			fmt.Fprintf(out, "%s One line exceeds the section limit.\n", section.Summary())
		} else {
			fmt.Fprintf(out, "%s %d bytes\t%s\n", section.Summary(), section.PatchSize, section.ID)
		}
	}
	return nil
}
