package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/UseTrace-SI/trace-cli/internal/engine"
	"github.com/UseTrace-SI/trace-cli/internal/evidence"
	"github.com/UseTrace-SI/trace-cli/internal/gitx"
	"github.com/UseTrace-SI/trace-cli/internal/notesig"
	"github.com/UseTrace-SI/trace-cli/internal/oplog"
	"github.com/UseTrace-SI/trace-cli/internal/share"
	"github.com/UseTrace-SI/trace-cli/internal/textutil"
)

// noFinding is the error for a finding that this computer does not know.
type noFinding struct{ trail, finding string }

func (n noFinding) Error() string {
	return fmt.Sprintf("finding %s not found in trail %s", n.finding, n.trail)
}

// knownFinding reads a finding and what everybody said about it. Its trail
// need not be here.
func knownFinding(ctx context.Context, e *engine.Engine, trailID, findingID string) (trailFinding, share.Finding, error) {
	trust, _ := notesig.TeamTrust(e.Root)
	states, err := evidence.NewReader(e.DB, trust).Findings(ctx, evidence.Subject(trailID, findingID))
	if err != nil {
		return trailFinding{}, share.Finding{}, err
	}
	known := share.Finding{History: []share.Version{}}
	if len(states) > 0 {
		known = share.NewFinding(states[0], trust)
	}
	f, err := loadTrailFinding(e.DB.DB, trailID, findingID)
	var none noFinding
	if errors.As(err, &none) && len(states) > 0 {
		shown := states[0].Shown
		f = trailFinding{FindingID: findingID, Severity: known.Severity, Summary: cmp.Or(known.Title, "(title not shared)"), File: known.File, Line: known.Line, Status: known.Status,
			ReviewHead: shown.Revision, Rule: textutil.Printable(shown.Finding.Rule), Agent: known.Reviewer, ClosedHead: shown.Finding.ClosedRevision, Reason: textutil.Printable(shown.Finding.Reason)}
		err = nil
	}
	return f, known, err
}

// setFindingStatus closes a finding, noting why and at which commit, or opens
// it again. When the trail is not here, the finding came from somebody else
// and this computer adds its word about it to the shared evidence.
func setFindingStatus(ctx context.Context, e *engine.Engine, action, status, trailID, findingID, reason string) (trailFindingLifecycle, error) {
	done := trailFindingLifecycle{TrailID: trailID, FindingID: findingID, Status: status, Reason: e.Redactor.Text(reason)}
	if status != "open" {
		done.ClosedHead, _ = gitx.Head(e.Root) // there may be no commit yet
	}
	tx, err := e.DB.BeginTx(ctx, nil)
	if err != nil {
		return done, err
	}
	defer tx.Rollback()
	key := map[string]any{"trail_id": trailID, "finding_id": findingID}
	before, err := oplog.SnapshotRow(ctx, tx, "trail_findings", key)
	if err != nil {
		return done, err
	}
	if !before.Exists {
		if err := answerFinding(ctx, tx, e.Root, &done); err != nil {
			return done, err
		}
		if !done.Changed {
			return done, nil
		}
		if _, err := oplog.Record(ctx, tx, oplog.Input{Command: "trail finding " + action, Kind: "evidence",
			Summary: "finding " + findingID + " in " + trailID + ", reported by somebody else: " + done.PreviousStatus + " -> " + status}); err != nil {
			return done, err
		}
		return done, tx.Commit()
	}
	done.PreviousStatus = snapshotStringColumn(before, "status")
	if done.PreviousStatus == status && (done.Reason == "" || done.Reason == snapshotStringColumn(before, "reason")) {
		done.Unchanged = true
		return done, nil
	}
	trailKey := map[string]any{"id": trailID}
	beforeTrail, err := oplog.SnapshotRow(ctx, tx, "trails", trailKey)
	if err != nil {
		return done, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE trail_findings SET status=?1, reason=?2, closed_head=?3,
		addressed_head=CASE ?1 WHEN 'open' THEN '' ELSE addressed_head END, addressed_at=CASE ?1 WHEN 'open' THEN 0 ELSE addressed_at END
		WHERE trail_id=?4 AND finding_id=?5`, status, done.Reason, done.ClosedHead, trailID, findingID); err != nil {
		return done, fmt.Errorf("updating finding: %w", err)
	}
	if _, err := tx.ExecContext(ctx, "UPDATE trails SET updated_at=? WHERE id=?", time.Now().UnixMilli(), trailID); err != nil {
		return done, fmt.Errorf("updating trail: %w", err)
	}
	after, err := oplog.SnapshotRow(ctx, tx, "trail_findings", key)
	if err != nil {
		return done, err
	}
	afterTrail, err := oplog.SnapshotRow(ctx, tx, "trails", trailKey)
	if err != nil {
		return done, err
	}
	if err := recordChanges(ctx, tx, "trail finding "+action, "finding "+findingID+" in "+trailID+": "+done.PreviousStatus+" -> "+status, []oplog.RowChange{
		oplog.Change("trail_findings", []string{"trail_id", "finding_id"}, before, after),
		oplog.Change("trails", []string{"id"}, beforeTrail, afterTrail),
	}); err != nil {
		return done, err
	}
	done.Changed = true
	return done, tx.Commit()
}

// answerFinding says something about a finding that somebody else reported.
func answerFinding(ctx context.Context, tx evidence.Execer, root string, done *trailFindingLifecycle) error {
	trust, _ := notesig.TeamTrust(root)
	states, err := evidence.NewReader(tx, trust).Findings(ctx, evidence.Subject(done.TrailID, done.FindingID))
	if err != nil {
		return err
	}
	if len(states) == 0 {
		return noFinding{done.TrailID, done.FindingID}
	}
	s := states[0]
	done.PreviousStatus = s.Shown.Finding.Status
	if s.Open == (done.Status == "open") && done.PreviousStatus == done.Status && (done.Reason == "" || done.Reason == s.Shown.Finding.Reason) {
		done.Unchanged = true
		return nil
	}
	f := *s.Shown.Finding
	f.Status, f.Reason, f.ClosedRevision, f.After = done.Status, done.Reason, done.ClosedHead, s.Latest()
	if len(f.After) > evidence.MaxIDs {
		return errors.New("the finding has too many versions that nobody has seen")
	}
	_, err = evidence.Add(ctx, tx, evidence.Statement{Kind: evidence.Finding, Revision: s.Shown.Revision, PullRequest: s.Shown.PullRequest, Finding: &f}, time.Now())
	done.Changed = err == nil
	return err
}
