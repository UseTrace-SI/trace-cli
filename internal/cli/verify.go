package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/UseTrace-SI/trace-cli/internal/attribution"
	"github.com/UseTrace-SI/trace-cli/internal/export"
	"github.com/UseTrace-SI/trace-cli/internal/gitx"
	"github.com/UseTrace-SI/trace-cli/internal/interop"
	"github.com/UseTrace-SI/trace-cli/internal/notesig"
	"github.com/UseTrace-SI/trace-cli/internal/policy"
	"github.com/UseTrace-SI/trace-cli/internal/relevant"
	"github.com/UseTrace-SI/trace-cli/internal/report"
	"github.com/UseTrace-SI/trace-cli/internal/verify"
	"github.com/spf13/cobra"
)

const (
	maxVerifyFiles  = 300
	maxVerifyRanges = 500
	// maxVerifyRows bounds the authorship table people read.
	maxVerifyRows = 25
)

// Readiness is what a reviewer needs to know first.
const (
	readyToReview  = "ready"
	reviewPending  = "pending"
	reviewBlocked  = "blocked"
	reviewUnproven = "unverified"
)

// verifyReport joins what is known about a change at one commit. Each part
// is an independent fact: a signature does not say a test passed, and a
// passing test does not say who wrote the line.
type verifyReport struct {
	Version int    `json:"version"`
	Base    string `json:"base"`
	Head    string `json:"head"`
	// Readiness is ready, pending, blocked or unverified (nothing is
	// required, so nothing was proven).
	Readiness string `json:"readiness"`
	// Checks are the required ones; OtherChecks reported a result too but
	// prove nothing about a required check. State sums up the required ones.
	// Verified means that something was required and all of it passed on this
	// commit: the checks, and the tests of the changed code.
	State       verify.State   `json:"state"`
	Verified    bool           `json:"verified"`
	Checks      []verify.Check `json:"checks"`
	OtherChecks []verify.Check `json:"other_checks"`
	// PolicyStatus is passed, failed or none.
	PolicyStatus string         `json:"policy_status"`
	Policy       *policy.Result `json:"policy,omitempty"`
	// Tests says for the changed code which of its tests ran on this commit.
	// It is there when a rule or a test report asks for it, and TestsProblem
	// says why it could not be worked out.
	Tests        *relevant.Report  `json:"tests,omitempty"`
	TestsProblem string            `json:"tests_problem,omitempty"`
	Approval     verify.Approval   `json:"approval"`
	Threads      verify.Threads    `json:"threads"`
	Findings     []verifyFinding   `json:"findings"`
	Lines        report.Share      `json:"lines"`
	Authorship   []verifyLineRange `json:"authorship"`
	// Omitted counts authorship ranges left out; Truncated is set when the
	// change has more files than one report reads.
	Omitted   int  `json:"omitted_ranges"`
	Truncated bool `json:"truncated"`
	// NextActions says what to do, most important first.
	NextActions []string `json:"next_actions"`
	Notes       []string `json:"notes,omitempty"`
}

// verifyFinding is an open review finding from local trails. Its text stays
// out of the report, which can be public.
type verifyFinding struct {
	TrailID  string `json:"trail_id"`
	ID       string `json:"finding_id"`
	Severity string `json:"severity"`
	File     string `json:"file,omitempty"`
	Line     int    `json:"line,omitempty"`
}

// verifyLineRange is a run of changed lines with one author.
type verifyLineRange struct {
	Path      string `json:"path"`
	StartLine int    `json:"start_line"`
	EndLine   int    `json:"end_line"`
	// Author is ai, human or unknown.
	Author string `json:"author"`
	Agent  string `json:"agent,omitempty"`
	Model  string `json:"model,omitempty"`
	TurnID string `json:"turn_id,omitempty"`
	// Evidence is recorded (this machine's history), signed-note,
	// untrusted-note, unsigned-note, imported or none.
	Evidence string `json:"evidence"`
	// Match is exact, or inferred when the line was matched by content after
	// Git rewrote its commit or tied to the turn only by when it changed.
	Match string `json:"match,omitempty"`
	// Basis is what ties the change to its author, or why nothing does.
	Basis attribution.Evidence `json:"basis,omitempty"`
}

