package cli

import (
	"fmt"
	"strings"

	"github.com/UseTrace-SI/trace-cli/internal/attribution"
	"github.com/UseTrace-SI/trace-cli/internal/checks"
	"github.com/UseTrace-SI/trace-cli/internal/explain"
	"github.com/UseTrace-SI/trace-cli/internal/policy"
	"github.com/UseTrace-SI/trace-cli/internal/report"
	"github.com/UseTrace-SI/trace-cli/internal/review"
	"github.com/UseTrace-SI/trace-cli/internal/share"
	"github.com/UseTrace-SI/trace-cli/internal/verify"
)

func (r *verifyReport) headline() string {
	switch r.Readiness {
	case readyToReview:
		return "Ready"
	case reviewBlocked:
		return "Blocked"
	case reviewPending:
		return "Review pending"
	}
	return "Not verified: no check is required"
}

func (r *verifyReport) approvalLine() string {
	var reviews []string
	for _, v := range r.Approval.Reviews {
		s := v.Reviewer + " " + strings.ReplaceAll(v.State, "_", " ") + " " + shortHead(v.Revision)
		if !v.Counts {
			s += " (no role in this repository, so it does not count)"
		} else if !v.Current {
			s += ", not the current commit"
		}
		reviews = append(reviews, s)
	}
	detail := strings.Join(reviews, "; ")
	if detail != "" {
		detail = " (" + detail + ")"
	}
	switch r.Approval.State {
	case verify.Approved:
		return "current" + detail
	case verify.ApprovalStale:
		return "out of date" + detail
	case verify.ChangesRequested:
		return "changes requested" + detail
	case verify.NoApproval:
		return "none yet" + detail
	}
	return "not known here"
}

func (a verifyLineRange) lines() string {
	if a.StartLine == a.EndLine {
		return fmt.Sprintf("%s:%d", a.Path, a.StartLine)
	}
	return fmt.Sprintf("%s:%d-%d", a.Path, a.StartLine, a.EndLine)
}

func (a verifyLineRange) who() string {
	switch a.Author {
	case report.AI:
		if a.Model != "" {
			return a.Agent + " (" + a.Model + ")"
		}
		return a.Agent
	case report.Human:
		return "human"
	}
	return "unknown"
}

func (a verifyLineRange) proof() string {
	if a.Evidence == "none" && a.Basis != "" {
		return a.Basis.Reason()
	}
	proof := map[string]string{"recorded": "recorded here", "signed-note": "signed note", "untrusted-note": "note signed by an untrusted key",
		"unsigned-note": "unsigned note", "imported": "another tool's record", "none": "no record"}[a.Evidence]
	switch {
	case a.Match == "inferred" && a.Basis.Inferred():
		proof += ", inferred: " + a.Basis.Reason()
	case a.Match == "inferred":
		proof += ", inferred after a Git rewrite"
	}
	return proof
}

// rows are the authorship ranges to show people, agents' lines first.
func (r *verifyReport) rows() (rows []verifyLineRange, more int) {
	for _, want := range []bool{true, false} {
		for _, a := range r.Authorship {
			if (a.Author == report.AI) == want {
				rows = append(rows, a)
			}
		}
	}
	more = r.Omitted
	if len(rows) > maxVerifyRows {
		more += len(rows) - maxVerifyRows
		rows = rows[:maxVerifyRows]
	}
	return rows, more
}

func mergeNote(c verify.Check) string {
	if c.Run != nil && c.Run.OnMerge {
		return ", on GitHub's temporary merge with the base"
	}
	return ""
}

