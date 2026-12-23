package share

import (
	"cmp"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/UseTrace-SI/trace-cli/internal/evidence"
	"github.com/UseTrace-SI/trace-cli/internal/notesig"
	"github.com/UseTrace-SI/trace-cli/internal/textutil"
)

func date(ms int64) string { return time.UnixMilli(ms).Format("2006-01-02 15:04") }

func short(sha string) string { return sha[:min(8, len(sha))] }

func plural(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", n, noun)
}

// Change names a range of commits.
func Change(base, head string) string {
	if base == "" {
		return "commit " + short(head)
	}
	return short(base) + ".." + short(head)
}

// MarshalJSON gives the statements as they are sent. In a preview without a
// key they have no signature yet.
func (b *Bundle) MarshalJSON() ([]byte, error) {
	lines := make([]json.RawMessage, len(b.Statements))
	for i, s := range b.Statements {
		lines[i] = s.Line
		if b.Unsaved && s.Key.Equal(b.Key) {
			unsigned, err := evidence.Encode(s.Statement)
			if err != nil {
				return nil, err
			}
			lines[i] = unsigned
		}
	}
	out := struct {
		Repository string            `json:"repository,omitempty"`
		KeyID      string            `json:"key_id,omitempty"`
		New        int               `json:"new"`
		Statements []json.RawMessage `json:"statements"`
		Withheld   []Withheld        `json:"withheld"`
	}{b.Repository, notesig.KeyID(b.Key), b.New, lines, b.Withheld}
	if b.Unsaved {
		out.KeyID = ""
	}
	if out.Withheld == nil {
		out.Withheld = []Withheld{}
	}
	return json.Marshal(out)
}

// Lines are the statements as one file.
func (b *Bundle) Lines() []byte {
	var out []byte
	for _, s := range b.Statements {
		out = append(append(out, s.Line...), '\n')
	}
	return out
}

// Text lists what the bundle holds and what stays here.
func (b *Bundle) Text() string {
	var p strings.Builder
	for _, s := range b.Statements {
		whose := ""
		if !s.Key.Equal(b.Key) {
			whose = "; from " + notesig.KeyID(s.Key)
		}
		fmt.Fprintf(&p, "  %-11s%s%s\n", s.Kind, describe(s.Statement), whose)
	}
	if len(b.Withheld) > 0 {
		fmt.Fprintf(&p, "\nStays here:\n")
		for _, w := range b.Withheld {
			fmt.Fprintf(&p, "  %s: %s\n", textutil.Printable(w.What), textutil.Printable(w.Reason))
		}
	}
	return p.String()
}

// describe says in one line what a statement holds, all of it.
func describe(s evidence.Statement) string {
	var text string
	switch {
	case s.Finding != nil:
		f := s.Finding
		text = fmt.Sprintf("%s/%s: %s, %s", f.Trail, f.ID, f.Status, f.Severity)
		if f.File != "" {
			text += fmt.Sprintf(", %s:%d", f.File, f.Line)
		}
		text += quoted(f.Title)
		if f.Reviewer != "" {
			text += ", found by " + f.Reviewer
		}
		if f.Rule != "" {
			text += ", rule " + f.Rule
		}
		if s.Revision != "" {
			text += ", review of " + short(s.Revision)
		}
		if f.ClosedRevision != "" {
			text += ", closed at " + short(f.ClosedRevision)
		}
		if f.Reason != "" {
			text += ", because" + strings.TrimPrefix(quoted(f.Reason), ",")
		}
	case s.Check != nil:
		c := s.Check
		text = fmt.Sprintf("%s %s on %s, exit %d, %d ms", c.Name, c.Result, short(s.Revision), c.ExitCode, c.DurationMS)
		if !exact(c.InputState) {
			text += ", with other files than the commit's (" + c.InputState + ")"
		}
		if t := c.Tests; t != nil {
			text += fmt.Sprintf(", tests: %d passed, %d failed, %d skipped", t.Passed, t.Failed, t.Skipped)
		}
		if len(c.FailedTests) > 0 {
			text += ", failed: " + strings.Join(c.FailedTests, "; ")
		}
	case s.Decision != nil:
		text = Verdict(s.Decision.Verdict) + " " + short(s.Revision) + quoted(s.Decision.Reason)
	case s.Authorship != nil:
		text = Change(s.Authorship.Base, s.Revision) + ": " + counted(*s.Authorship)
		if n := len(s.Authorship.Turns); n > 0 {
			text += ", in " + plural(n, "turn") + " named by ID"
		}
	case s.Rewrite != nil:
		text = fmt.Sprintf("%s became %s (%s)", short(s.Rewrite.Was), short(s.Revision), s.Rewrite.How)
	case s.Withdrawal != nil:
		text = "takes back " + plural(len(s.Withdrawal.IDs), "statement")
	}
	if len(s.Withheld) > 0 {
		text += "; without " + strings.Join(s.Withheld, ", ")
	}
	if s.Audience == evidence.ForRecipients {
		text += "; for its recipients only"
	}
	if s.ExpiresAt > 0 {
		text += "; until " + date(s.ExpiresAt)
	}
	return strings.ReplaceAll(textutil.Printable(text), "\n", " ")
}

func quoted(s string) string {
	if s == "" {
		return ""
	}
	return ", \"" + line(s) + `"`
}

// line puts text on one line.
func line(s string) string { return strings.Join(strings.Fields(s), " ") }

// Verdict puts what a reviewer decided in words that a commit can follow.
func Verdict(v string) string {
	if v == "approved" {
		return "approved"
	}
	return "asked for changes to"
}

