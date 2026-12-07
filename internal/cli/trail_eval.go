package cli

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"github.com/UseTrace-SI/trace-cli/internal/engine"
	"github.com/UseTrace-SI/trace-cli/internal/gitx"
	"github.com/UseTrace-SI/trace-cli/internal/id"
	"github.com/UseTrace-SI/trace-cli/internal/oplog"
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
}

const trailEvalColumns = `id,trail_id,name,status,exit_code,duration_ms,command,head,step,required,created_at`

// queryTrailEvals lists a trail's evidence oldest first.
func queryTrailEvals(db *sql.DB, trailID string) ([]trailEval, error) {
	rows, err := db.Query(`SELECT `+trailEvalColumns+` FROM trail_evals WHERE trail_id=? ORDER BY created_at,id`, trailID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	evals := []trailEval{}
	for rows.Next() {
		var e trailEval
		if err := rows.Scan(&e.ID, &e.TrailID, &e.Name, &e.Status, &e.ExitCode, &e.DurationMS,
			&e.Command, &e.Head, &e.Step, &e.Required, &e.CreatedAt); err != nil {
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
	var optional bool
	cmd := &cobra.Command{
		Use:           "eval <trail> --name NAME [--optional] -- COMMAND [ARG...]",
		Short:         "Run a command and attach its pass/fail result to a trail",
		SilenceUsage:  true,
		SilenceErrors: true,
		Long: "Run COMMAND and append its pass/fail result, exit code and duration to the trail. " +
			"Nothing is overwritten, and the trail's step range is not changed. The record is linked " +
			"to the current Git head, so `trail gate` can tell evidence for another head from this one. " +
			"The command's exit status is returned after the result is recorded.",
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
			command := e.Redactor.Text(strings.Join(commandArgs, " "))
			evalName := e.Redactor.Text(name)

			process := exec.CommandContext(c.Context(), commandArgs[0], commandArgs[1:]...)
			process.Dir = root
			process.Stdin = c.InOrStdin()
			if *jsonOutput {
				// Keep stdout machine-readable; the command's own output
				// still reaches the user on stderr.
				process.Stdout = c.ErrOrStderr()
			} else {
				process.Stdout = c.OutOrStdout()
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
			evalID, err := id.New()
			if err != nil {
				return err
			}
			now := time.Now().UnixMilli()
			record := trailEval{ID: evalID, TrailID: trailID, Name: evalName, Status: status, ExitCode: exitCode,
				DurationMS: duration, Command: command, Head: head, Step: trail.HeadStep, Required: !optional, CreatedAt: now}
			tx, err := e.DB.Begin()
			if err != nil {
				return err
			}
			defer tx.Rollback()
			before, err := oplog.SnapshotRow(c.Context(), tx, "trail_evals", map[string]any{"id": evalID})
			if err != nil {
				return err
			}
			if _, err := tx.Exec(`INSERT INTO trail_evals(`+trailEvalColumns+`) VALUES(?,?,?,?,?,?,?,?,?,?,?)`,
				record.ID, record.TrailID, record.Name, record.Status, record.ExitCode, record.DurationMS,
				record.Command, record.Head, record.Step, record.Required, record.CreatedAt); err != nil {
				return fmt.Errorf("recording eval: %w", err)
			}
			after, err := oplog.SnapshotRow(c.Context(), tx, "trail_evals", map[string]any{"id": evalID})
			if err != nil {
				return err
			}
			if err := recordChanges(c.Context(), tx, "trail eval", "eval "+evalName+" "+status,
				[]oplog.RowChange{oplog.Change("trail_evals", []string{"id"}, before, after)}); err != nil {
				return err
			}
			if err := tx.Commit(); err != nil {
				return err
			}
			if *jsonOutput {
				if err := json.NewEncoder(c.OutOrStdout()).Encode(record); err != nil {
					return err
				}
			} else if _, err := fmt.Fprintf(c.OutOrStdout(), "Eval %s: %s (exit %d, %dms) at %s\n",
				record.Name, record.Status, record.ExitCode, record.DurationMS, shortHead(record.Head)); err != nil {
				return err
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
	return cmd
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
				if _, err := fmt.Fprintf(c.OutOrStdout(), "%s  %-16s %-4s exit=%-3d %5dms  %s  %s  %s\n",
					time.UnixMilli(ev.CreatedAt).UTC().Format(time.RFC3339), ev.Name, ev.Status, ev.ExitCode,
					ev.DurationMS, shortHead(ev.Head), required, ev.Command); err != nil {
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
	TrailID string          `json:"trail_id"`
	Head    string          `json:"head,omitempty"`
	Passed  bool            `json:"passed"`
	Evals   []trailGateEval `json:"evals"`
}

// trailGateExit reports a failed gate with exit status 2, like the review
// severity gate. Its message is not printed: the report already says why.
type trailGateExit struct{}

func (trailGateExit) Error() string { return "trail gate failed" }

// trailGateCommand fails while the latest required eval for a name failed or
// was recorded at another head. A trail with no required evals passes.
func trailGateCommand(repoPath *string, jsonOutput *bool) *cobra.Command {
	return &cobra.Command{
		Use:           "gate <trail>",
		Args:          cobra.ExactArgs(1),
		Short:         "Check that required evals pass at the current head",
		SilenceUsage:  true,
		SilenceErrors: true,
		Long: "Fail (exit status 2) while a required eval's latest result is failing or was recorded " +
			"at a different Git head. Optional evals and a trail with no required evals never fail the gate.",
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
			head, _ := gitx.Head(root)
			report := trailGateReport{TrailID: args[0], Head: head, Passed: true, Evals: []trailGateEval{}}
			for _, ev := range latestRequiredEvals(evals) {
				entry := trailGateEval{Name: ev.Name, Status: ev.Status, ExitCode: ev.ExitCode,
					DurationMS: ev.DurationMS, Head: ev.Head,
					Stale: ev.Head != head, Failing: ev.Status != "pass"}
				if entry.Stale || entry.Failing {
					report.Passed = false
				}
				report.Evals = append(report.Evals, entry)
			}
			if *jsonOutput {
				if err := json.NewEncoder(c.OutOrStdout()).Encode(report); err != nil {
					return err
				}
			} else {
				state := "PASS"
				if !report.Passed {
					state = "FAIL"
				}
				if _, err := fmt.Fprintf(c.OutOrStdout(), "Trail %s gate: %s at %s\n", report.TrailID, state, shortHead(report.Head)); err != nil {
					return err
				}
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
					if _, err := fmt.Fprintf(c.OutOrStdout(), "  %s: %s\n", entry.Name, detail); err != nil {
						return err
					}
				}
			}
			if !report.Passed {
				return trailGateExit{}
			}
			return nil
		},
	}
}
