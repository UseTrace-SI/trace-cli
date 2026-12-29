// Package checks reads the results of the commands that `trace trail eval`
// ran. Each is a piece of evidence about one commit: rows are added and never
// changed.
package checks

import (
	"context"
	"database/sql"
	"fmt"
	"slices"

	"github.com/UseTrace-SI/trace-cli/internal/relevant"
	"github.com/UseTrace-SI/trace-cli/internal/testreport"
	"github.com/UseTrace-SI/trace-cli/internal/verify"
)

// Eval is one run of a command. A new run never changes an earlier row: the
// gate reads the latest required one of each name.
type Eval struct {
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
	// Tests counts the single tests that its reports gave, and Results holds
	// them, as testreport.Pack wrote them.
	Tests   *testreport.Counts `json:"tests,omitempty"`
	Results string             `json:"-"`
}

// Columns of trail_evals, in the order of the fields.
const Columns = `id,trail_id,name,status,exit_code,duration_ms,command,head,step,required,created_at,input_state,results`

// Querier reads history.
type Querier interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

// EvalSource returns a fixed SQL source for reading evals. Read-only sessions
// can open a 0.0.3 database without the migrations that add input_state (32)
// and results (34). Use the same empty defaults as the migrations. An empty
// input_state cannot certify that a passing run covered the committed files.
func EvalSource(ctx context.Context, db Querier) (string, error) {
	var version int
	if err := db.QueryRowContext(ctx, "SELECT max(version) FROM schema_version").Scan(&version); err != nil {
		return "", fmt.Errorf("reading eval schema: %w", err)
	}
	switch {
	case version < 32:
		return "(SELECT *, '' AS input_state, '' AS results FROM trail_evals)", nil
	case version < 34:
		return "(SELECT *, '' AS results FROM trail_evals)", nil
	default:
		return "trail_evals", nil
	}
}

// List returns a trail's evals, oldest first, or those of all trails when
// trailID is empty.
func List(ctx context.Context, db Querier, trailID string) ([]Eval, error) {
	source, err := EvalSource(ctx, db)
	if err != nil {
		return nil, err
	}
	rows, err := db.QueryContext(ctx, `SELECT `+Columns+` FROM `+source+` WHERE ?='' OR trail_id=? ORDER BY created_at,id`, trailID, trailID)
	if err != nil {
		return nil, fmt.Errorf("reading evals: %w", err)
	}
	defer rows.Close()
	evals := []Eval{}
	for rows.Next() {
		var e Eval
		if err := rows.Scan(&e.ID, &e.TrailID, &e.Name, &e.Status, &e.ExitCode, &e.DurationMS,
			&e.Command, &e.Head, &e.Step, &e.Required, &e.CreatedAt, &e.InputState, &e.Results); err != nil {
			return nil, fmt.Errorf("reading evals: %w", err)
		}
		evals = append(evals, e)
	}
	return evals, rows.Err()
}

// Runs turns evals into verification evidence, oldest first. An optional eval
// says nothing about a check that was also recorded as required: it would
// otherwise replace the result of the required one.
func Runs(evals []Eval) []verify.Run {
	required := map[string]bool{}
	for _, ev := range evals {
		required[ev.Name] = required[ev.Name] || ev.Required
	}
	runs := []verify.Run{}
	for i, ev := range evals {
		if required[ev.Name] && !ev.Required {
			continue
		}
		result := verify.Failed
		if ev.Status == "pass" {
			result = verify.Passed
		}
		exit := ev.ExitCode
		runs = append(runs, verify.Run{ID: ev.ID, Name: ev.Name, Result: result, Revision: ev.Head, Producer: "trace-eval",
			Input: verify.Input(ev.InputState), Order: int64(i), StartedAt: ev.CreatedAt - ev.DurationMS, CompletedAt: ev.CreatedAt, ExitCode: &exit})
	}
	return runs
}

// maxOlderRuns bounds how many runs of other commits are read, to say where a
// test last passed.
const maxOlderRuns = 20

// TestRuns lists the evals that left test reports, oldest first, and those
// that failed without one. Of other commits it reads only the newest.
func TestRuns(evals []Eval, head string) ([]relevant.Run, error) {
	var runs []relevant.Run
	older := 0
	for _, ev := range slices.Backward(evals) {
		if ev.Head != head {
			if older++; ev.Results == "" || older > maxOlderRuns {
				continue
			}
		} else if ev.Results == "" && ev.Status != "fail" {
			continue
		}
		reports, err := testreport.Unpack(ev.Results)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", ev.Name, err)
		}
		runs = append(runs, relevant.Run{Name: ev.Name, Revision: ev.Head, Input: verify.Input(ev.InputState), At: ev.CreatedAt, Reports: reports})
	}
	slices.Reverse(runs)
	return runs, nil
}
