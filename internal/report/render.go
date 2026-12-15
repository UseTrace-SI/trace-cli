package report

import (
	"fmt"
	"io"
	"strings"
)

func short(sha string) string { return sha[:min(12, len(sha))] }

func day(rfc string) string { return rfc[:min(10, len(rfc))] }

func (r *Report) scope() string {
	s := fmt.Sprintf("%d commits of %s", r.Range.Commits, r.Range.Rev)
	if r.Range.Since != "" {
		s += " since " + day(r.Range.Since)
	}
	if r.Range.First != "" {
		s += fmt.Sprintf(" (%s to %s)", day(r.Range.First), day(r.Range.Last))
	}
	return s
}

func namedList(items []Named, limit int) string {
	var parts []string
	for i, n := range items {
		if i == limit {
			parts = append(parts, fmt.Sprintf("%d more", len(items)-limit))
			break
		}
		parts = append(parts, fmt.Sprintf("%s %d (%.1f%%)", n.Name, n.Lines, n.Percent))
	}
	return strings.Join(parts, ", ")
}

// WriteText writes the report for a terminal.
func (r *Report) WriteText(w io.Writer) error {
	b := &strings.Builder{}
	fmt.Fprintf(b, "Range: %s\n", r.scope())
	l := r.Lines
	fmt.Fprintf(b, "Committed lines: %d · AI %d (%.1f%%) · human %d · unknown %d\n", l.Total, l.AI, l.AIPercent, l.Human, l.Unknown)
	if l.AI > 0 {
		e := r.Evidence
		fmt.Fprintf(b, "AI evidence: %d recorded, %d from verified notes, %d from unverified notes; %d inferred\n",
			e.Recorded, e.VerifiedNotes, e.UnverifiedNotes, e.Inferred)
		fmt.Fprintf(b, "By agent: %s\n", namedList(r.ByAgent, 8))
		fmt.Fprintf(b, "By model: %s\n", namedList(r.ByModel, 8))
	}
	if len(r.ByPath) > 0 {
		b.WriteString("By path:\n")
		for i, p := range r.ByPath {
			if i == 15 {
				fmt.Fprintf(b, "  … %d more\n", len(r.ByPath)-15)
				break
			}
			fmt.Fprintf(b, "  %-32s %6d lines  AI %5.1f%%  human %d  unknown %d\n", p.Path, p.Total, p.AIPercent, p.Human, p.Unknown)
		}
	}
	if len(r.Durability) > 0 {
		b.WriteString("Durability (AI lines still at " + short(r.Range.Tip) + "):\n")
		for _, d := range r.Durability {
			fmt.Fprintf(b, "  after %2d days: %d of %d (%.1f%%) from %d commits\n", d.Days, d.Surviving, d.AILines, d.Percent, d.Commits)
		}
	}
	if a := r.Acceptance; a != nil {
		fmt.Fprintf(b, "Acceptance: %d committed AI lines, %d lines written by recorded turns (%.1f%%)\n", a.Committed, a.Generated, a.Percent)
	}
	if c := r.Cost; c != nil {
		fmt.Fprintf(b, "Cost: $%.4f across %d turns (%d in / %d out / %d cache-read / %d cache-write)",
			c.TotalUSD, c.Turns, c.TokensIn, c.TokensOut, c.CacheReadTokens, c.CacheWriteTokens)
		if c.USDPerCommit > 0 {
			fmt.Fprintf(b, " · $%.4f/commit", c.USDPerCommit)
		}
		if c.USDPerAILine > 0 {
			fmt.Fprintf(b, " · $%.4f/AI line", c.USDPerAILine)
		}
		b.WriteString("\n")
	}
	for _, n := range r.Notes {
		fmt.Fprintf(b, "Note: %s\n", n)
	}
	_, err := io.WriteString(w, b.String())
	return err
}

