package cli

import (
	"context"
	"time"

	"github.com/UseTrace-SI/trace-cli/internal/brief"
	"github.com/UseTrace-SI/trace-cli/internal/companions"
	"github.com/UseTrace-SI/trace-cli/internal/engine"
)

// writeBrief writes .trace/brief.md with the last handoff's todos and, when
// Trace Brain is installed and indexed, recorded decisions about recently
// changed files.
func writeBrief(ctx context.Context, e *engine.Engine, root string) error {
	now := time.Now()
	var x brief.Extras
	var step int64
	if err := e.DB.QueryRowContext(ctx, `SELECT COALESCE(MAX(k.seq),0) FROM keyframes k JOIN turns t ON t.id=k.turn_id
		WHERE t.ended_at IS NOT NULL`).Scan(&step); err == nil && step > 0 {
		if h, err := e.Handoff(step, 0); err == nil {
			x.Todos = h.Todos
		}
	}
	x.Decisions = func(query string) []brief.Decision {
		found, state := companions.DecisionsForReview(ctx, root, query, now, time.Time{})
		if state.Status != "ready" {
			return nil
		}
		out := make([]brief.Decision, 0, len(found.Claims))
		for _, c := range found.Claims {
			out = append(out, brief.Decision{ID: c.ID, Subject: c.Subject, Predicate: c.Predicate, Object: c.Object})
		}
		return out
	}
	text, err := brief.Build(e.DB, e.Redactor, now, x)
	if err != nil {
		return err
	}
	return brief.Write(root, text)
}
