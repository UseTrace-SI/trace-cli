package review

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/UseTrace-SI/trace-cli/internal/textutil"
)

// ProvenanceRange describes adjacent added lines with one recorded origin.
type ProvenanceRange struct {
	Path       string `json:"path"`
	StartLine  int    `json:"start_line"`
	EndLine    int    `json:"end_line"`
	Agent      string `json:"agent"`
	Step       int64  `json:"step,omitempty"`
	TurnID     string `json:"turn_id,omitempty"`
	Confidence string `json:"confidence"`
	// Evidence is what ties the change to its author, or why nothing does, and
	// Reason says that in words.
	Evidence string `json:"evidence,omitempty"`
	Reason   string `json:"reason,omitempty"`
}

// ProvenanceMarkdown renders attribution metadata without prompts or file contents.
func ProvenanceMarkdown(base, head string, ranges []ProvenanceRange, omitted int) string {
	var b strings.Builder
	b.WriteString("### Trace provenance\n\n")
	fmt.Fprintf(&b, "Compared `%s` to `%s`. Locations use the head revision.\n\n", base, head)
	if len(ranges) == 0 {
		b.WriteString("No reviewable added lines.\n")
		return b.String()
	}
	b.WriteString("| Location | Origin | Turn | Checkpoint | Confidence |\n")
	b.WriteString("| --- | --- | --- | --- | --- |\n")
	for _, entry := range ranges {
		location := fmt.Sprintf("%s:%d", textutil.Printable(entry.Path), entry.StartLine)
		if entry.EndLine != entry.StartLine {
			location += "-" + strconv.Itoa(entry.EndLine)
		}
		step := "—"
		if entry.Step > 0 {
			step = fmt.Sprintf("`trace show %d`", entry.Step)
		}
		turn := "—"
		if entry.TurnID != "" {
			turn = mdCell(textutil.Printable(entry.TurnID))
		}
		confidence := entry.Confidence
		if confidence != "exact" && entry.Reason != "" {
			confidence += ": " + entry.Reason
		}
		fmt.Fprintf(&b, "| %s | %s | %s | %s | %s |\n",
			mdCell(location), mdCell(textutil.Printable(entry.Agent)), turn, step, mdCell(confidence))
	}
	if omitted > 0 {
		fmt.Fprintf(&b, "\n%d additional line ranges omitted.\n", omitted)
	}
	return b.String()
}
