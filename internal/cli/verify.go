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

	"github.com/UseTrace-SI/trace-cli/internal/checks"
	"github.com/UseTrace-SI/trace-cli/internal/evidence"
	"github.com/UseTrace-SI/trace-cli/internal/explain"
	"github.com/UseTrace-SI/trace-cli/internal/export"
	"github.com/UseTrace-SI/trace-cli/internal/gitx"
	"github.com/UseTrace-SI/trace-cli/internal/notesig"
	"github.com/UseTrace-SI/trace-cli/internal/policy"
	"github.com/UseTrace-SI/trace-cli/internal/relevant"
	"github.com/UseTrace-SI/trace-cli/internal/report"
	"github.com/UseTrace-SI/trace-cli/internal/share"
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
	Tests        *relevant.Report `json:"tests,omitempty"`
	TestsProblem string           `json:"tests_problem,omitempty"`
	Approval     verify.Approval  `json:"approval"`
	Threads      verify.Threads   `json:"threads"`
	Findings     []checks.Finding `json:"findings"`
	// Shared is what was said about the change with trace evidence. None of it
	// can make the change ready. An open finding, or somebody of the team who
	// asks for changes to this commit, holds it back.
	Shared     sharedReports     `json:"shared"`
	Lines      report.Share      `json:"lines"`
	Authorship []verifyLineRange `json:"authorship"`
	// Omitted counts authorship ranges left out; Truncated is set when the
	// change has more files than one report reads.
	Omitted   int  `json:"omitted_ranges"`
	Truncated bool `json:"truncated"`
	// Missing is what GitHub was asked for and did not answer. It can hold bad
	// news, so the change is not ready without it.
	Missing []string `json:"missing,omitempty"`
	// NextActions says what to do, most important first.
	NextActions []string `json:"next_actions"`
	Notes       []string `json:"notes,omitempty"`
}

type sharedReports struct {
	Checks    []share.Check    `json:"checks"`
	Decisions []share.Decision `json:"decisions"`
	// Unavailable is set when the shared evidence could not be read, so a
	// finding of somebody else may be missing.
	Unavailable bool `json:"unavailable,omitempty"`
}

