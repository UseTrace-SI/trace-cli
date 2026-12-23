package cli

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/UseTrace-SI/trace-cli/internal/engine"
	"github.com/UseTrace-SI/trace-cli/internal/gitx"
	"github.com/UseTrace-SI/trace-cli/internal/id"
	"github.com/UseTrace-SI/trace-cli/internal/oplog"
	"github.com/UseTrace-SI/trace-cli/internal/policy"
	"github.com/UseTrace-SI/trace-cli/internal/testreport"
	"github.com/UseTrace-SI/trace-cli/internal/verify"
	"github.com/spf13/cobra"
)

// trailEval is one append-only piece of eval evidence. A run never updates an
// earlier row: the gate reads the latest required row for each name.
type trailEval struct {
	ID         string `json:"id"`
	TrailID    string `json:"trail_id"`
	Name       string `json:"name"`
	Status     string `json:"status"`
	ExitCode   int    `json:"exit_code"`
	DurationMS int64  `json:"duration_ms"`
	Command    string `json:"command"`
	Head       string `json:"head,omitempty"`
	Step       int64  `json:"step"`
	Required   bool   `json:"required"`
	CreatedAt  int64  `json:"created_at"`
	// InputState says whether the command read exactly the files of Head.
	InputState string `json:"input_state,omitempty"`
	// Tests counts the single tests that its reports gave, and results holds
	// them, as testreport.Pack wrote them.
	Tests   *testreport.Counts `json:"tests,omitempty"`
	results string
}

const trailEvalColumns = `id,trail_id,name,status,exit_code,duration_ms,command,head,step,required,created_at,input_state,results`

// queryTrailEvals lists a trail's evidence oldest first.
func queryTrailEvals(db *sql.DB, trailID string) ([]trailEval, error) {
	rows, err := db.Query(`SELECT `+trailEvalColumns+` FROM trail_evals WHERE trail_id=? ORDER BY created_at,id`, trailID)
	if err != nil {
		return nil, err
	}
	return scanTrailEvals(rows)
}

func scanTrailEvals(rows *sql.Rows) ([]trailEval, error) {
	defer rows.Close()
	evals := []trailEval{}
	for rows.Next() {
		var e trailEval
		if err := rows.Scan(&e.ID, &e.TrailID, &e.Name, &e.Status, &e.ExitCode, &e.DurationMS,
			&e.Command, &e.Head, &e.Step, &e.Required, &e.CreatedAt, &e.InputState, &e.results); err != nil {
			return nil, err
		}
		evals = append(evals, e)
	}
	return evals, rows.Err()
}

// latestRequiredEvals keeps the newest required record for each eval name.
// Optional records are evidence too, but they never gate a head.
func latestRequiredEvals(evals []trailEval) []trailEval {
	latest := map[string]trailEval{}
	order := []string{}
	for _, e := range evals {
		if !e.Required {
			continue
		}
		if _, seen := latest[e.Name]; !seen {
			order = append(order, e.Name)
		}
		latest[e.Name] = e
	}
	out := make([]trailEval, 0, len(order))
	for _, name := range order {
		out = append(out, latest[name])
	}
	return out
}

