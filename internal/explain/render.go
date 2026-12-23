package explain

import (
	"cmp"
	"fmt"
	"strings"
	"time"

	"github.com/UseTrace-SI/trace-cli/internal/attribution"
	"github.com/UseTrace-SI/trace-cli/internal/companions"
	"github.com/UseTrace-SI/trace-cli/internal/report"
	"github.com/UseTrace-SI/trace-cli/internal/textutil"
)

const shownTests = 3

// page collects rows with their labels in one column.
type page struct{ strings.Builder }

const labelWidth = 13

func (p *page) row(label, format string, args ...any) {
	fmt.Fprintf(p, "%-*s%s\n", labelWidth, label, fmt.Sprintf(format, args...))
}

func (p *page) more(format string, args ...any) { p.row("", format, args...) }

// section starts a part of its own, after one empty line.
func (p *page) section(format string, args ...any) {
	if !strings.HasSuffix(p.String(), "\n\n") {
		p.WriteString("\n")
	}
	fmt.Fprintf(p, format+"\n", args...)
}

// Text is the answer for people. Names, subjects and code can come from
// somebody else, so control characters are taken out.
func (a *Answer) Text() string {
	var p page
	fmt.Fprintf(&p, "%s:%d%s\n    %s\n\n", a.File, a.Line, a.version(), strings.TrimSpace(a.Code))
	a.place(&p)
	a.author(&p)
	if c := a.Commit; c != nil {
		p.row("Commit", "%s %q, made by %s, %s", short(c.SHA), c.Subject, cmp.Or(c.Author, "an unnamed author"), date(c.Time))
		if len(c.Rewrites) > 0 {
			chain := short(c.Rewrites[0].From)
			for _, r := range c.Rewrites {
				chain += " -> " + short(r.To) + " (" + r.Kind + ")"
			}
			p.more("rewritten %s", chain)
		}
	}
	a.edit(&p)
	a.work(&p)
	a.proof(&p)
	a.undo(&p)
	a.talk(&p)
	if len(a.Missing) > 0 {
		p.section("Not known")
		for _, m := range a.Missing {
			fmt.Fprintf(&p, "  %s: %s\n", m.What, m.Why)
			if m.Next != "" {
				fmt.Fprintf(&p, "    %s\n", m.Next)
			}
		}
	}
	return textutil.Printable(p.String())
}

func (a *Answer) version() string {
	switch {
	case a.Checkout.Revision != "":
		return " in commit " + short(a.Checkout.Revision)
	case a.Checkout.Uncommitted:
		return " as it is now, with changes that are not committed"
	}
	return " as it is now"
}

func (a *Answer) place(p *page) {
	c := a.Checkout
	at := cmp.Or(c.Branch, "no branch")
	if c.Head != "" {
		at += " at " + short(c.Head)
	}
	if c.Repository != "" {
		at += ", " + c.Repository
	}
	p.row("Checkout", "%s (%s)", c.Folder, at)
	for _, note := range a.Notes {
		p.more("%s", note)
	}
}

func (a *Answer) author(p *page) {
	o := a.Origin
	who := o.Agent
	switch o.Author {
	case report.Human:
		who = "a person"
	case report.Unknown:
		who = "not known"
	}
	if o.Model != "" {
		who += " (" + o.Model + ")"
	}
	if o.Step > 0 {
		who += fmt.Sprintf(", step %d", o.Step)
	}
	if o.Time > 0 {
		who += ", " + date(o.Time)
	}
	p.row("Written by", "%s", who)
	how := o.Reason
	if o.Match != "" {
		how = o.Match + ": " + how
	}
	if o.Reformed {
		how += "; only its format changed since"
	}
	if how != "" {
		p.more("%s", how)
	}
	for i, c := range o.Candidates {
		label := cmp.Or(c.Agent, "an agent turn")
		if c.Step > 0 {
			label += fmt.Sprintf(" step %d", c.Step)
		}
		lead := "it could be"
		if i > 0 {
			lead = "or"
		}
		p.more("%s %s, %s", lead, label, attribution.TurnURL(c.TurnID))
	}
	if o.Path != "" {
		p.more("written in %s, renamed since", o.Path)
	}
	if o.Intent != "" {
		p.row("Asked to", "%s", o.Intent)
	}
	if o.TurnID != "" {
		p.row("Turn", "%s", attribution.TurnURL(o.TurnID))
	}
	if o.Session != "" {
		p.row("Session", "%s", o.Session)
	}
}