// verifyLineRange is a run of changed lines with one author.
type verifyLineRange struct {
	Path      string `json:"path"`
	StartLine int    `json:"start_line"`
	EndLine   int    `json:"end_line"`
	explain.Who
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
	r := &verifyReport{Version: 1, Base: base, Head: head, PolicyStatus: "none", Findings: []checks.Finding{}, Authorship: []verifyLineRange{},
		Shared:      sharedReports{Checks: []share.Check{}, Decisions: []share.Decision{}},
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
	src, err := explain.Open(ctx, root, trust, warn, true)
	if err != nil {
		return nil, err
	}
	defer src.Close()

	in := policy.Input{ChecksLoaded: true, Approved: approved}
	var evals []checks.Eval
	if githubDir != "" {
		gh, err := verify.ReadGitHub(githubDir, head, selfCheck)
		if err != nil {
			return nil, err
		}
		in.Checks, in.ChecksLoaded, in.Approved = gh.Runs, gh.ChecksRead, approved || gh.Approval.State == verify.Approved
		r.Approval, r.Threads, r.Notes, r.Missing = gh.Approval, gh.Threads, gh.Problems, gh.Missing
	} else {
		if evals, err = checks.List(ctx, src.Engine.DB, ""); err != nil {
			return nil, err
		}
		in.Checks, in.CheckOptions = checks.Runs(evals), verify.Options{CleanInput: true}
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
	if err := r.addShared(ctx, src); err != nil {
		return nil, err
	}
	if err := r.addAuthorship(src, head); err != nil {
		return nil, err
	}
	r.decide()
	return r, nil
}

// addShared adds the open findings and what others reported. Their results
// and approvals are shown next to the evidence that counts, never as part of
// it: a key says who wrote something, not that it is true.
func (r *verifyReport) addShared(ctx context.Context, src *explain.Source) error {
	from, err := r.from(src.Root)
	if err != nil {
		return err
	}
	var paths []string
	if from != "" {
		if paths, err = gitx.DiffPaths(ctx, src.Root, from, r.Head); err != nil {
			return err
		}
	}
	reader := evidence.NewReader(src.Engine.DB, src.Trust)
	open, elsewhere, err := checks.OpenFindings(ctx, reader, src.Root, from, r.Head, paths)
	if err != nil {
		return err
	}
	r.Findings, r.Shared.Unavailable = open, src.SharedProblem != nil
	if n := len(elsewhere); n > 0 {
		r.Notes = append(r.Notes, count(n, "open finding")+" in the changed files, about other commits: `trace evidence list --all`")
	}
	view, err := share.Known(ctx, src, reader, from, r.Head, false)
	if err != nil {
		return err
	}
	r.Notes = append(r.Notes, view.LeftOut()...)
	for _, c := range view.Checks {
		if !c.By.You {
			c.FailedTests = nil
			r.Shared.Checks = append(r.Shared.Checks, c)
		}
	}
	for _, d := range view.Decisions {
		d.Reason = ""
		r.Shared.Decisions = append(r.Shared.Decisions, d)
	}
	return nil
}

// from is where the change left the base.
func (r *verifyReport) from(root string) (string, error) {
	if r.Base == "" {
		return "", nil
	}
	return gitx.MergeBase(root, r.Base, r.Head)
}

// addTests says which tests of the changed code ran, when a rule asks for it
// or test reports tell something about this change.
func (r *verifyReport) addTests(ctx context.Context, src *explain.Source, rules []policy.Rule, evals []checks.Eval, saved savedReports) error {
	runs, err := checks.TestRuns(evals, r.Head)
	if err != nil {
		r.TestsProblem = err.Error()
		return nil
	}
	if len(saved.paths) > 0 {
		run, missing, err := saved.run(src.Root, r.Base, r.Head, src.Engine.Redactor.Text)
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
	if !policy.Has(rules, policy.RequireRelevantTests) && !concern(src.Root, r.Base, r.Head, runs) {
		return nil
	}
	r.Tests, r.TestsProblem, err = changeTests(ctx, src.Root, r.Base, r.Head, runs)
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

func (r *verifyReport) addAuthorship(src *explain.Source, head string) error {
	from, err := r.from(src.Root)
	if err != nil || from == "" {
		return err
	}
	files, truncated, err := export.RangeLines(src.Root, from, head, maxVerifyFiles)
	if err != nil {
		return err
	}
	r.Truncated = truncated
	if truncated {
		r.Notes = append(r.Notes, fmt.Sprintf("the change has more than %d files; the authorship of the rest was not read", maxVerifyFiles))
	}
	for _, f := range files {
		origins, err := src.Commit(head, f.Path, f.Lines)
		if err != nil {
			return fmt.Errorf("explaining %s: %w", f.Path, err)
		}
		var last *verifyLineRange
		for i, line := range f.Lines {
			next := verifyLineRange{Path: f.Path, StartLine: line, EndLine: line, Who: explain.WhoOf(origins[i])}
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
	if src.NotesOnly && src.Notes == 0 {
		r.Notes = append(r.Notes, "this checkout has no Trace history or notes, so who wrote the lines is unknown")
	}
	return nil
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
		where := "trace trail findings TRAIL --status open"
		if slices.ContainsFunc(r.Findings, func(f checks.Finding) bool { return f.By != "" }) {
			where = "trace evidence list"
		}
		add("resolve or dismiss %s: `%s`", count(n, "open finding"), where)
	}
	for _, d := range r.Shared.Decisions {
		if d.Current && d.Verdict != "approved" && (d.By.You || d.By.Trusted) {
			pending = true
			who := d.By.Name + " asked"
			if d.By.You {
				who = "you asked"
			}
			add("see to the changes %s for: `trace evidence list`", who)
		}
	}
	for _, problem := range r.Missing {
		pending = true
		add("run this again once GitHub answers: %s", problem)
	}
	if r.Shared.Unavailable {
		pending = true
		add("make the evidence that others shared readable: `trace evidence list` says what is wrong")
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
