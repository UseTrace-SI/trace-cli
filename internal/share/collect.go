// Package share gathers the evidence about a change that others may see. It
// decides what goes out and what stays here; package evidence holds the
// format, and package gitx carries it.
package share

import (
	"cmp"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/UseTrace-SI/trace-cli/internal/checks"
	"github.com/UseTrace-SI/trace-cli/internal/evidence"
	"github.com/UseTrace-SI/trace-cli/internal/explain"
	"github.com/UseTrace-SI/trace-cli/internal/export"
	"github.com/UseTrace-SI/trace-cli/internal/gitx"
	"github.com/UseTrace-SI/trace-cli/internal/notesig"
	"github.com/UseTrace-SI/trace-cli/internal/policy"
	"github.com/UseTrace-SI/trace-cli/internal/report"
	"github.com/UseTrace-SI/trace-cli/internal/testreport"
	"github.com/UseTrace-SI/trace-cli/internal/textutil"
)

// Options say what to share about a change.
type Options struct {
	// Base and Head bound the change. Base is empty for a first commit.
	Base, Head string
	// Audience is evidence.ForRepository or evidence.ForRecipients.
	Audience string
	// ExpiresAt is when the receivers drop it, in Unix milliseconds, or 0.
	ExpiresAt int64
	// WithoutText leaves out what people and agents wrote: titles, reasons and
	// the names of tests.
	WithoutText bool
	// Again shares anew, as the options say, what was shared before with
	// others. Without it, that stays as it is.
	Again bool
	// Preview makes no signing key.
	Preview bool
}

// Bundle is exactly what is shared, and what is not.
type Bundle struct {
	Repository string
	Statements []evidence.Signed
	// New counts the statements that were not shared before.
	New int
	// Withheld is what stays here although it concerns the change.
	Withheld []Withheld
	// Key signs the statements of this computer. Unsaved is set in a preview
	// on a computer that has none yet.
	Key     ed25519.PublicKey
	Unsaved bool
}

// Withheld names something that is not shared and says why.
type Withheld struct {
	What   string `json:"what"`
	Reason string `json:"reason"`
}

// Collect gathers the evidence about a change.
func Collect(ctx context.Context, src *explain.Source, o Options) (*Bundle, error) {
	c := collector{ctx: ctx, src: src, o: o, b: &Bundle{}, reader: src.Evidence(),
		shared: map[string]evidence.Signed{}, takenBack: map[string]bool{}, needs: map[string]bool{}, have: map[string]bool{}}
	for _, step := range []func() error{c.prepare, c.findings, c.checks, c.authorship, c.rest, c.rewrites} {
		if err := step(); err != nil {
			return nil, err
		}
	}
	slices.SortStableFunc(c.b.Statements, func(a, b evidence.Signed) int {
		return cmp.Or(cmp.Compare(rank(a.Kind), rank(b.Kind)), cmp.Compare(a.At, b.At), strings.Compare(a.ID, b.ID))
	})
	return c.b, nil
}

// rank orders the kinds as people read them.
func rank(kind string) int {
	return slices.Index([]string{evidence.Finding, evidence.Check, evidence.Decision, evidence.Authorship, evidence.Rewrite, evidence.Withdrawal}, kind)
}

type collector struct {
	ctx    context.Context
	src    *explain.Source
	o      Options
	b      *Bundle
	reader evidence.Reader
	key    ed25519.PrivateKey
	change *checks.Change
	// paths are the files that the change touches, and files the lines it
	// added.
	paths []string
	files []export.FileLines
	// partly is set when the change has more files than were read.
	partly bool
	// withhold gives the reason why evidence about a file stays here, or "".
	withhold func(file string) string
	log      []evidence.Entry
	// shared are this computer's statements that others have already, by ID.
	shared    map[string]evidence.Signed
	takenBack map[string]bool
	// needs are the commits that the statements name, and have the statements
	// that are in the bundle, by signer and ID.
	needs, have map[string]bool
}