func (r *verifyReport) text() string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s at %s\n", r.headline(), shortHead(r.Head))
	for _, a := range r.NextActions {
		fmt.Fprintf(&b, "  next: %s\n", a)
	}
	if len(r.Checks) > 0 {
		b.WriteString("Required checks:\n")
		for _, c := range r.Checks {
			fmt.Fprintf(&b, "  %-12s %s: %s%s\n", c.State, c.Name, c.Reason, mergeNote(c))
		}
	}
	if len(r.OtherChecks) > 0 {
		b.WriteString("Other checks (not required, so they do not count):\n")
		for _, c := range r.OtherChecks {
			fmt.Fprintf(&b, "  %-12s %s\n", c.State, c.Name)
		}
	}
	r.testsText(&b)
	if len(r.Findings) > 0 {
		b.WriteString("Open findings:\n")
		for _, f := range r.Findings[:min(len(r.Findings), maxVerifyRows)] {
			fmt.Fprintf(&b, "  %s\n", findingLine(f))
		}
		if n := len(r.Findings) - maxVerifyRows; n > 0 {
			fmt.Fprintf(&b, "  and %d more\n", n)
		}
	}
	if said := r.noted(); len(said) > 0 {
		b.WriteString("Noted with trace evidence, which proves nothing by itself:\n")
		for _, line := range said {
			fmt.Fprintf(&b, "  %s\n", line)
		}
	}
	fmt.Fprintf(&b, "Approval: %s\n", r.approvalLine())
	if r.Policy != nil {
		fmt.Fprintf(&b, "Policy: %s\n", r.PolicyStatus)
		for _, v := range r.brokenRules() {
			fmt.Fprintf(&b, "  %s: %s\n", v.Rule, v.Message)
		}
	}
	fmt.Fprintf(&b, "Changed lines: %d (AI %d, human %d, unknown %d)\n", r.Lines.Total, r.Lines.AI, r.Lines.Human, r.Lines.Unknown)
	rows, more := r.rows()
	for _, a := range rows {
		fmt.Fprintf(&b, "  %s  %s  %s\n", a.lines(), a.who(), a.proof())
		if a.TurnID != "" {
			fmt.Fprintf(&b, "    %s\n", attribution.TurnURL(a.TurnID))
		}
	}
	if more > 0 {
		fmt.Fprintf(&b, "  and %d more ranges (see --json)\n", more)
	}
	if len(rows) > 0 {
		fmt.Fprintf(&b, "Why a line is there: trace explain %s --rev %s\n", explain.Argument(rows[0].Path, rows[0].StartLine), shortHead(r.Head))
	}
	for _, n := range r.Notes {
		fmt.Fprintf(&b, "Note: %s\n", n)
	}
	return b.String()
}

func findingLine(f checks.Finding) string {
	text := f.Severity + " finding"
	if f.File != "" {
		text += fmt.Sprintf(" at %s:%d", f.File, f.Line)
	}
	if f.By != "" {
		text += ", reported by " + f.By
		if !f.Trusted {
			text += " (not in .trace-keys)"
		}
	}
	if f.Disputed {
		text += "; somebody closed it without knowing the last report"
	}
	return text
}

// noted lists the check results of others and what reviewers decided.
func (r *verifyReport) noted() []string {
	var out []string
	on := func(revision string, current bool) string {
		switch {
		case current:
			return "this commit"
		case revision == r.Head:
			return "this commit, but with other files"
		}
		return shortHead(revision) + ", not the last commit"
	}
	for _, c := range r.Shared.Checks {
		out = append(out, fmt.Sprintf("%s %s on %s, says %s", c.Name, c.Result, on(c.Revision, c.Current), c.By))
	}
	for _, d := range r.Shared.Decisions {
		out = append(out, fmt.Sprintf("%s %s %s", d.By, share.Verdict(d.Verdict), on(d.Revision, d.Current)))
	}
	if n := len(out) - maxVerifyRows; n > 0 {
		out = append(out[:maxVerifyRows], fmt.Sprintf("and %d more", n))
	}
	return out
}

// brokenRules are the violations to show people. The code without a passing
// test is listed with its tests, so each such rule takes one line here.
func (r *verifyReport) brokenRules() []policy.Violation {
	var out []policy.Violation
	untested := map[int]int{} // places by policy line
	for _, v := range r.Policy.Violations {
		if kind, _, _ := strings.Cut(v.Rule, " "); kind == policy.RequireRelevantTests && r.Tests != nil {
			if untested[v.PolicyLine]++; untested[v.PolicyLine] > 1 {
				continue
			}
			v = policy.Violation{Rule: v.Rule, PolicyLine: v.PolicyLine}
		}
		out = append(out, v)
	}
	for i := range out {
		if n := untested[out[i].PolicyLine]; n > 0 {
			out[i].Message = count(n, "changed place") + " without a passing test, see above"
		}
	}
	return out
}

