package cli

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"

	"github.com/UseTrace-SI/trace-cli/internal/companions"
	"github.com/UseTrace-SI/trace-cli/internal/gitx"
	"github.com/UseTrace-SI/trace-cli/internal/relevant"
	"github.com/UseTrace-SI/trace-cli/internal/testreport"
	"github.com/UseTrace-SI/trace-cli/internal/verify"
)

const (
	// maxOlderRuns bounds how many runs of other commits are read, to say
	// where a test last passed.
	maxOlderRuns = 20
	// maxTestActions bounds the tests named under "next".
	maxTestActions = 3
)

// changeTests asks Trace Graph which tests can reach what changed since base,
// and what the runs, oldest first, say about them. When that is not known the
// text says why.
func changeTests(ctx context.Context, root, base, head string, runs []relevant.Run) (*relevant.Report, string, error) {
	if base == "" {
		return nil, "the change has no base to compare with", nil
	}
	from, err := gitx.MergeBase(root, base, head)
	if err != nil {
		return nil, "", err
	}
	plan, err := companions.TestsForChange(ctx, root, from, head)
	var unanswered companions.GraphError
	if errors.As(err, &unanswered) {
		return nil, unanswered.Error(), nil
	}
	if err != nil {
		return nil, "", err
	}
	files, err := gitx.FilesAt(ctx, root, head)
	if err != nil {
		return nil, "", err
	}
	return relevant.Judge(plan, runs, head, files), "", nil
}

// evalTestRuns lists the evals that left test reports, oldest first, and
// those that failed without one. Of other commits it reads only the newest.
func evalTestRuns(evals []trailEval, head string) ([]relevant.Run, error) {
	var runs []relevant.Run
	older := 0
	for _, ev := range slices.Backward(evals) {
		if ev.Head != head {
			if older++; ev.results == "" || older > maxOlderRuns {
				continue
			}
		} else if ev.results == "" && ev.Status != "fail" {
			continue
		}
		reports, err := testreport.Unpack(ev.results)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", ev.Name, err)
		}
		runs = append(runs, relevant.Run{Name: ev.Name, Revision: ev.Head, Input: verify.Input(ev.InputState), At: ev.CreatedAt, Reports: reports})
	}
	slices.Reverse(runs)
	return runs, nil
}

// concern reports that a run tested the change or an earlier state of it.
func concern(root, base, head string, runs []relevant.Run) bool {
	seen := map[string]bool{}
	for _, run := range slices.Backward(runs) {
		if len(run.Reports) == 0 || seen[run.Revision] {
			continue
		}
		seen[run.Revision] = true
		if run.Revision == head || gitx.IsAncestor(root, run.Revision, head) && !gitx.IsAncestor(root, run.Revision, base) {
			return true
		}
	}
	return false
}

// savedReports are test reports that a job left in files.
type savedReports struct {
	paths []string
	// commit is what the job had checked out. A report does not say.
	commit string
}

func (s savedReports) validate() error {
	if len(s.paths) > 0 && s.commit == "" {
		return errors.New("--tests needs --tests-commit: a test report does not say which commit it tested")
	}
	if len(s.paths) == 0 && s.commit != "" {
		return errors.New("--tests-commit needs --tests")
	}
	return nil
}

// errDamaged marks a report that cannot be read. What it does not say could
// be a failure, so the others do not count either.
var errDamaged = errors.New("a test report cannot be read")

// run reads the reports as one run. Paths without a report are in missing.
func (s savedReports) run(root, base, head string, redact func(string) string) (run relevant.Run, missing []string, err error) {
	run = relevant.Run{Name: "saved reports", Input: verify.InputClean}
	if run.Revision, run.Merged, err = testedCommit(root, base, head, s.commit); err != nil {
		return run, nil, err
	}
	for _, path := range s.paths {
		reports, err := testreport.ReadPath(path)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return run, nil, fmt.Errorf("%w: %s: %w", errDamaged, filepath.Base(path), err)
		}
		if len(reports) == 0 {
			missing = append(missing, filepath.Base(path))
		}
		run.Reports = append(run.Reports, reports...)
	}
	testreport.Map(run.Reports, redact)
	return run, missing, nil
}

