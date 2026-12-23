package verify

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// Files a GitHub evidence directory can hold. Each is one API response, or
// the array of pages `gh api --paginate --slurp` prints. A missing file means
// the answer could not be read, which is reported and never taken as good news.
const (
	// checkRunsPrefix starts check-runs-SHA.json, one per commit asked about.
	checkRunsPrefix = "check-runs-"
	statusesPrefix  = "statuses-"
	// workflowRunsPrefix starts the optional workflow-runs-SHA.json, which
	// tells a rerun of a workflow from another workflow with the same job name.
	workflowRunsPrefix = "workflow-runs-"
	reviewsFile        = "reviews.json"
	threadsFile        = "threads.json"

	maxGitHubFile = 32 << 20
)

// GitHub is what GitHub reported about a pull request.
type GitHub struct {
	Runs     []Run
	Approval Approval
	Threads  Threads
	// Problems lists what could not be read, for people. Missing is the part of
	// them that could hold bad news about the head.
	Problems []string
	Missing  []string
	// ChecksRead is false when the head's check runs could not be read.
	ChecksRead bool
}

// Approval is the state of a pull request's human reviews.
type Approval struct {
	// State is approved, stale, changes_requested, none or unavailable.
	State string `json:"state"`
	// Reviews holds each reviewer's latest deciding review.
	Reviews []Review `json:"reviews,omitempty"`
}

// Approval states.
const (
	Approved         = "approved"
	ApprovalStale    = "stale"
	ChangesRequested = "changes_requested"
	NoApproval       = "none"
	Unavailable      = "unavailable"
)

// Review is one reviewer's latest deciding review.
type Review struct {
	Reviewer string `json:"reviewer"`
	State    string `json:"state"`
	Revision string `json:"revision"`
	// Current is true when the review was given on the revision verified.
	Current bool `json:"current"`
	// Counts is false for a reviewer without a role in the repository, whose
	// approval anyone could give.
	Counts bool `json:"counts"`
}

// Threads are a pull request's review conversations.
type Threads struct {
	// State is available or unavailable.
	State      string   `json:"state"`
	Unresolved []Thread `json:"unresolved,omitempty"`
}

// Thread is one unresolved conversation. Its text is never read.
type Thread struct {
	Path     string `json:"path"`
	Line     int    `json:"line,omitempty"`
	Outdated bool   `json:"outdated,omitempty"`
}

// ReadGitHub reads a GitHub evidence directory for head. self is the check
// run ID of the job doing the reading, or "": it cannot prove itself.
func ReadGitHub(dir, head, self string) (GitHub, error) {
	g := GitHub{Approval: Approval{State: Unavailable}, Threads: Threads{State: Unavailable}}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return g, fmt.Errorf("reading GitHub evidence: %w", err)
	}
	workflows := map[string]workflow{}
	for _, entry := range entries {
		if _, ok := cutBoth(entry.Name(), workflowRunsPrefix, ".json"); !ok {
			continue
		}
		data, err := readBounded(filepath.Join(dir, entry.Name()))
		if err == nil {
			err = parseWorkflowRuns(data, workflows)
		}
		if err != nil {
			return g, fmt.Errorf("reading %s: %w", entry.Name(), err)
		}
	}
	for _, entry := range entries {
		name := entry.Name()
		sha, isChecks := cutBoth(name, checkRunsPrefix, ".json")
		if !isChecks {
			var isStatuses bool
			if sha, isStatuses = cutBoth(name, statusesPrefix, ".json"); !isStatuses {
				continue
			}
		}
		data, err := readBounded(filepath.Join(dir, name))
		if err != nil {
			return g, err
		}
		var runs []Run
		if isChecks {
			var complete bool
			if runs, complete, err = parseCheckRuns(data, self); err == nil && !complete {
				problem := "GitHub listed only some of the check runs on " + short(sha)
				g.Problems = append(g.Problems, problem)
				if sha == head {
					g.Missing = append(g.Missing, problem)
				}
			}
			g.ChecksRead = g.ChecksRead || (err == nil && sha == head)
		} else {
			runs, err = parseStatuses(data, sha)
		}
		if err != nil {
			return g, fmt.Errorf("reading %s: %w", name, err)
		}
		for i := range runs {
			if w, ok := workflows[runs[i].Source]; ok {
				runs[i].Source, runs[i].OnMerge = w.source, w.onMerge
			}
		}
		g.Runs = append(g.Runs, runs...)
	}
	missing := func(problem string) {
		g.Problems, g.Missing = append(g.Problems, problem), append(g.Missing, problem)
	}
	if !g.ChecksRead {
		missing("check results for " + short(head) + " could not be read (the job needs `checks: read`)")
	}
	if data, err := readBounded(filepath.Join(dir, reviewsFile)); err == nil {
		if g.Approval, err = parseReviews(data, head); err != nil {
			return g, fmt.Errorf("reading %s: %w", reviewsFile, err)
		}
	} else if errors.Is(err, fs.ErrNotExist) {
		missing("reviews could not be read (the job needs `pull-requests: read`)")
	} else {
		return g, err
	}
	if data, err := readBounded(filepath.Join(dir, threadsFile)); err == nil {
		if g.Threads, err = parseThreads(data); err != nil {
			return g, fmt.Errorf("reading %s: %w", threadsFile, err)
		}
	} else if errors.Is(err, fs.ErrNotExist) {
		missing("review conversations could not be read")
	} else {
		return g, err
	}
	return g, nil
}