func counted(a evidence.AuthorshipSummary) string {
	ai := fmt.Sprintf("%d by AI", a.AI)
	if len(a.Agents) > 0 {
		var agents []string
		names := slices.SortedFunc(maps.Keys(a.Agents), func(x, y string) int { return cmp.Or(a.Agents[y]-a.Agents[x], strings.Compare(x, y)) })
		for _, name := range names {
			agents = append(agents, fmt.Sprintf("%s %d", name, a.Agents[name]))
		}
		ai += " (" + strings.Join(agents, ", ") + ")"
	}
	text := fmt.Sprintf("%s: %s, %d by people, %d unknown", plural(a.Lines, "added line"), ai, a.Human, a.Unknown)
	if a.Inferred > 0 {
		text += fmt.Sprintf("; %d inferred, not exact", a.Inferred)
	}
	return text
}

// Text is the view for people.
func (v *View) Text() string {
	var p strings.Builder
	if v.All {
		p.WriteString("Everything that is known\n")
	} else {
		fmt.Fprintf(&p, "What is known about %s\n", Change(v.Base, v.Head))
	}
	section := func(title string, n int) {
		if n > 0 {
			fmt.Fprintf(&p, "\n%s\n", title)
		}
	}
	on := func(revision string, current bool) string {
		switch {
		case current:
			return "this commit"
		case revision == "":
			return "changes that were not committed"
		case revision == v.Head:
			return "this commit"
		}
		return short(revision) + ", not the last commit"
	}
	section("Findings", len(v.Findings))
	for _, f := range v.Findings {
		place := ""
		if f.File != "" {
			place = fmt.Sprintf("  %s:%d", f.File, f.Line)
		}
		fmt.Fprintf(&p, "  %-10s %-9s%s  %s\n", f.Status, f.Severity, place, cmp.Or(line(f.Title), "(title not shared)"))
		fmt.Fprintf(&p, "    %s %s\n", f.Trail, f.ID)
		f.writeHistory(&p, "    ")
	}
	section("Checks", len(v.Checks))
	for _, c := range v.Checks {
		fmt.Fprintf(&p, "  %-10s %s on %s, %s, %s", c.Result, c.Name, on(c.Revision, c.Current), ranBy(c.By), date(c.At))
		if !exact(c.InputState) {
			fmt.Fprintf(&p, ", with other files than the commit's (%s)", c.InputState)
		}
		if t := c.Tests; t != nil {
			fmt.Fprintf(&p, ": %d passed, %d failed, %d skipped", t.Passed, t.Failed, t.Skipped)
		}
		p.WriteString("\n")
		for _, name := range c.FailedTests {
			fmt.Fprintf(&p, "    failed: %s\n", name)
		}
	}
	section("Decisions", len(v.Decisions))
	for _, d := range v.Decisions {
		fmt.Fprintf(&p, "  %s %s %s, %s%s\n", d.By.String(), Verdict(d.Verdict), on(d.Revision, d.Current), date(d.At), quoted(d.Reason))
	}
	section("Who wrote it", len(v.Authorship))
	for _, a := range v.Authorship {
		fmt.Fprintf(&p, "  %s on %s, says %s", counted(a.AuthorshipSummary), on(a.Revision, a.Current), a.By.String())
		if a.Partly {
			p.WriteString("; without files that a rule keeps back")
		}
		p.WriteString("\n")
	}
	if len(v.Findings)+len(v.Checks)+len(v.Decisions)+len(v.Authorship) == 0 {
		p.WriteString("\nNothing yet. `trace evidence fetch` gets what others shared.\n")
	}
	if len(v.Unread) > 0 {
		p.WriteString("\n")
		for _, line := range v.LeftOut() {
			fmt.Fprintf(&p, "%s\n", line)
		}
	}
	return p.String()
}

// LeftOut says how many statements were not taken, and why.
func (v *View) LeftOut() []string {
	var out []string
	for _, reason := range slices.Sorted(maps.Keys(v.Unread)) {
		out = append(out, plural(v.Unread[reason], "shared statement")+" left out: "+reason)
	}
	return out
}

// HistoryText lists what was said about the finding, oldest first.
func (f Finding) HistoryText(indent string) string {
	var p strings.Builder
	f.writeHistory(&p, indent)
	return p.String()
}

func (f Finding) writeHistory(p *strings.Builder, indent string) {
	for _, h := range f.History {
		fmt.Fprintf(p, "%s%s  %s\n", indent, date(h.At), h.text(f.Reviewer))
	}
	if f.Disputed {
		fmt.Fprintf(p, "%sIt stays open: whoever closed it did not know the last report. Look again, then close it.\n", indent)
	}
}

func (h Version) text(reviewer string) string {
	var text string
	if h.Status == "open" {
		text = "reported by " + h.By.String()
		if reviewer != "" {
			text += " from a review by " + reviewer
		}
		if h.Revision != "" {
			text += " of " + short(h.Revision)
		}
	} else {
		text = h.Status + " by " + h.By.String()
		if h.Revision != "" {
			text += " at " + short(h.Revision)
		}
	}
	text += quoted(h.Reason)
	if !h.Counts {
		text += "; this does not count, because .trace-keys does not list the key"
	}
	return text
}

func ranBy(b By) string {
	if b.You {
		return "run here"
	}
	return "says " + b.String()
}

func (b By) String() string {
	switch {
	case b.You:
		return "you"
	case b.Trusted:
		return b.Name
	}
	return b.Name + " (not in .trace-keys)"
}
