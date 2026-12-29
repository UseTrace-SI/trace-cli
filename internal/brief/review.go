package brief

import (
	"context"
	"errors"

	"github.com/UseTrace-SI/trace-cli/internal/checks"
	"github.com/UseTrace-SI/trace-cli/internal/gitx"
	"github.com/UseTrace-SI/trace-cli/internal/verify"
)

type Finding struct {
	TrailID  string `json:"trail_id"`
	ID       string `json:"finding_id"`
	Severity string `json:"severity"`
	Summary  string `json:"summary"`
	Path     string `json:"path,omitempty"`
	Line     int    `json:"line,omitempty"`
	Head     string `json:"head,omitempty"`
}

type Check struct {
	TrailID  string       `json:"trail_id"`
	Name     string       `json:"name"`
	Head     string       `json:"head,omitempty"`
	State    verify.State `json:"state"`
	Reason   string       `json:"reason"`
	At       int64        `json:"at"`
	Required bool         `json:"required"`
}

// review keeps open findings and local checks separate from historical
// requests. Their scope is the repository now, even for a brief at an old step.
func (r reader) review(ctx context.Context, out *Report) error {
	rows, err := r.tx.QueryContext(ctx, `SELECT trail_id,finding_id,severity,summary,COALESCE(file,''),COALESCE(line,0),review_head
		FROM trail_findings WHERE status='open'
		ORDER BY CASE severity WHEN 'critical' THEN 0 WHEN 'high' THEN 1 WHEN 'medium' THEN 2 WHEN 'low' THEN 3 ELSE 4 END,
		rowid DESC LIMIT ?`, maxItems+1)
	if err != nil {
		return err
	}
	for rows.Next() {
		if len(out.Findings) == maxItems {
			out.MoreFindings = true
			break
		}
		var f Finding
		if err := rows.Scan(&f.TrailID, &f.ID, &f.Severity, &f.Summary, &f.Path, &f.Line, &f.Head); err != nil {
			rows.Close()
			return err
		}
		if f.Path != "" && !r.visible(f.Path) {
			// The summary itself can name the excluded file or quote its contents.
			f.Path, f.Line, f.Summary = "", 0, "Finding on an excluded path"
		}
		if !gitx.ValidSHA(f.Head) {
			f.Head = ""
		}
		f.Summary = clean(r.red, f.Summary, 180)
		f.TrailID, f.ID, f.Severity = clean(r.red, f.TrailID, 100), clean(r.red, f.ID, 100), clean(r.red, f.Severity, 20)
		out.Findings = append(out.Findings, f)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}

	// Within each trail and check, prefer required runs and then the latest
	// attempt on HEAD. Apply the limit only after surfacing current failures
	// and uncertain inputs, so a series of new passes cannot hide a failure.
	source, err := checks.EvalSource(ctx, r.tx)
	if err != nil {
		return err
	}
	rows, err = r.tx.QueryContext(ctx, `SELECT trail_id,name,head,status,required,created_at,input_state
		FROM (SELECT trail_id,name,head,status,required,created_at,input_state,id,
		row_number() OVER (PARTITION BY trail_id,name ORDER BY required DESC,(head=?1 AND head<>'') DESC,created_at DESC,id DESC) AS n
		FROM `+source+`) WHERE n=1
		ORDER BY (head=?1 AND head<>'') DESC, (status<>'pass') DESC, (input_state<>'clean') DESC,
			required DESC,created_at DESC,id DESC LIMIT ?2`,
		out.Checkout.Head, maxItems+1)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		if len(out.Checks) == maxItems {
			out.MoreChecks = true
			break
		}
		var ev checks.Eval
		if err := rows.Scan(&ev.TrailID, &ev.Name, &ev.Head, &ev.Status, &ev.Required, &ev.CreatedAt, &ev.InputState); err != nil {
			return err
		}
		if !gitx.ValidSHA(ev.Head) {
			ev.Head = ""
		}
		run := checks.Runs([]checks.Eval{ev})
		v := verify.Evaluate([]string{ev.Name}, run, out.Checkout.Head, verify.Options{CleanInput: true})
		out.Checks = append(out.Checks, Check{
			TrailID: clean(r.red, ev.TrailID, 100), Name: clean(r.red, ev.Name, 100), Head: ev.Head,
			State: v.State, Reason: clean(r.red, v.Checks[0].Reason, 180), At: ev.CreatedAt, Required: ev.Required,
		})
	}
	return rows.Err()
}