func verifyCommand(repoPath *string, jsonOutput *bool) *cobra.Command {
	var rev, format, githubDir, selfCheck, saveDir string
	var approved bool
	var saved savedReports
	cmd := &cobra.Command{Use: "verify", Short: "Check whether a change is proven ready to review: tests, policy, approval and authorship",
		Long: "Joins what is known about a change at its last commit: each required check's result, " + policy.File + " rules, " +
			"approval, open findings and who wrote the changed lines. A result counts only for the exact commit it ran on. " +
			"Required checks are the `require-check NAME` rules in " + policy.File + ", read from the base, so a change cannot drop its own. " +
			"Results come from `trace trail eval` on this machine, or with --github from saved GitHub responses, " +
			"as the pull request action does.\n\n" +
			"Test reports, from `trace trail eval --report` or --tests, show whether the tests that use the changed code ran on this commit. " +
			"Trace Graph finds those tests. The rule `" + policy.RequireRelevantTests + " [GLOB]` asks for a pass for each changed function. " +
			"A test that passed was run; that does not show which lines it covered.\n\n" +
			"The report holds no prompts, code or review text.\n\n" +
			"Exit status: 0 ready, 2 not ready, 1 error.",
		Args: cobra.NoArgs, SilenceUsage: true,
		RunE: func(c *cobra.Command, _ []string) error {
			if *jsonOutput {
				format = "json"
			}
			if !slices.Contains([]string{"text", "json", "markdown", "sarif"}, format) {
				return errors.New("--format must be text, json, markdown or sarif")
			}
			if err := saved.validate(); err != nil {
				return err
			}
			root, err := rootFromFlag(*repoPath)
			if err != nil {
				return err
			}
			if rev == "" {
				base, _, err := gitx.TrustedBase(root)
				if err != nil {
					return err
				}
				rev = base + "..HEAD"
			}
			r, err := buildVerifyReport(c.Context(), root, rev, githubDir, selfCheck, approved, saved, c.ErrOrStderr())
			if err != nil {
				return err
			}
			if saveDir != "" {
				if err := r.save(saveDir); err != nil {
					return fmt.Errorf("saving the report: %w", err)
				}
			}
			if format == "sarif" && r.Policy == nil {
				return fmt.Errorf("--format sarif lists broken rules, and the base has no %s", policy.File)
			}
			b, err := r.render(format)
			if err != nil {
				return err
			}
			if _, err := c.OutOrStdout().Write(b); err != nil {
				return err
			}
			if r.Readiness != readyToReview {
				c.SilenceErrors = true
				return verifyExit{}
			}
			return nil
		}}
	cmd.Flags().StringVar(&rev, "rev", "", "BASE..HEAD (default: since this branch left the main branch)")
	cmd.Flags().StringVar(&format, "format", "text", "text, json, markdown (for a pull request comment) or sarif (broken policy rules)")
	cmd.Flags().StringVar(&githubDir, "github", "", "directory of saved GitHub responses (check runs, statuses, reviews, conversations)")
	cmd.Flags().StringVar(&selfCheck, "self-check", "", "with --github, the check run ID of this job, which cannot verify itself")
	cmd.Flags().BoolVar(&approved, "approved", false, "a human approved the change outside Git, for require-review rules")
	cmd.Flags().StringArrayVar(&saved.paths, "tests", nil, "test report, or directory of them, that a CI job saved (repeatable)")
	cmd.Flags().StringVar(&saved.commit, "tests-commit", "", "commit the job had checked out when it wrote the --tests reports")
	cmd.Flags().StringVar(&saveDir, "save", "", "also write the report to this directory in every format")
	return cmd
}

func (r *verifyReport) render(format string) ([]byte, error) {
	switch format {
	case "json":
		b, err := json.Marshal(r)
		return append(b, '\n'), err
	case "sarif":
		return policy.SARIF(*r.Policy)
	case "markdown":
		return []byte(r.markdown()), nil
	}
	return []byte(r.text()), nil
}

// save writes the report as trace-verify.json, trace-report.md and, when the
// base has a policy, trace-policy.sarif.
func (r *verifyReport) save(dir string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	for format, name := range map[string]string{"json": "trace-verify.json", "markdown": "trace-report.md", "sarif": "trace-policy.sarif"} {
		file := filepath.Join(dir, name)
		if format == "sarif" && r.Policy == nil {
			// One of an earlier run says nothing about this change.
			if err := os.Remove(file); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return err
			}
			continue
		}
		b, err := r.render(format)
		if err != nil {
			return err
		}
		if err := os.WriteFile(file, b, 0o644); err != nil {
			return err
		}
	}
	return nil
}