func (c *collector) prepare() (err error) {
	root := c.src.Root
	if err := c.loadKey(); err != nil {
		return err
	}
	silence, err := policy.Sharing(c.ctx, root)
	if err != nil {
		return fmt.Errorf("reading what may not be shared: %w", err)
	}
	c.withhold = silence.Reason
	if c.b.Repository, err = Repository(c.ctx, root); err != nil {
		return err
	}
	if c.change, err = checks.NewChange(c.ctx, c.reader, root, c.o.Base, c.o.Head); err != nil {
		return err
	}
	if c.o.Base != "" {
		if c.paths, err = gitx.DiffPaths(c.ctx, root, c.o.Base, c.o.Head); err != nil {
			return err
		}
		if c.files, c.partly, err = export.RangeLines(root, c.o.Base, c.o.Head, maxFiles); err != nil {
			return err
		}
	}
	if c.log, err = c.reader.List(c.ctx, "", ""); err != nil {
		return err
	}
	for _, e := range c.log {
		if e.Own && e.Withdrawal != nil {
			for _, id := range e.Withdrawal.IDs {
				c.takenBack[id] = true
			}
		}
	}
	return c.loadShared()
}

// maxFiles bounds how many files of a change are read for its authorship.
const maxFiles = 300

func (c *collector) loadKey() error {
	key, ok, err := notesig.LoadKey()
	if err == nil && !ok {
		if c.o.Preview {
			c.b.Unsaved = true
			_, key, err = ed25519.GenerateKey(rand.Reader)
		} else {
			key, err = notesig.LoadOrCreateKey()
		}
	}
	if err != nil {
		return fmt.Errorf("loading the signing key: %w", err)
	}
	c.key = key
	c.b.Key = key.Public().(ed25519.PublicKey)
	c.reader.Key = c.b.Key
	return nil
}

// loadShared finds what others have of this computer already: in the
// repository's evidence notes and in what came back from others.
func (c *collector) loadShared() error {
	for _, e := range c.log {
		if e.Own && e.Key != nil && e.Audience == evidence.ForRepository {
			c.shared[e.ID] = e.Signed
		}
	}
	notes, err := gitx.ReadEvidence(c.ctx, c.src.Root)
	if err != nil {
		return err
	}
	for _, lines := range notes {
		for _, s := range evidence.SignedBy(c.b.Key, lines) {
			if s.Audience == evidence.ForRepository {
				c.shared[s.ID] = s
			}
		}
	}
	return nil
}

func (c *collector) stays(what, reason string) {
	w := Withheld{What: what, Reason: reason}
	if !slices.Contains(c.b.Withheld, w) {
		c.b.Withheld = append(c.b.Withheld, w)
	}
}

func (c *collector) put(s evidence.Signed) {
	if key := s.Signer() + " " + s.ID; !c.have[key] {
		c.have[key] = true
		c.b.Statements = append(c.b.Statements, s)
		if s.Revision != "" {
			c.needs[s.Revision] = true
		}
	}
}

// add shares a statement that this computer makes.
func (c *collector) add(s evidence.Statement, what string) error {
	if c.takenBack[s.ID] {
		c.stays(what, "you took it back")
		return nil
	}
	if old, ok := c.shared[s.ID]; ok && !c.o.Again && (old.ExpiresAt == 0 || old.ExpiresAt > c.reader.Now.UnixMilli()) {
		c.put(old)
		return nil
	}
	if c.o.WithoutText {
		s = withoutText(s)
	}
	s.Repository, s.Audience, s.ExpiresAt = c.b.Repository, c.o.Audience, c.o.ExpiresAt
	if s.Withdrawal != nil {
		s.ExpiresAt = 0
	}
	signed, err := evidence.Sign(s, c.key)
	if err == nil {
		// Nothing leaves that a receiver would refuse.
		_, err = evidence.Parse(signed.Line)
	}
	var problem evidence.Problem
	if errors.As(err, &problem) {
		c.stays(what, problem.Error())
		return nil
	}
	if err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	c.put(signed)
	c.b.New++
	return nil
}

// pass hands on a signed statement that arrived here.
func (c *collector) pass(e evidence.Entry, what string) {
	if e.Audience != evidence.ForRepository {
		c.stays(what, "it was given to you, not to the repository")
		return
	}
	c.put(e.Signed)
}

