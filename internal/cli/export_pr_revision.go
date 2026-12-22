package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"

	"github.com/UseTrace-SI/trace-cli/internal/engine"
	"github.com/UseTrace-SI/trace-cli/internal/redact"
	"github.com/UseTrace-SI/trace-cli/internal/review"
	"github.com/spf13/cobra"
)

const maxPRProvenanceRanges = 200

type prRevisionExport struct {
	Protocol      int                      `json:"protocol"`
	Format        string                   `json:"format"`
	Revision      *reviewRevision          `json:"revision"`
	Ranges        []review.ProvenanceRange `json:"ranges"`
	OmittedRanges int                      `json:"omitted_ranges"`
	Markdown      string                   `json:"markdown,omitempty"`
	Path          string                   `json:"path,omitempty"`
}

func exportPRRevision(c *cobra.Command, repoPath, out, source string, jsonOutput bool, resolve func(context.Context, string, string) (reviewTarget, error)) error {
	root, err := initializedRoot(repoPath)
	if err != nil {
		return err
	}
	target, err := resolve(c.Context(), root, source)
	if err != nil {
		return err
	}
	revision := target.revision
	paths, diff, err := reviewDiff(c.Context(), root, target)
	if err != nil {
		return err
	}
	files, ok := review.ParseDiff(diff, paths)
	if !ok {
		return fmt.Errorf("reading committed diff hunks for provenance")
	}
	e, err := engine.Open(root)
	if err != nil {
		return err
	}
	defer e.Close()

	report := prRevisionExport{Protocol: 1, Format: "pr-markdown", Revision: revision, Ranges: []review.ProvenanceRange{}}
	for _, f := range files {
		if err := c.Context().Err(); err != nil {
			return err
		}
		ranges := prFileProvenance(e, target, f)
		keep := min(len(ranges), maxPRProvenanceRanges-len(report.Ranges))
		report.Ranges = append(report.Ranges, ranges[:keep]...)
		report.OmittedRanges += len(ranges) - keep
	}
	markdown := review.ProvenanceMarkdown(revision.Base, revision.Head, report.Ranges, report.OmittedRanges)
	if out == "" || out == "-" {
		if jsonOutput {
			report.Markdown = markdown
			return json.NewEncoder(c.OutOrStdout()).Encode(report)
		}
		_, err := io.WriteString(c.OutOrStdout(), markdown)
		return err
	}
	if err := writePrivateFile(out, func(w io.Writer) error { _, err := io.WriteString(w, markdown); return err }); err != nil {
		return err
	}
	if jsonOutput {
		report.Path = out
		return json.NewEncoder(c.OutOrStdout()).Encode(report)
	}
	_, err = fmt.Fprintf(c.OutOrStdout(), "Exported PR provenance to %s\n", out)
	return err
}

func prFileProvenance(e *engine.Engine, target reviewTarget, f review.FileDiff) []review.ProvenanceRange {
	added := f.AddedLines()
	if len(added) == 0 {
		return nil
	}
	origins, reason := explainReviewFile(e, target, f, added)
	redactor := redact.Redactor{}
	path := redactor.Text(f.Path)
	var ranges []review.ProvenanceRange
	for _, line := range added {
		origin := origins[line]
		entry := review.ProvenanceRange{
			Path: path, StartLine: line, EndLine: line, Agent: redactor.Text(origin.Agent),
			Step: origin.Step, TurnID: redactor.Text(origin.TurnID), Confidence: string(origin.Confidence), Evidence: string(origin.Evidence), Reason: origin.Evidence.Reason(),
		}
		switch {
		case reason != "":
			entry.Agent, entry.Confidence = "unavailable", "uncertain"
		case entry.Agent == "":
			entry.Agent, entry.Confidence = "unknown", "uncertain"
		}
		if n := len(ranges); n != 0 {
			previous := &ranges[n-1]
			if previous.EndLine+1 == line && previous.Agent == entry.Agent && previous.TurnID == entry.TurnID &&
				previous.Step == entry.Step && previous.Confidence == entry.Confidence && previous.Evidence == entry.Evidence {
				previous.EndLine = line
				continue
			}
		}
		ranges = append(ranges, entry)
	}
	return ranges
}