// verifyExit makes a change that is not ready exit 2 without a message.
type verifyExit struct{}

func (verifyExit) Error() string { return "the change is not verified" }

func buildVerifyReport(ctx context.Context, root, rev, githubDir, selfCheck string, approved bool, saved savedReports, warn io.Writer) (*verifyReport, error) {
	reportRev, base, err := policyRange(root, rev)
	if err != nil {
		return nil, err
	}
	head := rangeHead(reportRev)
	r := &verifyReport{Version: 1, Base: base, Head: head, PolicyStatus: "none", Findings: []verifyFinding{}, Authorship: []verifyLineRange{},
		OtherChecks: []verify.Check{}, NextActions: []string{}, Approval: verify.Approval{State: verify.Unavailable}, Threads: verify.Threads{State: verify.Unavailable}}

	var trust notesig.Trust
	var rules []policy.Rule
	if base != "" {
		if trust, err = committedTrust(base, warn)(root); err != nil {
			return nil, err
		}
		if _, ok, err := gitx.BlobAt(root, base, policy.File); err != nil {
			return nil, err
		} else if ok {
			if rules, err = policy.Load(root, base); err != nil {
				return nil, err
			}
		}
	}
	src, err := openSource(ctx, root, trust, warn, true)
	if err != nil {
		return nil, err
	}
	defer src.Close()

	in := policy.Input{ChecksLoaded: true, Approved: approved}
	var evals []trailEval
	if githubDir != "" {
		gh, err := verify.ReadGitHub(githubDir, head, selfCheck)
		if err != nil {
			return nil, err
		}
		in.Checks, in.ChecksLoaded, in.Approved = gh.Runs, gh.ChecksRead, approved || gh.Approval.State == verify.Approved
		r.Approval, r.Threads, r.Notes = gh.Approval, gh.Threads, gh.Problems
	} else {
		if evals, err = allEvals(ctx, src); err != nil {
			return nil, err
		}
		in.Checks, in.CheckOptions = evalRuns(evals), verify.Options{CleanInput: true}
	}
	required := policy.RequiredChecks(rules)
	verdict := verify.Evaluate(required, in.Checks, head, in.CheckOptions)
	if !in.ChecksLoaded && len(required) > 0 {
		verdict = unreadable(verdict)
	}
	r.State, r.Verified, r.Checks = verdict.State, verdict.Verified, verdict.Checks
	r.OtherChecks = verify.Observed(required, in.Checks, head, in.CheckOptions)
	if err := r.addTests(ctx, src, rules, evals, saved); err != nil {
		return nil, err
	}
	in.Tests, in.TestsProblem = r.Tests, r.TestsProblem

	if len(rules) > 0 {
		res, err := runPolicy(ctx, src, rules, reportRev, "", in)
		if err != nil {
			return nil, err
		}
		r.Policy, r.PolicyStatus = &res, "passed"
		if !res.Passed {
			r.PolicyStatus = "failed"
		}
	}
	if r.Findings, err = openFindings(ctx, src, head); err != nil {
		return nil, err
	}
	if err := r.addAuthorship(src, base, head); err != nil {
		return nil, err
	}
	r.decide()
	return r, nil
}

// addTests says which tests of the changed code ran, when a rule asks for it
// or test reports tell something about this change.
func (r *verifyReport) addTests(ctx context.Context, src *attributionSource, rules []policy.Rule, evals []trailEval, saved savedReports) error {
	runs, err := evalTestRuns(evals, r.Head)
	if err != nil {
		r.TestsProblem = err.Error()
		return nil
	}
	if len(saved.paths) > 0 {
		run, missing, err := saved.run(src.root, r.Base, r.Head, src.engine.Redactor.Text)
		if errors.Is(err, errDamaged) {
			r.TestsProblem = err.Error()
			return nil
		}
		if err != nil {
			return err
		}
		if len(run.Reports) > 0 {
			runs = append(runs, run)
		}
		for _, name := range missing {
			r.Notes = append(r.Notes, "there is no test report in "+name)
		}
	}
	if !policy.Has(rules, policy.RequireRelevantTests) && !concern(src.root, r.Base, r.Head, runs) {
		return nil
	}
	r.Tests, r.TestsProblem, err = changeTests(ctx, src.root, r.Base, r.Head, runs)
	return err
}

