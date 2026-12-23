// Package verify decides what recorded check results prove about a commit.
//
// A result is evidence only for the revision it ran on. Having no result, an
// old result and a result from a modified working tree are different facts,
// and none of them is a pass.
package verify

import (
	"fmt"
	"slices"
	"strings"
)

// State is what the evidence says about one required check, or about all of
// them together.
type State string

// States, from the least to the most severe problem after Passed.
const (
	// Unconfigured means no check is required, so nothing was verified.
	Unconfigured State = "unconfigured"
	Passed       State = "passed"
	// Running and Pending mean a result for this revision is on its way.
	Running State = "running"
	Pending State = "pending"
	// Skipped and Cancelled mean the check was reported but did not finish a run.
	Skipped   State = "skipped"
	Cancelled State = "cancelled"
	// Stale means the only results are for other revisions.
	Stale State = "stale"
	// Missing means the check never reported a result.
	Missing State = "missing"
	// Unverifiable means a result exists but cannot be tied to the revision.
	Unverifiable State = "unverifiable"
	Failed       State = "failed"
)

// severity orders states so a verdict can report its worst check.
var severity = []State{Passed, Running, Pending, Skipped, Cancelled, Stale, Missing, Unverifiable, Failed}

// Input is the state of the files a check read.
type Input string

const (
	// InputUnknown is a record written before Trace noted the input state.
	InputUnknown Input = ""
	// InputClean means the files were exactly the revision's.
	InputClean Input = "clean"
	// InputDirty means the working tree had uncommitted changes.
	InputDirty Input = "dirty"
	// InputChanged means the files or the commit changed while the check ran.
	InputChanged Input = "changed"
)

// Run is one execution of a check. Runs are facts; Evaluate judges them.
type Run struct {
	ID   string `json:"id,omitempty"`
	Name string `json:"name"`
	// Result is Passed, Failed, Skipped, Cancelled, Pending or Running.
	Result   State  `json:"result"`
	Revision string `json:"revision,omitempty"`
	// Producer says who reported the run, such as trace-eval or github-actions.
	Producer string `json:"producer,omitempty"`
	// Source separates checks that share a name, such as two workflows that
	// both have a job called "test". Each source must pass.
	Source string `json:"source,omitempty"`
	Input  Input  `json:"input_state,omitempty"`
	// OnMerge is set when the run tested a temporary merge of Revision with
	// its base, as GitHub does for pull_request workflows.
	OnMerge bool `json:"on_merge,omitempty"`
	// Order sorts runs of one check: the highest is the latest attempt.
	Order       int64  `json:"-"`
	StartedAt   int64  `json:"started_at,omitempty"`
	CompletedAt int64  `json:"completed_at,omitempty"`
	ExitCode    *int   `json:"exit_code,omitempty"`
	URL         string `json:"url,omitempty"`
	// Detail is the provider's own word for the result, such as timed_out.
	Detail string `json:"detail,omitempty"`
}

// Check is the verdict on one check.
type Check struct {
	Name     string `json:"name"`
	State    State  `json:"state"`
	Required bool   `json:"required"`
	// Reason says why, and Action what to do next ("" when it passed).
	Reason string `json:"reason"`
	Action string `json:"action,omitempty"`
	// Attempt numbers the deciding run among this check's runs at the revision.
	Attempt int `json:"attempt,omitempty"`
	// Run is the run that decided the state.
	Run *Run `json:"run,omitempty"`
	// Earlier lists the older runs at the same revision, oldest first.
	Earlier []Run `json:"earlier,omitempty"`
}

// Verdict is what the evidence proves about a revision.
type Verdict struct {
	Revision string  `json:"revision,omitempty"`
	State    State   `json:"state"`
	Verified bool    `json:"verified"`
	Checks   []Check `json:"checks"`
}

// Options changes how runs are judged.
type Options struct {
	// CleanInput requires proof that a run read exactly the committed files.
	// Local runs need it; a CI provider checks out the revision itself.
	CleanInput bool
}

// Evaluate judges the required checks at revision. It is verified only when
// at least one check is required and every one of them passed there.
func Evaluate(required []string, runs []Run, revision string, opts Options) Verdict {
	v := Verdict{Revision: revision, State: Unconfigured, Checks: []Check{}}
	seen := map[string]bool{}
	for _, name := range required {
		if seen[name] {
			continue
		}
		seen[name] = true
		check := judge(name, runs, revision, opts)
		check.Required = true
		v.Checks = append(v.Checks, check)
		if v.State == Unconfigured || slices.Index(severity, check.State) > slices.Index(severity, v.State) {
			v.State = check.State
		}
	}
	v.Verified = v.State == Passed
	return v
}