func withoutText(s evidence.Statement) evidence.Statement {
	hide := func(name string, value *string) {
		if *value != "" {
			*value = ""
			s.Withheld = append(s.Withheld, name)
		}
	}
	switch {
	case s.Finding != nil:
		f := *s.Finding
		hide("title", &f.Title)
		hide("reason", &f.Reason)
		s.Finding = &f
	case s.Decision != nil:
		d := *s.Decision
		hide("reason", &d.Reason)
		s.Decision = &d
	case s.Check != nil && len(s.Check.FailedTests) > 0:
		run := *s.Check
		run.FailedTests = nil
		s.Check, s.Withheld = &run, append(s.Withheld, "failed_tests")
	}
	return s
}

func (c *collector) findings() error {
	states, err := c.change.Findings(c.ctx, c.reader, c.paths)
	if err != nil {
		return err
	}
	for _, s := range states {
		if !concerns(c.change, c.paths, s) {
			continue
		}
		what := "finding " + evidence.Subject(s.Trail, s.ID)
		reason := ""
		for _, v := range s.History {
			reason = cmp.Or(reason, c.withhold(v.Finding.File))
			if !v.Own && v.Audience != evidence.ForRepository && c.o.Audience == evidence.ForRepository {
				// What this computer said about it tells what it is.
				reason = cmp.Or(reason, "it was given to you, not to the repository")
			}
		}
		if reason != "" {
			c.stays(what, reason) // all of it, or it would look different than it is
			continue
		}
		for _, v := range s.History {
			if v.Key != nil {
				c.pass(v, what)
				continue
			}
			f := *v.Finding
			f.Title, f.Reason = c.clean(f.Title), c.clean(f.Reason)
			f.Rule, f.Reviewer = c.clean(f.Rule), c.clean(f.Reviewer)
			v.Finding = &f
			if err := c.add(v.Statement, what); err != nil {
				return err
			}
		}
	}
	return nil
}

// concerns reports whether a finding was reported or closed in the change. A
// review of changes that nobody had committed names no commit; then the file
// decides.
func concerns(change *checks.Change, paths []string, s evidence.State) bool {
	for _, v := range s.History {
		if change.Has(v.Revision) || change.Has(v.Finding.ClosedRevision) {
			return true
		}
	}
	return s.Shown.Revision == "" && slices.Contains(paths, s.Shown.Finding.File)
}

func (c *collector) checks() error {
	evals, err := checks.List(c.ctx, c.src.Engine.DB, "")
	if err != nil {
		return err
	}
	for _, ev := range evals {
		what := "check " + ev.Name
		if ev.Head == "" {
			c.stays(what, "it ran without a commit")
			continue
		}
		if !c.change.Has(ev.Head) {
			continue
		}
		run := evidence.CheckRun{Name: c.clean(ev.Name), Result: "failed", ExitCode: ev.ExitCode, InputState: ev.InputState, DurationMS: ev.DurationMS}
		if ev.Status == "pass" {
			run.Result = "passed"
		}
		if ev.Results != "" {
			if err := c.tests(&run, ev.Results, what); err != nil {
				return err
			}
		}
		if err := c.add(evidence.Statement{Kind: evidence.Check, ID: ev.ID, Revision: ev.Head, At: ev.CreatedAt, Check: &run}, what); err != nil {
			return err
		}
	}
	return nil
}

// maxFailedTests is how many failed tests a statement names.
const maxFailedTests = 50

func (c *collector) tests(run *evidence.CheckRun, results, what string) error {
	reports, err := testreport.Unpack(results)
	if err != nil {
		c.stays("the tests of "+what, "they cannot be read")
		return nil
	}
	n := testreport.Count(reports)
	run.Tests = &evidence.TestCount{Passed: n.Passed, Failed: n.Failed, Skipped: n.Skipped}
	hidden, more := 0, 0
	for _, whole := range []bool{false, true} {
		if whole && len(run.FailedTests) > 0 {
			break // a package fails with its tests
		}
		for _, r := range reports {
			for _, t := range r.Cases {
				if t.Status != testreport.Failed || t.Whole() != whole {
					continue
				}
				name := c.testName(t)
				switch {
				case t.InRepo && c.withhold(t.File) != "":
					hidden++
				case name == "" || slices.Contains(run.FailedTests, name):
				case len(run.FailedTests) == maxFailedTests:
					more++
				default:
					run.FailedTests = append(run.FailedTests, name)
				}
			}
		}
	}
	if hidden > 0 {
		c.stays(fmt.Sprintf("%d failed tests of %s", hidden, what), policy.File+" keeps their files back")
	}
	if more > 0 {
		c.stays(fmt.Sprintf("%d more failed tests of %s", more, what), fmt.Sprintf("a statement names at most %d", maxFailedTests))
	}
	return nil
}