func (a *Answer) edit(p *page) {
	c := a.Change
	if c == nil {
		return
	}
	by := map[string]string{"turn": "of this turn", "commit": "of the commit", "uncommitted": "since the last commit"}[c.By]
	p.section("The change %s, at %s:%d", by, c.File, c.StartLine)
	for _, line := range c.Removed {
		fmt.Fprintf(p, "  - %s\n", line)
	}
	for _, line := range c.Added {
		fmt.Fprintf(p, "  + %s\n", line)
	}
	if c.Omitted > 0 {
		fmt.Fprintf(p, "  and %s\n", plural(c.Omitted, "more line"))
	}
	p.WriteString("\n")
}

func (a *Answer) work(p *page) {
	if len(a.Files) > 0 {
		names := strings.Join(a.Files, ", ")
		if more := a.FileCount - len(a.Files); more > 0 {
			names += fmt.Sprintf(" and %d more", more)
		}
		p.row("Also changed", "%s", names)
	}
	if len(a.Tools) > 0 {
		var used []string
		for _, t := range a.Tools {
			s := fmt.Sprintf("%s %d", t.Name, t.Calls)
			if t.OnFile > 0 {
				s += fmt.Sprintf(" (%d on this file)", t.OnFile)
			}
			used = append(used, s)
		}
		p.row("Tools", "%s", strings.Join(used, ", "))
	}
}

// proof is what is known about the code as it is, whoever wrote it.
func (a *Answer) proof(p *page) {
	if u := a.Use; u != nil {
		used := "nothing was found that uses it"
		if len(u.Callers) > 0 {
			c := u.Callers[0]
			used = fmt.Sprintf("used by %s (%s:%d)", c.Name, c.File, c.Line)
			if more := u.CallerCount - 1; more > 0 {
				used += fmt.Sprintf(" and %d more", more)
			}
		}
		p.row("Code", "%s (%s:%d), %s", u.Title(), u.File, u.Line, used)
		p.row("Tests", "%s: %s", u.State.Words(), u.Reason)
		for _, t := range u.Tests[:min(len(u.Tests), shownTests)] {
			p.more("%s (%s:%d) %s; %s", t.Name, t.File, t.Line, t.How, companions.Certainty(t.Evidence))
		}
		if more := u.TestCount - min(len(u.Tests), shownTests); more > 0 {
			p.more("and %s", plural(more, "more test"))
		}
	}
	label := "Checks"
	for _, c := range a.Checks {
		p.row(label, "%s: %s", c.Name, c.Reason)
		label = ""
	}
	label = "Findings"
	for _, f := range a.Findings {
		p.row(label, "%s, open, at line %d: trace trail finding show %s %s", f.Severity, f.Line, f.TrailID, f.ID)
		label = ""
	}
}

func (a *Answer) undo(p *page) {
	if len(a.Recovery) == 0 {
		return
	}
	p.section("To take it back")
	for _, r := range a.Recovery {
		lead := ""
		if r.State == "blocked" {
			lead = "not possible now: "
		}
		fmt.Fprintf(p, "  %s\n    %s%s\n", r.Command, lead, r.Detail)
	}
}

func (a *Answer) talk(p *page) {
	c := a.Conversation
	switch {
	case len(c.Items) > 0:
		p.section("The conversation of this turn")
		for _, m := range c.Items {
			fmt.Fprintf(p, "  [%s] %s\n", m.Role, strings.ReplaceAll(m.Text, "\n", "\n  "))
		}
		if more := c.Messages - len(c.Items); more > 0 {
			fmt.Fprintf(p, "  and %s: %s\n", plural(more, "more message"), c.Command)
		}
	case c.State == "here":
		p.section("The conversation (%s) is not shown. Add --conversation to read it.", plural(c.Messages, "message"))
	}
	if c.URL != "" {
		p.section("On the dashboard, for those who may read this history:\n  %s", c.URL)
	}
}

func date(ms int64) string { return time.UnixMilli(ms).Format("2006-01-02 15:04") }