func cutBoth(s, prefix, suffix string) (string, bool) {
	s, ok := strings.CutPrefix(s, prefix)
	if !ok {
		return "", false
	}
	return strings.CutSuffix(s, suffix)
}

func readBounded(path string) ([]byte, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if info.Size() > maxGitHubFile {
		return nil, fmt.Errorf("%s is larger than %d bytes", filepath.Base(path), maxGitHubFile)
	}
	return os.ReadFile(path)
}

// pages decodes one response, or an array of them.
func pages[T any](data []byte) ([]T, error) {
	var many []T
	if err := json.Unmarshal(data, &many); err == nil {
		return many, nil
	}
	var one T
	if err := json.Unmarshal(data, &one); err != nil {
		return nil, err
	}
	return []T{one}, nil
}

// lists decodes a response that is itself an array, or an array of pages.
func lists[T any](data []byte) ([]T, error) {
	var nested [][]T
	if err := json.Unmarshal(data, &nested); err == nil {
		return slices.Concat(nested...), nil
	}
	var flat []T
	err := json.Unmarshal(data, &flat)
	return flat, err
}

// workflow is what a check suite ran for.
type workflow struct {
	source  string
	onMerge bool
}

// parseWorkflowRuns maps check suites to their workflow. pull_request runs
// stay apart from the others: they test the merge with the base, not the head.
func parseWorkflowRuns(data []byte, into map[string]workflow) error {
	type page struct {
		Runs []struct {
			Suite    int64  `json:"check_suite_id"`
			Workflow int64  `json:"workflow_id"`
			Event    string `json:"event"`
		} `json:"workflow_runs"`
	}
	all, err := pages[page](data)
	if err != nil {
		return err
	}
	for _, p := range all {
		for _, r := range p.Runs {
			w := workflow{source: fmt.Sprintf("workflow:%d", r.Workflow), onMerge: r.Event == "pull_request"}
			if w.onMerge {
				w.source += "/merge"
			}
			into[fmt.Sprint(r.Suite)] = w
		}
	}
	return nil
}

func parseCheckRuns(data []byte, self string) (runs []Run, complete bool, err error) {
	type page struct {
		Total int `json:"total_count"`
		Runs  []struct {
			ID         int64  `json:"id"`
			Name       string `json:"name"`
			Head       string `json:"head_sha"`
			Status     string `json:"status"`
			Conclusion string `json:"conclusion"`
			Started    string `json:"started_at"`
			Completed  string `json:"completed_at"`
			URL        string `json:"html_url"`
			Suite      struct {
				ID int64 `json:"id"`
			} `json:"check_suite"`
			App struct {
				Slug string `json:"slug"`
			} `json:"app"`
		} `json:"check_runs"`
	}
	all, err := pages[page](data)
	if err != nil {
		return nil, false, err
	}
	total, seen := 0, 0
	for _, p := range all {
		total = max(total, p.Total)
		for _, c := range p.Runs {
			seen++
			if self != "" && fmt.Sprint(c.ID) == self {
				continue
			}
			detail := c.Conclusion
			if c.Status != "completed" {
				detail = c.Status
			}
			runs = append(runs, Run{ID: fmt.Sprint(c.ID), Name: c.Name, Result: checkResult(c.Status, c.Conclusion), Revision: c.Head,
				Producer: c.App.Slug, Source: fmt.Sprint(c.Suite.ID), Order: c.ID, StartedAt: millis(c.Started), CompletedAt: millis(c.Completed),
				URL: githubURL(c.URL), Detail: detail})
		}
	}
	return runs, seen >= total, nil
}