// testName is what the runner called a test, without paths of this computer.
func (c *collector) testName(t testreport.Case) string {
	parts := []string{t.Suite, t.Class}
	if len(t.Titles) > 0 {
		parts = append(parts, t.Titles...)
	} else {
		parts = append(parts, t.Name)
	}
	if t.Whole() && t.InRepo {
		parts = append(parts, t.File)
	}
	parts = slices.DeleteFunc(parts, func(p string) bool { return p == "" || filepath.IsAbs(p) })
	return cut(strings.ReplaceAll(c.clean(strings.Join(slices.Compact(parts), " ")), "\n", " "), maxTestName)
}

const maxTestName = 200

// authorship counts who wrote the change. Only a computer that recorded some
// of it says so: a count made from others' notes would tell them nothing new.
func (c *collector) authorship() error {
	if c.o.Base == "" || len(c.files) == 0 {
		return nil
	}
	const what = "who wrote the lines"
	if c.partly {
		c.stays(what, fmt.Sprintf("the change has more than %d files", maxFiles))
		return nil
	}
	sum := evidence.AuthorshipSummary{Base: c.o.Base, Agents: map[string]int{}}
	turns := map[evidence.TurnLines]int{}
	recorded := false
	var withheld []string
	for _, f := range c.files {
		if reason := c.withhold(f.Path); reason != "" {
			c.stays("who wrote "+plural(len(f.Lines), "line")+" of a file", reason)
			withheld = []string{someFiles}
			continue
		}
		origins, err := c.src.Commit(c.o.Head, f.Path, f.Lines)
		if err != nil {
			return fmt.Errorf("explaining %s: %w", f.Path, err)
		}
		for _, o := range origins {
			who := explain.WhoOf(o)
			sum.Lines++
			switch who.Author {
			case report.AI:
				sum.AI++
				agent := cmp.Or(who.Agent, "unknown")
				sum.Agents[agent]++
				turns[evidence.TurnLines{Turn: who.TurnID, Agent: agent, Evidence: who.Evidence}]++
			case report.Human:
				sum.Human++
			default:
				sum.Unknown++
			}
			if who.Match == "inferred" {
				sum.Inferred++
			}
			recorded = recorded || who.Evidence == "recorded"
		}
	}
	if !recorded {
		c.stays(what, "this computer did not record it")
		return nil
	}
	for t, n := range turns {
		if t.Turn != "" {
			t.Lines = n
			sum.Turns = append(sum.Turns, t)
		}
	}
	slices.SortFunc(sum.Turns, func(a, b evidence.TurnLines) int {
		return cmp.Or(b.Lines-a.Lines, strings.Compare(a.Turn, b.Turn), strings.Compare(a.Evidence, b.Evidence))
	})
	if more := len(sum.Turns) - maxTurns; more > 0 {
		sum.Turns = sum.Turns[:maxTurns]
		c.stays(fmt.Sprintf("%d more turns", more), fmt.Sprintf("a statement names at most %d", maxTurns))
	}
	// The same count of the same change is the same statement, so sharing
	// twice adds nothing.
	at, err := export.CommitTime(c.src.Root, c.o.Head)
	if err != nil {
		return err
	}
	id, err := evidence.ContentID(evidence.Authorship, c.o.Head, sum)
	if err != nil {
		return err
	}
	return c.add(evidence.Statement{Kind: evidence.Authorship, ID: id, Revision: c.o.Head, At: max(at.UnixMilli(), 1), Withheld: withheld, Authorship: &sum}, what)
}

const maxTurns = 100