func (r *verifyReport) testsText(b *strings.Builder) {
	if r.TestsProblem != "" {
		fmt.Fprintf(b, "Tests of the changed code: not known (%s)\n", r.TestsProblem)
	}
	if r.Tests == nil {
		return
	}
	fmt.Fprintf(b, "Tests of the changed code: %s\n", testCounts(r.Tests))
	rows, more := testRows(r.Tests)
	for _, c := range rows {
		fmt.Fprintf(b, "  %-12s %s %s: %s\n", c.State.Words(), codePlace(c), c.Title(), c.Reason)
		if why := whyTest(c); why != "" {
			fmt.Fprintf(b, "  %-12s   %s\n", "", why)
		}
	}
	if more > 0 {
		fmt.Fprintf(b, "  and %d more (see --json)\n", more)
	}
	if names := editedWithoutResult(r.Tests); names != "" {
		fmt.Fprintf(b, "  edited, without a result here: %s\n", names)
	}
	if names := unreadCode(r.Tests); names != "" {
		fmt.Fprintf(b, "  not read by Trace Graph: %s\n", names)
	}
	for _, line := range runLines(r.Tests) {
		fmt.Fprintf(b, "  %s\n", line)
	}
	fmt.Fprintf(b, "  %s\n", ranOnly)
}

func (r *verifyReport) testsMarkdown(b *strings.Builder) {
	md := review.MarkdownInline
	if r.TestsProblem != "" {
		fmt.Fprintf(b, "**Tests of the changed code:** not known (%s)\n\n", md(r.TestsProblem))
	}
	if r.Tests == nil {
		return
	}
	fmt.Fprintf(b, "**Tests of the changed code:** %s\n\n", testCounts(r.Tests))
	rows, more := testRows(r.Tests)
	if len(rows) > 0 {
		b.WriteString("| Changed code | Result | Evidence | Why this test |\n|---|---|---|---|\n")
		for _, c := range rows {
			fmt.Fprintf(b, "| %s<br>%s | %s | %s | %s |\n", md(c.Title()), md(codePlace(c)), c.State.Words(), md(c.Reason), md(whyTest(c)))
		}
		b.WriteString("\n")
	}
	var lines []string
	if more > 0 {
		lines = append(lines, fmt.Sprintf("%d more places are not shown", more))
	}
	if names := editedWithoutResult(r.Tests); names != "" {
		lines = append(lines, "edited, without a result here: "+names)
	}
	if names := unreadCode(r.Tests); names != "" {
		lines = append(lines, "not read by Trace Graph: "+names)
	}
	for _, line := range append(lines, runLines(r.Tests)...) {
		fmt.Fprintf(b, "- %s\n", md(line))
	}
	fmt.Fprintf(b, "\n%s\n\n", ranOnly)
}