// unreadable marks every check unverifiable: no answer is not "missing".
func unreadable(v verify.Verdict) verify.Verdict {
	v.State, v.Verified = verify.Unverifiable, false
	for i := range v.Checks {
		v.Checks[i].State = verify.Unverifiable
		v.Checks[i].Reason = "its result could not be read"
		v.Checks[i].Action = "let the job read checks (`checks: read`), then run it again"
	}
	return v
}

func allEvals(ctx context.Context, src *attributionSource) ([]trailEval, error) {
	rows, err := src.engine.DB.QueryContext(ctx, `SELECT `+trailEvalColumns+` FROM trail_evals ORDER BY created_at,id`)
	if err != nil {
		return nil, fmt.Errorf("reading evals: %w", err)
	}
	return scanTrailEvals(rows)
}

// openFindings lists the open findings of trails whose review covered head or
// one of its ancestors.
func openFindings(ctx context.Context, src *attributionSource, head string) ([]verifyFinding, error) {
	rows, err := src.engine.DB.QueryContext(ctx, `SELECT trail_id,finding_id,severity,COALESCE(file,''),COALESCE(line,0),COALESCE(review_head,'')
		FROM trail_findings WHERE status='open' ORDER BY CASE severity WHEN 'critical' THEN 0 WHEN 'high' THEN 1 WHEN 'medium' THEN 2 WHEN 'low' THEN 3 ELSE 4 END,file,line,finding_id`)
	if err != nil {
		return nil, fmt.Errorf("reading findings: %w", err)
	}
	defer rows.Close()
	out := []verifyFinding{}
	related := map[string]bool{"": false, head: true}
	for rows.Next() {
		var f verifyFinding
		var reviewed string
		if err := rows.Scan(&f.TrailID, &f.ID, &f.Severity, &f.File, &f.Line, &reviewed); err != nil {
			return nil, err
		}
		in, known := related[reviewed]
		if !known {
			in = gitx.IsAncestor(src.root, reviewed, head)
			related[reviewed] = in
		}
		if in {
			out = append(out, f)
		}
	}
	return out, rows.Err()
}

func (r *verifyReport) addAuthorship(src *attributionSource, base, head string) error {
	if base == "" {
		return nil
	}
	from, err := gitx.MergeBase(src.root, base, head)
	if err != nil {
		return err
	}
	files, truncated, err := export.RangeLines(src.root, from, head, maxVerifyFiles)
	if err != nil {
		return err
	}
	r.Truncated = truncated
	if truncated {
		r.Notes = append(r.Notes, fmt.Sprintf("the change has more than %d files; the authorship of the rest was not read", maxVerifyFiles))
	}
	for _, f := range files {
		origins, err := attribution.ExplainCommitLinesFrom(src.engine.DB, src.engine.Blobs, src.root, head, f.Path, f.Lines, src.notes)
		if err != nil {
			return fmt.Errorf("explaining %s: %w", f.Path, err)
		}
		var last *verifyLineRange
		for i, line := range f.Lines {
			next := lineRange(f.Path, line, src.origin(origins[i]))
			r.Lines.Add(next.Author, 1)
			if last != nil && last.EndLine+1 == line {
				same := next
				same.StartLine, same.EndLine = last.StartLine, last.EndLine
				if same == *last {
					last.EndLine = line
					continue
				}
			}
			if len(r.Authorship) == maxVerifyRanges {
				r.Omitted++
				last = nil
				continue
			}
			r.Authorship = append(r.Authorship, next)
			last = &r.Authorship[len(r.Authorship)-1]
		}
	}
	if src.notesOnly && src.notes == 0 {
		r.Notes = append(r.Notes, "this checkout has no Trace history or notes, so who wrote the lines is unknown")
	}
	return nil
}