// someFiles in Withheld says that a count leaves out files of the change.
const someFiles = "some files"

// rest takes the other statements of the log that concern the change: the
// decisions made here, and what others said.
func (c *collector) rest() error {
	for _, e := range c.log {
		if e.Kind == evidence.Finding || e.Kind == evidence.Rewrite || e.Kind != evidence.Withdrawal && !c.change.Has(e.Revision) {
			continue
		}
		what := e.Kind + " " + e.ID
		if e.Key != nil {
			if !e.Own || !c.o.Again && e.Audience == evidence.ForRepository {
				c.pass(e, what)
			}
			continue
		}
		s := e.Statement
		if s.Decision != nil {
			d := *s.Decision
			d.Reason = c.clean(d.Reason)
			s.Decision = &d
		}
		if err := c.add(s, what); err != nil {
			return err
		}
	}
	return nil
}

// rewrites adds which commits Git replaced, as far as the other statements
// name a commit that is no longer in the change.
func (c *collector) rewrites() error {
	signed := map[string]evidence.Entry{}
	for _, e := range c.log {
		if e.Kind == evidence.Rewrite && e.Key != nil {
			signed[e.Rewrite.Was+e.Revision] = e
		}
	}
	for _, commit := range slices.Sorted(maps.Keys(c.needs)) {
		trail, _ := c.change.Trail(commit)
		for _, w := range trail {
			what := fmt.Sprintf("that %.8s became %.8s", w.Was, w.Now)
			if e, ok := signed[w.Was+w.Now]; ok {
				c.pass(e, what)
				continue
			}
			id, err := evidence.ContentID(evidence.Rewrite, w.Was, w.Now, w.How)
			if err != nil {
				return err
			}
			if err := c.add(evidence.Statement{Kind: evidence.Rewrite, ID: id, Revision: w.Now, At: max(w.At, 1), Rewrite: &evidence.CommitRewrite{Was: w.Was, How: w.How}}, what); err != nil {
				return err
			}
		}
	}
	return nil
}

// clean masks secrets and the paths of this computer in free text and makes
// it fit a statement.
func (c *collector) clean(s string) string {
	if s == "" {
		return s
	}
	s = c.src.Engine.Redactor.Text(textutil.Printable(s))
	home, _ := os.UserHomeDir()
	for _, dir := range []struct{ path, name string }{{c.src.Root, "."}, {home, "~"}} {
		if len(dir.path) > 1 {
			s = strings.ReplaceAll(s, dir.path, dir.name)
		}
	}
	return cut(strings.TrimSpace(s), maxText)
}

const maxText = 1000

// cut shortens s to at most limit bytes.
func cut(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	s = s[:limit-len("…")]
	for !utf8.ValidString(s) {
		s = s[:len(s)-1]
	}
	return s + "…"
}

// Repository names the repository by its main remote, or gives "" for one
// that has none.
func Repository(ctx context.Context, root string) (string, error) {
	remotes, err := gitx.Remotes(ctx, root)
	if err != nil {
		return "", err
	}
	if i := slices.IndexFunc(remotes, func(r gitx.Remote) bool { return r.Name == "origin" }); i > 0 {
		remotes[0], remotes[i] = remotes[i], remotes[0]
	}
	for _, r := range remotes {
		for _, url := range r.URLs {
			if host, name, ok := explain.RemoteRepository(url); ok {
				return host + "/" + name, nil
			}
		}
	}
	return "", nil
}

// Expiry turns a duration such as 30d or 12h into the time it ends.
func Expiry(text string, now time.Time) (int64, error) {
	if text == "" {
		return 0, nil
	}
	if digits, ok := strings.CutSuffix(text, "d"); ok {
		days, err := strconv.Atoi(digits)
		if err != nil || days < 1 || days > 3650 {
			return 0, fmt.Errorf("%q is not a number of days, such as 30d", text)
		}
		return now.AddDate(0, 0, days).UnixMilli(), nil
	}
	d, err := time.ParseDuration(text)
	if err != nil || d < time.Minute {
		return 0, fmt.Errorf("%q is not a duration such as 30d or 12h", text)
	}
	return now.Add(d).UnixMilli(), nil
}