func (r *verifyReport) markdown() string {
	md := review.MarkdownInline
	var b strings.Builder
	fmt.Fprintf(&b, "### Trace: %s · head `%s`\n\n", r.headline(), shortHead(r.Head))
	if len(r.NextActions) > 0 {
		b.WriteString("**Next**\n\n")
		for i, a := range r.NextActions {
			fmt.Fprintf(&b, "%d. %s\n", i+1, md(a))
		}
		b.WriteString("\n")
	}
	if len(r.Checks) > 0 {
		b.WriteString("| Required check | State | Evidence |\n|---|---|---|\n")
		for _, c := range r.Checks {
			reason := md(c.Reason + mergeNote(c))
			if c.Run != nil && c.Run.URL != "" {
				reason = "[" + reason + "](" + c.Run.URL + ")"
			}
			fmt.Fprintf(&b, "| %s | %s | %s |\n", md(c.Name), c.State, reason)
		}
		b.WriteString("\n")
	}
	if len(r.OtherChecks) > 0 {
		names := make([]string, 0, len(r.OtherChecks))
		for _, c := range r.OtherChecks[:min(len(r.OtherChecks), maxVerifyRows)] {
			names = append(names, md(c.Name)+" "+string(c.State))
		}
		if n := len(r.OtherChecks) - len(names); n > 0 {
			names = append(names, fmt.Sprintf("%d more", n))
		}
		fmt.Fprintf(&b, "Other checks, which do not prove a required one passed: %s.\n\n", strings.Join(names, ", "))
	}
	r.testsMarkdown(&b)
	fmt.Fprintf(&b, "**Approval:** %s\n\n", md(r.approvalLine()))
	if r.Policy != nil {
		fmt.Fprintf(&b, "**Policy:** %s\n\n", r.PolicyStatus)
		broken := r.brokenRules()
		for _, v := range broken[:min(len(broken), maxVerifyRows)] {
			where := ""
			if v.Path != "" {
				where = fmt.Sprintf(" at %s:%d", v.Path, v.StartLine)
			}
			fmt.Fprintf(&b, "- %s\n", md(v.Rule+where+": "+v.Message))
		}
		if n := len(broken) - maxVerifyRows; n > 0 {
			fmt.Fprintf(&b, "- and %d more\n", n)
		}
		if len(broken) > 0 {
			b.WriteString("\n")
		}
	}
	open := len(r.Threads.Unresolved) + len(r.Findings)
	if open > 0 {
		b.WriteString("**Open findings:**\n\n")
		shown := 0
		for _, t := range r.Threads.Unresolved {
			if shown++; shown > maxVerifyRows {
				break
			}
			outdated := ""
			if t.Outdated {
				outdated = " (on an older version of the line)"
			}
			fmt.Fprintf(&b, "- conversation at %s%s\n", md(fmt.Sprintf("%s:%d", t.Path, t.Line)), outdated)
		}
		for _, f := range r.Findings {
			if shown++; shown > maxVerifyRows {
				break
			}
			fmt.Fprintf(&b, "- %s\n", md(findingLine(f)))
		}
		if open > maxVerifyRows {
			fmt.Fprintf(&b, "- and %d more\n", open-maxVerifyRows)
		}
		b.WriteString("\n")
	}
	if said := r.noted(); len(said) > 0 {
		b.WriteString("**Noted with `trace evidence`**, which proves nothing by itself:\n\n")
		for _, line := range said {
			fmt.Fprintf(&b, "- %s\n", md(line))
		}
		b.WriteString("\n")
	}
	fmt.Fprintf(&b, "**Changed lines:** %d (AI %d, human %d, unknown %d)\n\n", r.Lines.Total, r.Lines.AI, r.Lines.Human, r.Lines.Unknown)
	if rows, more := r.rows(); len(rows) > 0 {
		b.WriteString("<details><summary>Who wrote them</summary>\n\n| Lines | Written by | Evidence | Turn |\n|---|---|---|---|\n")
		for _, a := range rows {
			turn := ""
			if a.TurnID != "" {
				turn = "`" + md(a.TurnID) + "`"
			}
			fmt.Fprintf(&b, "| %s | %s | %s | %s |\n", md(a.lines()), md(a.who()), a.proof(), turn)
		}
		if more > 0 {
			fmt.Fprintf(&b, "\n%d more ranges are not shown.\n", more)
		}
		fmt.Fprintf(&b, "\nTo see why a line is there, with its change, callers and tests, run this in a clone. The address of a line on GitHub works too.\n\n```\ntrace explain %s --rev %s --fetch\n```\n",
			explain.Argument(rows[0].Path, rows[0].StartLine), r.Head)
		b.WriteString("\n</details>\n\n")
	}
	for _, n := range r.Notes {
		fmt.Fprintf(&b, "> %s\n\n", md(n))
	}
	if r.PolicyStatus == "none" {
		fmt.Fprintf(&b, "> The base has no %s, so no rule was checked.\n\n", policy.File)
	}
	return b.String()
}