func lineRange(path string, line int, o attribution.Origin) verifyLineRange {
	class, agent, model := report.Classify(o)
	out := verifyLineRange{Path: path, StartLine: line, EndLine: line, Author: class, Agent: agent, Model: model, TurnID: o.Turn(), Evidence: "none", Basis: o.Evidence}
	if o.Imported != nil {
		out.Basis = attribution.Evidence(o.Imported.Evidence)
	}
	switch h := o.Imported; {
	case class == report.Unknown:
		return out
	case h == nil:
		out.Evidence = "recorded"
	case h.Source != interop.SourceTraceNotes:
		out.Evidence = "imported"
	case h.Signature == "valid":
		out.Evidence = "signed-note"
	case h.Signature == "unknown-key":
		out.Evidence = "untrusted-note"
	default:
		out.Evidence = "unsigned-note"
	}
	out.Match = "exact"
	if report.Inferred(o) {
		out.Match = "inferred"
	}
	return out
}

// decide sets the readiness and the next actions from the separate facts.
func (r *verifyReport) decide() {
	blocked, pending := false, false
	untested := false
	add := func(format string, args ...any) { r.NextActions = append(r.NextActions, fmt.Sprintf(format, args...)) }
	for _, c := range r.Checks {
		switch c.State {
		case verify.Passed:
			continue
		case verify.Failed:
			blocked = true
		default:
			pending = true
		}
		add("%s", c.Action)
	}
	if r.Approval.State == verify.ChangesRequested {
		blocked = true
		var who []string
		for _, v := range r.Approval.Reviews {
			if v.Counts && v.State == verify.ChangesRequested {
				who = append(who, v.Reviewer)
			}
		}
		add("resolve the changes %s asked for", strings.Join(who, ", "))
	}
	reviewNeeded := false
	var testActions []string
	addTest := func(action string) {
		if action != "" && !slices.Contains(testActions, action) {
			testActions = append(testActions, action)
		}
	}
	if r.Tests != nil {
		for _, c := range r.Tests.Code {
			if c.State == relevant.Failed {
				blocked = true
				addTest(c.Action)
			}
		}
	}
	if r.Policy != nil {
		kinds := map[string]int{}
		for _, v := range r.Policy.Violations {
			kind, _, _ := strings.Cut(v.Rule, " ")
			switch kind {
			case policy.RequireCheck: // already covered by the checks
			case policy.RequireReview:
				reviewNeeded = true
			case policy.RequireRelevantTests:
				pending, untested = true, true
				addTest(v.Action)
				if r.Tests == nil {
					add("find out which tests use the changed code: %s", r.TestsProblem)
				}
			default:
				blocked = true
				kinds[kind]++
			}
		}
		for _, kind := range slices.Sorted(maps.Keys(kinds)) {
			add("fix %s of the %s rule in %s", count(kinds[kind], "violation"), kind, policy.File)
		}
	}
	if r.requiresTests() {
		r.Verified = !untested && (r.Verified || r.State == verify.Unconfigured)
	}
	for i, action := range testActions {
		if i == maxTestActions {
			add("and %s for the changed code listed below", count(len(testActions)-i, "more step"))
			break
		}
		add("%s", action)
	}
	if n := len(r.Threads.Unresolved); n > 0 {
		pending = true
		add("resolve %s", count(n, "open review conversation"))
	}
	if n := len(r.Findings); n > 0 {
		pending = true
		add("resolve or dismiss %s: `trace trail findings TRAIL --status open`", count(n, "open finding"))
	}
	switch {
	case r.Approval.State == verify.ApprovalStale:
		pending = true
		for _, v := range r.Approval.Reviews {
			if v.Counts && v.State == verify.Approved && !v.Current {
				add("ask %s to review %s; the approval was for %s", v.Reviewer, shortHead(r.Head), shortHead(v.Revision))
			}
		}
	case reviewNeeded && r.Approval.State != verify.ChangesRequested:
		pending = true
		add("ask for a review: %s requires one for AI-written lines here", policy.File)
	}
	switch {
	case blocked:
		r.Readiness = reviewBlocked
	case pending:
		r.Readiness = reviewPending
	case r.State == verify.Unconfigured && !r.requiresTests():
		r.Readiness = reviewUnproven
		add("add `require-check NAME` to %s on the base branch, so a missing test cannot look like a pass", policy.File)
	default:
		r.Readiness = readyToReview
	}
}

// requiresTests reports whether a rule asked for the tests of the changed code.
func (r *verifyReport) requiresTests() bool {
	return r.Policy != nil && policy.Has(r.Policy.Rules, policy.RequireRelevantTests)
}