// trailEvalCommand runs one command and records its outcome as evidence.
func trailEvalCommand(repoPath *string, jsonOutput *bool) *cobra.Command {
	var name string
	var optional, isolated bool
	var reportPaths []string
	cmd := &cobra.Command{
		Use:           "eval <trail> --name NAME [--optional] [--isolated] [--report FILE] -- COMMAND [ARG...]",
		Short:         "Run a command and attach its pass/fail result to a trail",
		SilenceUsage:  true,
		SilenceErrors: true,
		Long: "Run COMMAND and append its pass/fail result, exit code and duration to the trail. " +
			"Nothing is overwritten, and the trail's step range is not changed. The record is linked " +
			"to the current Git head, so `trail gate` can tell evidence for another head from this one. " +
			"It also records whether the files matched that commit: `trail gate --strict` does not accept a pass " +
			"from a modified working tree, or one whose files changed during the run. --isolated runs the command in a " +
			"temporary checkout of the commit, without ignored files such as installed packages. " +
			"The command's exit status is returned after the result is recorded.\n\n" +
			"--report names the test report the command writes: a file, a directory, or - when the command prints it, as `go test -json` does. " +
			"Trace reads go test -json, JUnit XML (pytest --junitxml, Vitest, gotestsum and others) and the JSON of Jest, Vitest and Mocha, and " +
			"keeps the names and results of the tests, not their output. `trace verify` then says whether the tests of the changed code ran.",
		Example: "  trace trail eval T --name unit --report - -- go test -json ./...\n" +
			"  trace trail eval T --name unit --report junit.xml -- pytest --junitxml junit.xml",
		Args: cobra.MinimumNArgs(2),
		RunE: func(c *cobra.Command, args []string) error {
			if name == "" {
				return fmt.Errorf("--name is required")
			}
			trailID, commandArgs := args[0], args[1:]
			root, err := initializedRoot(*repoPath)
			if err != nil {
				return err
			}
			e, err := engine.Open(root)
			if err != nil {
				return err
			}
			defer e.Close()
			trail, err := loadTrail(e, trailID)
			if err != nil {
				return err
			}
			head, _ := gitx.Head(root)
			dir, input := root, verify.InputUnknown
			if isolated {
				if head == "" {
					return errors.New("--isolated needs a commit to check out")
				}
				if dir, err = os.MkdirTemp("", "trace-eval-"); err != nil {
					return err
				}
				defer os.RemoveAll(dir)
				if err := gitx.CloneAt(c.Context(), root, head, dir); err != nil {
					return err
				}
			}
			watch, err := watchReports(dir, reportPaths)
			if err != nil {
				return err
			}
			// Outside a Git repository the state stays unknown, and says so.
			before, stateErr := gitx.ReadWorktreeState(c.Context(), dir, watch.reports...)
			if isolated && stateErr != nil {
				return stateErr
			}
			command := e.Redactor.Text(strings.Join(commandArgs, " "))
			evalName := e.Redactor.Text(name)

			process := exec.CommandContext(c.Context(), commandArgs[0], commandArgs[1:]...)
			process.Dir = dir
			process.Stdin = c.InOrStdin()
			if *jsonOutput {
				// Keep stdout machine-readable; the command's own output
				// still reaches the user on stderr.
				process.Stdout = watch.stdout(c.ErrOrStderr())
			} else {
				process.Stdout = watch.stdout(c.OutOrStdout())
			}
			process.Stderr = c.ErrOrStderr()
			started := time.Now()
			runErr := process.Run()
			duration := time.Since(started).Milliseconds()
			status, exitCode := "pass", 0
			if runErr != nil {
				status = "fail"
				exitCode = -1
				var exit *exec.ExitError
				if errors.As(runErr, &exit) {
					exitCode = exit.ExitCode()
				}
			}
			var counts *testreport.Counts
			results := ""
			if len(reportPaths) > 0 {
				reports, err := watch.read()
				if err == nil {
					n := testreport.Count(reports)
					counts = &n
					testreport.Map(reports, e.Redactor.Text)
					results, err = testreport.Pack(reports)
				}
				if err != nil {
					counts = nil
					fmt.Fprintf(c.ErrOrStderr(), "No test results were recorded: %v\n", err)
				}
			}
			if stateErr == nil {
				input = evalInput(c.Context(), dir, before, watch.reports)
			}
			evalID, err := id.New()
			if err != nil {
				return err
			}
			now := time.Now().UnixMilli()
			record := trailEval{ID: evalID, TrailID: trailID, Name: evalName, Status: status, ExitCode: exitCode,
				DurationMS: duration, Command: command, Head: head, Step: trail.HeadStep, Required: !optional, CreatedAt: now, InputState: string(input), Tests: counts, results: results}
			tx, err := e.DB.Begin()
			if err != nil {
				return err
			}
			defer tx.Rollback()
			rowBefore, err := oplog.SnapshotRow(c.Context(), tx, "trail_evals", map[string]any{"id": evalID})
			if err != nil {
				return err
			}
			if _, err := tx.Exec(`INSERT INTO trail_evals(`+trailEvalColumns+`) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)`,
				record.ID, record.TrailID, record.Name, record.Status, record.ExitCode, record.DurationMS,
				record.Command, record.Head, record.Step, record.Required, record.CreatedAt, record.InputState, record.results); err != nil {
				return fmt.Errorf("recording eval: %w", err)
			}
			after, err := oplog.SnapshotRow(c.Context(), tx, "trail_evals", map[string]any{"id": evalID})
			if err != nil {
				return err
			}
			if err := recordChanges(c.Context(), tx, "trail eval", "eval "+evalName+" "+status,
				[]oplog.RowChange{oplog.Change("trail_evals", []string{"id"}, rowBefore, after)}); err != nil {
				return err
			}
			if err := tx.Commit(); err != nil {
				return err
			}
			if *jsonOutput {
				if err := json.NewEncoder(c.OutOrStdout()).Encode(record); err != nil {
					return err
				}
			} else {
				tests := ""
				if counts != nil {
					tests = "; tests: " + describeCounts(*counts)
				}
				if _, err := fmt.Fprintf(c.OutOrStdout(), "Eval %s: %s (exit %d, %dms) at %s%s%s\n",
					record.Name, record.Status, record.ExitCode, record.DurationMS, shortHead(record.Head), evalInputNote(input), tests); err != nil {
					return err
				}
			}
			if exitCode < 0 {
				return fmt.Errorf("running eval %s: %w", record.Name, runErr)
			}
			if exitCode != 0 {
				return agentExit{code: exitCode}
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&name, "name", "", "eval name the gate checks")
	cmd.Flags().BoolVar(&optional, "optional", false, "record the result without gating the trail")
	cmd.Flags().BoolVar(&isolated, "isolated", false, "run in a temporary checkout of the current commit")
	cmd.Flags().StringArrayVar(&reportPaths, "report", nil, "test report the command writes: a file, a directory, or - for its output (repeatable)")
	return cmd
}

// evalInput compares the files after a run with those before it. The reports
// it wrote do not count.
func evalInput(ctx context.Context, dir string, before gitx.WorktreeState, reports []string) verify.Input {
	after, err := gitx.ReadWorktreeState(ctx, dir, reports...)
	switch {
	case err != nil:
		return verify.InputUnknown
	case after.Fingerprint != before.Fingerprint:
		return verify.InputChanged
	case !before.Clean:
		return verify.InputDirty
	}
	return verify.InputClean
}

func evalInputNote(input verify.Input) string {
	switch input {
	case verify.InputDirty:
		return " with uncommitted changes"
	case verify.InputChanged:
		return "; files changed while it ran"
	}
	return ""
}

// shortHead keeps commit IDs readable in one-line reports.
func shortHead(head string) string {
	if head == "" {
		return "(no commit)"
	}
	if len(head) > 8 {
		return head[:8]
	}
	return head
}

// trailEvalsCommand prints the append-only eval timeline.
func trailEvalsCommand(repoPath *string, jsonOutput *bool) *cobra.Command {
	return &cobra.Command{
		Use:   "evals <trail>",
		Args:  cobra.ExactArgs(1),
		Short: "Show a trail's eval timeline",
		RunE: func(c *cobra.Command, args []string) error {
			root, err := initializedRoot(*repoPath)
			if err != nil {
				return err
			}
			e, err := engine.Open(root)
			if err != nil {
				return err
			}
			defer e.Close()
			if _, err := loadTrail(e, args[0]); err != nil {
				return err
			}
			evals, err := queryTrailEvals(e.DB.DB, args[0])
			if err != nil {
				return fmt.Errorf("reading trail evals: %w", err)
			}
			for i := range evals {
				if reports, err := testreport.Unpack(evals[i].results); err == nil && reports != nil {
					n := testreport.Count(reports)
					evals[i].Tests = &n
				}
			}
			if *jsonOutput {
				return json.NewEncoder(c.OutOrStdout()).Encode(evals)
			}
			if len(evals) == 0 {
				_, err := fmt.Fprintln(c.OutOrStdout(), "No evals.")
				return err
			}
			for _, ev := range evals {
				required := "required"
				if !ev.Required {
					required = "optional"
				}
				tests := ""
				if ev.Tests != nil {
					tests = "  (" + describeCounts(*ev.Tests) + ")"
				}
				if _, err := fmt.Fprintf(c.OutOrStdout(), "%s  %-16s %-4s exit=%-3d %5dms  %s  %s  %s%s\n",
					time.UnixMilli(ev.CreatedAt).UTC().Format(time.RFC3339), ev.Name, ev.Status, ev.ExitCode,
					ev.DurationMS, shortHead(ev.Head), required, ev.Command, tests); err != nil {
					return err
				}
			}
			return nil
		},
	}
}

// trailGateEval is one gating decision in the report.
type trailGateEval struct {
	Name       string `json:"name"`
	Status     string `json:"status"`
	ExitCode   int    `json:"exit_code"`
	DurationMS int64  `json:"duration_ms"`
	Head       string `json:"head,omitempty"`
	Stale      bool   `json:"stale"`
	Failing    bool   `json:"failing"`
}

type trailGateReport struct {
	TrailID string `json:"trail_id"`
	Head    string `json:"head,omitempty"`
	// Passed is the gate's decision. Without --strict it is also true when
	// nothing was required; State tells the two apart.
	Passed bool            `json:"passed"`
	Evals  []trailGateEval `json:"evals"`
	Strict bool            `json:"strict"`
	// State and Checks are the strict verdict, whichever way the gate ran.
	State  verify.State   `json:"state"`
	Checks []verify.Check `json:"checks"`
	// PolicyRevision is the commit the required checks were read from, and
	// PolicyBase the branch that commit was found from.
	PolicyRevision string `json:"policy_revision,omitempty"`
	PolicyBase     string `json:"policy_base,omitempty"`
}

// trailGateExit reports a failed gate with exit status 2, like the review
// severity gate. Its message is not printed: the report already says why.
type trailGateExit struct{}

func (trailGateExit) Error() string { return "trail gate failed" }

// evalRuns turns eval records into verification evidence, oldest first.
func evalRuns(evals []trailEval) []verify.Run {
	runs := make([]verify.Run, len(evals))
	for i, ev := range evals {
		result := verify.Failed
		if ev.Status == "pass" {
			result = verify.Passed
		}
		exit := ev.ExitCode
		runs[i] = verify.Run{ID: ev.ID, Name: ev.Name, Result: result, Revision: ev.Head, Producer: "trace-eval",
			Input: verify.Input(ev.InputState), Order: int64(i), StartedAt: ev.CreatedAt - ev.DurationMS, CompletedAt: ev.CreatedAt, ExitCode: &exit}
	}
	return runs
}

// requiredChecks reads the require-check rules committed where a change
// started, so the change cannot drop its own checks. rev overrides the place.
func requiredChecks(root, rev string) (names []string, sha, base string, err error) {
	if rev != "" {
		if sha, err = resolveOne(root, rev); err != nil {
			return nil, "", "", err
		}
	} else if sha, base, err = gitx.TrustedBase(root); err != nil {
		// Without a commit there is no committed policy either.
		return nil, "", "", nil
	}
	if _, ok, err := gitx.BlobAt(root, sha, policy.File); err != nil || !ok {
		return nil, sha, base, err
	}
	rules, err := policy.Load(root, sha)
	if err != nil {
		return nil, sha, base, err
	}
	return policy.RequiredChecks(rules), sha, base, nil
}

// trailGateCommand fails while the latest required eval for a name failed or
// was recorded at another head. A trail with no required evals passes, unless
// --strict asks for proof.
func trailGateCommand(repoPath *string, jsonOutput *bool) *cobra.Command {
	var strict bool
	var policyRev string
	cmd := &cobra.Command{
		Use:           "gate <trail>",
		Args:          cobra.ExactArgs(1),
		Short:         "Check that required evals pass at the current head",
		SilenceUsage:  true,
		SilenceErrors: true,
		Long: "Fail (exit status 2) while a required eval's latest result is failing or was recorded " +
			"at a different Git head. Optional evals and a trail with no required evals never fail the gate.\n\n" +
			"--strict asks for proof instead. It also requires every `require-check NAME` rule in " + policy.File + ", read from " +
			"the commit the branch started from, and passes only when each check passed on exactly the current commit. " +
			"Nothing required, a missing result, and a pass from a modified working tree all fail.",
		RunE: func(c *cobra.Command, args []string) error {
			if policyRev != "" && !strict {
				return errors.New("--policy-rev needs --strict")
			}
			root, err := initializedRoot(*repoPath)
			if err != nil {
				return err
			}
			e, err := engine.Open(root)
			if err != nil {
				return err
			}
			defer e.Close()
			if _, err := loadTrail(e, args[0]); err != nil {
				return err
			}
			evals, err := queryTrailEvals(e.DB.DB, args[0])
			if err != nil {
				return fmt.Errorf("reading trail evals: %w", err)
			}
			head, _ := gitx.Head(root)
			report := trailGateReport{TrailID: args[0], Head: head, Passed: true, Evals: []trailGateEval{}, Strict: strict}
			var required []string
			if strict {
				if required, report.PolicyRevision, report.PolicyBase, err = requiredChecks(root, policyRev); err != nil {
					return err
				}
			}
			for _, ev := range latestRequiredEvals(evals) {
				required = append(required, ev.Name)
				entry := trailGateEval{Name: ev.Name, Status: ev.Status, ExitCode: ev.ExitCode,
					DurationMS: ev.DurationMS, Head: ev.Head,
					Stale: ev.Head != head, Failing: ev.Status != "pass"}
				if entry.Stale || entry.Failing {
					report.Passed = false
				}
				report.Evals = append(report.Evals, entry)
			}
			verdict := verify.Evaluate(required, evalRuns(evals), head, verify.Options{CleanInput: true})
			report.State, report.Checks = verdict.State, verdict.Checks
			if strict {
				report.Passed = verdict.Verified
			}
			if *jsonOutput {
				err = json.NewEncoder(c.OutOrStdout()).Encode(report)
			} else if strict {
				err = writeStrictGate(c.OutOrStdout(), report)
			} else {
				err = writeTrailGate(c.OutOrStdout(), report)
			}
			if err != nil {
				return err
			}
			if !report.Passed {
				return trailGateExit{}
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&strict, "strict", false, "require proof that every required check passed on exactly this commit")
	cmd.Flags().StringVar(&policyRev, "policy-rev", "", "with --strict, read "+policy.File+" at this commit (default: where the branch started)")
	return cmd
}

func writeTrailGate(w io.Writer, report trailGateReport) error {
	var b strings.Builder
	state := "PASS"
	if !report.Passed {
		state = "FAIL"
	}
	fmt.Fprintf(&b, "Trail %s gate: %s at %s\n", report.TrailID, state, shortHead(report.Head))
	for _, entry := range report.Evals {
		var notes []string
		if entry.Failing {
			notes = append(notes, fmt.Sprintf("failing (exit %d)", entry.ExitCode))
		}
		if entry.Stale {
			notes = append(notes, fmt.Sprintf("stale: recorded at %s", shortHead(entry.Head)))
		}
		detail := strings.Join(notes, ", ")
		if detail == "" {
			detail = fmt.Sprintf("pass (exit %d, %dms)", entry.ExitCode, entry.DurationMS)
		}
		fmt.Fprintf(&b, "  %s: %s\n", entry.Name, detail)
	}
	if len(report.Evals) == 0 {
		b.WriteString("  No required evals, so nothing was verified. Use --strict to require proof.\n")
	}
	_, err := io.WriteString(w, b.String())
	return err
}

func writeStrictGate(w io.Writer, report trailGateReport) error {
	var b strings.Builder
	state := "VERIFIED"
	if !report.Passed {
		state = "NOT VERIFIED (" + string(report.State) + ")"
	}
	fmt.Fprintf(&b, "Trail %s gate: %s at %s\n", report.TrailID, state, shortHead(report.Head))
	for _, check := range report.Checks {
		fmt.Fprintf(&b, "  %s: %s\n", check.Name, check.Reason)
		if check.Action != "" {
			fmt.Fprintf(&b, "    next: %s\n", check.Action)
		}
	}
	if report.State == verify.Unconfigured {
		fmt.Fprintf(&b, "  No check is required, so nothing was verified.\n    next: add `require-check NAME` to %s on the base branch, or record one with `trace trail eval`\n", policy.File)
	}
	if report.PolicyRevision != "" && report.PolicyBase == "" {
		fmt.Fprintf(&b, "  Required checks were read at %s.\n", shortHead(report.PolicyRevision))
	} else if report.PolicyRevision != "" {
		fmt.Fprintf(&b, "  Required checks were read at %s, where this branch left %s.\n", shortHead(report.PolicyRevision), report.PolicyBase)
	}
	_, err := io.WriteString(w, b.String())
	return err
}