// Observed judges checks that reported a result at revision and are not
// required. They inform a reviewer and never change a verdict.
func Observed(required []string, runs []Run, revision string, opts Options) []Check {
	out := []Check{}
	seen := map[string]bool{}
	for _, name := range required {
		seen[name] = true
	}
	for _, r := range runs {
		if r.Revision != revision || seen[r.Name] {
			continue
		}
		seen[r.Name] = true
		out = append(out, judge(r.Name, runs, revision, opts))
	}
	slices.SortFunc(out, func(a, b Check) int { return strings.Compare(a.Name, b.Name) })
	return out
}

func judge(name string, runs []Run, revision string, opts Options) Check {
	check := Check{Name: name}
	var here, elsewhere []Run
	for _, r := range runs {
		switch {
		case r.Name != name:
		case revision != "" && r.Revision == revision:
			here = append(here, r)
		default:
			elsewhere = append(elsewhere, r)
		}
	}
	byOrder := func(a, b Run) int {
		switch {
		case a.Order < b.Order:
			return -1
		case a.Order > b.Order:
			return 1
		}
		return strings.Compare(a.ID, b.ID)
	}
	slices.SortStableFunc(here, byOrder)
	slices.SortStableFunc(elsewhere, byOrder)

	if revision == "" {
		check.State, check.Reason = Unverifiable, "there is no commit to verify"
		check.Action = "commit the change, then run " + name
		return check
	}
	if len(here) == 0 {
		if len(elsewhere) == 0 {
			check.State, check.Reason = Missing, "no result was ever recorded"
			check.Action = "run " + name + " on " + short(revision)
			return check
		}
		last := elsewhere[len(elsewhere)-1]
		check.State, check.Run = Stale, &last
		check.Reason = fmt.Sprintf("%s on %s; no result for %s", last.Result, short(last.Revision), short(revision))
		check.Action = "run " + name + " on " + short(revision)
		return check
	}

	// Only the latest run of each source counts, and every source must pass.
	latest := map[string]int{}
	for i, r := range here {
		latest[r.Source] = i
	}
	decided := -1
	var state State
	for _, i := range latest {
		s := stateOf(here[i], opts)
		if decided < 0 || slices.Index(severity, s) > slices.Index(severity, state) || (s == state && i > decided) {
			decided, state = i, s
		}
	}
	run := here[decided]
	check.State, check.Run = state, &run
	for i, r := range here {
		if r.Source != run.Source {
			continue
		}
		check.Attempt++
		if i == decided {
			break
		}
		check.Earlier = append(check.Earlier, r)
	}
	check.Reason, check.Action = explain(name, run, state, check.Attempt)
	return check
}

func stateOf(r Run, opts Options) State {
	if r.Result == Passed && opts.CleanInput && r.Input != InputClean {
		return Unverifiable
	}
	if !slices.Contains(severity, r.Result) {
		return Unverifiable
	}
	return r.Result
}

func explain(name string, r Run, state State, attempt int) (reason, action string) {
	at := short(r.Revision)
	nth := ""
	if attempt > 1 {
		nth = fmt.Sprintf(" (attempt %d)", attempt)
	}
	switch state {
	case Passed:
		return "passed on " + at + nth, ""
	case Running:
		return "still running on " + at + nth, "wait for " + name + " to finish"
	case Pending:
		return "waiting to start on " + at + nth, "wait for " + name + " to run"
	case Skipped:
		return "skipped on " + at + nth + ", so it proves nothing", "run " + name + " on " + at
	case Cancelled:
		return "cancelled on " + at + nth, "run " + name + " again"
	case Failed:
		reason = "failed on " + at + nth
		if r.ExitCode != nil {
			reason += fmt.Sprintf(" with exit code %d", *r.ExitCode)
		}
		return reason, "fix the failure and run " + name + " again"
	}
	switch r.Input {
	case InputDirty:
		return "passed with uncommitted changes, which are not in " + at, "commit or stash the changes, then run " + name + " again (or use --isolated)"
	case InputChanged:
		return "passed, but files changed while it ran", "run " + name + " again without editing (or use --isolated)"
	case InputUnknown:
		if r.Result == Passed {
			return "passed, but Trace did not record whether the files matched " + at, "run " + name + " again"
		}
	}
	return fmt.Sprintf("reported an unknown result %q", r.Result), "run " + name + " again"
}

// short keeps commit IDs readable.
func short(sha string) string {
	if sha == "" {
		return "(no commit)"
	}
	return sha[:min(8, len(sha))]
}