// testedCommit names the commit whose changes a job tested. Jobs for a pull
// request run on a temporary merge of its head with the base; merged is then
// the commit of the base.
func testedCommit(root, base, head, rev string) (tested, merged string, err error) {
	sha, err := resolveOne(root, rev)
	if err != nil {
		return "", "", fmt.Errorf("--tests-commit: %w (fetch it first when the job ran on a merge)", err)
	}
	if sha == head {
		return sha, "", nil
	}
	parents, err := gitx.Parents(root, sha)
	if err != nil {
		return "", "", err
	}
	if i := slices.Index(parents, head); i >= 0 && len(parents) == 2 && base != "" {
		if other := parents[1-i]; gitx.IsAncestor(root, base, other) || gitx.IsAncestor(root, other, base) {
			return head, other, nil
		}
	}
	return sha, "", nil
}

// stateNames are the words people read.
var stateNames = map[relevant.State]string{
	relevant.Failed: "failed", relevant.NotRun: "not run", relevant.NoTest: "no test", relevant.Possible: "unsure",
	relevant.Unknown: "unknown", relevant.Passed: "passed", relevant.NoCode: "nothing to run",
}

func testCounts(r *relevant.Report) string {
	var parts []string
	for _, state := range relevant.States {
		if n := r.Counts[state]; n > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", n, stateNames[state]))
		}
	}
	if len(parts) == 0 {
		return "none that Trace Graph reads"
	}
	return strings.Join(parts, ", ")
}

// testRows are the changed pieces of code to show people, the ones that need
// attention first.
func testRows(r *relevant.Report) (rows []relevant.Code, more int) {
	for _, state := range relevant.States {
		for _, c := range r.Code {
			if c.State == state && state != relevant.NoCode {
				rows = append(rows, c)
			}
		}
	}
	return rows[:min(len(rows), maxVerifyRows)], max(0, len(rows)-maxVerifyRows)
}

func codePlace(c relevant.Code) string {
	line := c.Line
	if c.Name == "" && len(c.ChangedLines) > 0 {
		line = c.ChangedLines[0].Start
	}
	return fmt.Sprintf("%s:%d", c.File, line)
}

// whyTest says why the first test belongs to the code.
func whyTest(c relevant.Code) string {
	if len(c.Tests) == 0 {
		return ""
	}
	t := c.Tests[0]
	return testReason(t.Name, t.Scope, t.File, t.Line, t.How, t.Evidence)
}

// evidenceNames say how sure the link from a test to the code is.
var evidenceNames = map[string]string{
	"typed": "known from types", "scip": "known from a compiler's index", "import": "known from imports", "lexical": "read from the code's text",
	"dynamic": "a possible target", "naming": "a guess from file names", "unknown": "a guess from the name",
}

// runLines say which runs count, and why others do not.
func runLines(r *relevant.Report) []string {
	var lines []string
	current := false
	for _, run := range r.Runs {
		if !run.Current {
			continue
		}
		current = true
		on := ""
		if run.Merged != "" {
			on = ", on a temporary merge with " + shortHead(run.Merged) + " of the base"
		}
		lines = append(lines, fmt.Sprintf("%s: %s%s", run.Name, describeCounts(run.Counts), on))
	}
	for _, run := range slices.Backward(r.Runs) {
		if !run.Current && (run.Revision == r.Head || !current) {
			lines = append(lines, fmt.Sprintf("%s: not used, %s", run.Name, run.Problem))
			break
		}
	}
	if len(lines) == 0 {
		lines = append(lines, "no test report was given for this change")
	}
	return lines
}

// unreadCode names the changed files that Trace Graph had nothing to say about.
func unreadCode(r *relevant.Report) string {
	var names []string
	for _, s := range r.NotAnalyzed {
		if !slices.Contains(names, s.File) {
			names = append(names, s.File)
		}
	}
	return strings.Join(firstNames(names), ", ")
}

// editedWithoutResult names the tests the change touched that have no result
// on this commit: editing a test does not run it.
func editedWithoutResult(r *relevant.Report) string {
	var names []string
	for _, t := range r.Edited {
		if t.Outcome != relevant.TestPassed && t.Outcome != relevant.TestFailed {
			names = append(names, t.Name)
		}
	}
	return strings.Join(firstNames(names), ", ")
}

const ranOnly = "A test that passed was run. It does not show which lines it covered."