var mdEscaper = strings.NewReplacer("|", "\\|", "\n", " ", "\r", " ", "`", "'", "<", "&lt;", ">", "&gt;")

// mdText keeps a value from breaking Markdown.
func mdText(s string) string { return mdEscaper.Replace(s) }

// mdCell is mdText, shortened to fit a table cell.
func mdCell(s string) string {
	s = mdText(s)
	if r := []rune(s); len(r) > 80 {
		s = string(r[:80]) + "…"
	}
	return s
}

// WriteMarkdown writes the report for a pull request comment.
func (r *Report) WriteMarkdown(w io.Writer) error {
	b := &strings.Builder{}
	l := r.Lines
	b.WriteString("### Trace attribution report\n\n")
	fmt.Fprintf(b, "%s.\n\n", mdText(r.scope()))
	b.WriteString("| Committed lines | AI | Human | Unknown |\n| ---: | ---: | ---: | ---: |\n")
	fmt.Fprintf(b, "| %d | %d (%.1f%%) | %d | %d |\n\n", l.Total, l.AI, l.AIPercent, l.Human, l.Unknown)
	if l.AI > 0 {
		e := r.Evidence
		fmt.Fprintf(b, "AI evidence: %d recorded, %d from verified notes, %d from unverified notes; %d inferred.\n\n",
			e.Recorded, e.VerifiedNotes, e.UnverifiedNotes, e.Inferred)
		b.WriteString("| Agent | AI lines | Share |\n| --- | ---: | ---: |\n")
		for _, n := range r.ByAgent {
			fmt.Fprintf(b, "| %s | %d | %.1f%% |\n", mdCell(n.Name), n.Lines, n.Percent)
		}
		b.WriteString("\n| Model | AI lines | Share |\n| --- | ---: | ---: |\n")
		for _, n := range r.ByModel {
			fmt.Fprintf(b, "| %s | %d | %.1f%% |\n", mdCell(n.Name), n.Lines, n.Percent)
		}
		b.WriteString("\n")
	}
	if len(r.ByPath) > 0 {
		b.WriteString("| Path | Lines | AI | Human | Unknown |\n| --- | ---: | ---: | ---: | ---: |\n")
		for i, p := range r.ByPath {
			if i == 20 {
				break
			}
			fmt.Fprintf(b, "| `%s` | %d | %.1f%% | %d | %d |\n", mdCell(p.Path), p.Total, p.AIPercent, p.Human, p.Unknown)
		}
		b.WriteString("\n")
	}
	if len(r.Durability) > 0 {
		b.WriteString("| AI lines committed at least | Still present | Commits |\n| --- | ---: | ---: |\n")
		for _, d := range r.Durability {
			fmt.Fprintf(b, "| %d days ago | %d of %d (%.1f%%) | %d |\n", d.Days, d.Surviving, d.AILines, d.Percent, d.Commits)
		}
		b.WriteString("\n")
	}
	if a := r.Acceptance; a != nil {
		fmt.Fprintf(b, "Acceptance: %d committed AI lines, %d lines written by recorded turns (%.1f%%).\n\n", a.Committed, a.Generated, a.Percent)
	}
	if c := r.Cost; c != nil {
		fmt.Fprintf(b, "Cost: $%.4f across %d turns (%d in / %d out / %d cache-read / %d cache-write)",
			c.TotalUSD, c.Turns, c.TokensIn, c.TokensOut, c.CacheReadTokens, c.CacheWriteTokens)
		if c.USDPerCommit > 0 {
			fmt.Fprintf(b, " · $%.4f/commit", c.USDPerCommit)
		}
		if c.USDPerAILine > 0 {
			fmt.Fprintf(b, " · $%.4f/AI line", c.USDPerAILine)
		}
		b.WriteString(".\n\n")
	}
	for _, n := range r.Notes {
		fmt.Fprintf(b, "> %s\n\n", mdText(n))
	}
	_, err := io.WriteString(w, b.String())
	return err
}