// checkResult maps GitHub's words. Only success is a pass: GitHub lets a
// skipped or neutral check satisfy branch protection, but neither ran a test.
func checkResult(status, conclusion string) State {
	switch status {
	case "completed":
	case "in_progress":
		return Running
	default:
		return Pending
	}
	switch conclusion {
	case "success":
		return Passed
	case "failure", "timed_out", "startup_failure":
		return Failed
	case "skipped", "neutral":
		return Skipped
	case "cancelled":
		return Cancelled
	case "action_required":
		return Pending
	}
	return Unverifiable
}

// parseStatuses reads commit statuses, which older CI services report.
func parseStatuses(data []byte, sha string) ([]Run, error) {
	type status struct {
		ID      int64  `json:"id"`
		Context string `json:"context"`
		State   string `json:"state"`
		Updated string `json:"updated_at"`
		URL     string `json:"target_url"`
	}
	all, err := lists[status](data)
	if err != nil {
		return nil, err
	}
	runs := make([]Run, 0, len(all))
	for _, s := range all {
		result := Unverifiable
		switch s.State {
		case "success":
			result = Passed
		case "failure", "error":
			result = Failed
		case "pending":
			result = Pending
		}
		runs = append(runs, Run{ID: fmt.Sprint(s.ID), Name: s.Context, Result: result, Revision: sha, Producer: "commit-status",
			Source: "commit-status", Order: s.ID, CompletedAt: millis(s.Updated), URL: githubURL(s.URL), Detail: s.State})
	}
	return runs, nil
}

func parseReviews(data []byte, head string) (Approval, error) {
	type review struct {
		ID     int64  `json:"id"`
		State  string `json:"state"`
		Commit string `json:"commit_id"`
		Role   string `json:"author_association"`
		User   struct {
			Login string `json:"login"`
		} `json:"user"`
	}
	all, err := lists[review](data)
	if err != nil {
		return Approval{State: Unavailable}, err
	}
	slices.SortStableFunc(all, func(a, b review) int { return int(max(-1, min(1, a.ID-b.ID))) })
	latest := map[string]review{}
	for _, r := range all {
		switch r.State {
		case "APPROVED", "CHANGES_REQUESTED", "DISMISSED":
			latest[r.User.Login] = r
		}
	}
	a := Approval{State: NoApproval}
	current, stale, blocked := false, false, false
	for login, r := range latest {
		counts := r.Role == "OWNER" || r.Role == "MEMBER" || r.Role == "COLLABORATOR"
		if r.State == "DISMISSED" {
			continue
		}
		v := Review{Reviewer: login, State: strings.ToLower(r.State), Revision: r.Commit, Current: r.Commit == head, Counts: counts}
		a.Reviews = append(a.Reviews, v)
		if !counts {
			continue
		}
		switch {
		case r.State == "CHANGES_REQUESTED":
			blocked = true
		case v.Current:
			current = true
		default:
			stale = true
		}
	}
	slices.SortFunc(a.Reviews, func(x, y Review) int { return strings.Compare(x.Reviewer, y.Reviewer) })
	switch {
	case blocked:
		a.State = ChangesRequested
	case current:
		a.State = Approved
	case stale:
		a.State = ApprovalStale
	}
	return a, nil
}

func parseThreads(data []byte) (Threads, error) {
	type page struct {
		Data struct {
			Repository struct {
				PullRequest *struct {
					Threads struct {
						Nodes []struct {
							Resolved bool   `json:"isResolved"`
							Outdated bool   `json:"isOutdated"`
							Path     string `json:"path"`
							Line     int    `json:"line"`
						} `json:"nodes"`
					} `json:"reviewThreads"`
				} `json:"pullRequest"`
			} `json:"repository"`
		} `json:"data"`
	}
	all, err := pages[page](data)
	if err != nil {
		return Threads{State: Unavailable}, err
	}
	t := Threads{State: "available"}
	for _, p := range all {
		if p.Data.Repository.PullRequest == nil {
			return Threads{State: Unavailable}, nil
		}
		for _, n := range p.Data.Repository.PullRequest.Threads.Nodes {
			if !n.Resolved {
				t.Unresolved = append(t.Unresolved, Thread{Path: n.Path, Line: n.Line, Outdated: n.Outdated})
			}
		}
	}
	return t, nil
}

func millis(stamp string) int64 {
	t, err := time.Parse(time.RFC3339, stamp)
	if err != nil {
		return 0
	}
	return t.UnixMilli()
}

// githubURL keeps only plain web links, which a report can show safely.
func githubURL(url string) string {
	if !strings.HasPrefix(url, "https://") || strings.ContainsAny(url, " \t\r\n<>()[]\"'`") {
		return ""
	}
	return url
}
