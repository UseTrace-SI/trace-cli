package engine

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/UseTrace-SI/trace-cli/internal/event"
)

// abandoned is how long a turn can go without a sign of its agent before it is
// over. An agent that was killed reports nothing. One that has waited so long
// for its user begins another turn when it goes on.
const abandoned = 24 * 60 * 60_000 // milliseconds

// lastSign is when a turn's agent was last heard of: it called a tool or
// received or wrote a message.
func (e *Engine) lastSign(turn string) (int64, error) {
	var at int64
	err := e.DB.QueryRow(`SELECT MAX(started_at,
			COALESCE((SELECT MAX(end_ms) FROM spans WHERE turn_id=t.id AND operation='execute_tool'),0),
			COALESCE((SELECT MAX(at) FROM messages WHERE turn_id=t.id),0)) FROM turns t WHERE id=?`, turn).Scan(&at)
	if err != nil {
		return 0, fmt.Errorf("finding the last sign of a turn: %w", err)
	}
	return at, nil
}

// finishOpenTurn ends the turn that a session has open, if any. Nobody
// reported its end: it was at the given time at the latest. If the agent's
// session file shows an earlier one, that counts. Without it, a change in the
// meantime could still be the agent's.
func (e *Engine) finishOpenTurn(ctx context.Context, session string, at int64) error {
	ev := event.Event{Kind: event.SessionEnd, At: at}
	err := e.DB.QueryRowContext(ctx, `SELECT s.agent,COALESCE(s.agent_sid,''),COALESCE((SELECT path FROM transcript_offsets WHERE session_id=s.id),'')
		FROM sessions s JOIN turns t ON t.session_id=s.id WHERE s.id=? AND t.ended_at IS NULL ORDER BY t.started_at DESC LIMIT 1`, session).
		Scan(&ev.Agent, &ev.AgentSessionID, &ev.TranscriptPath)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("reading session %s: %w", session, err)
	}
	return e.finishTurn(ev, TagInterrupted)
}

// EndUnfinishedTurn ends a session's open turn when the work goes on without
// its agent.
func (e *Engine) EndUnfinishedTurn(ctx context.Context, session string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.endTurnsHere(ctx, []string{session}, time.Now().UnixMilli())
}

// endTurnsHere ends the open turns of sessions in a process that has not
// recorded them. It has to learn first what the recorder knows, and what has
// changed since: all of that would be credited to the turns.
func (e *Engine) endTurnsHere(ctx context.Context, sessions []string, at int64) error {
	known := false
	for _, session := range sessions {
		var open bool
		if err := e.DB.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM turns WHERE session_id=? AND ended_at IS NULL)", session).Scan(&open); err != nil {
			return fmt.Errorf("finding the unfinished turn: %w", err)
		}
		if !open {
			continue
		}
		if !known {
			if err := e.catchUp(); err != nil {
				return err
			}
			known = true
		}
		if err := e.finishOpenTurn(ctx, session, at); err != nil {
			return err
		}
	}
	return nil
}

// endAbandonedTurns ends the turns nothing has been heard of for a long time.
// Until then a change that nobody reported could be theirs.
func (e *Engine) endAbandonedTurns(now int64) error {
	sessions, err := e.sessionIDs(`SELECT s.id FROM sessions s JOIN turns t ON t.session_id=s.id
		WHERE s.worktree=?1 AND t.ended_at IS NULL AND t.started_at<?2
			AND NOT EXISTS(SELECT 1 FROM spans WHERE turn_id=t.id AND operation='execute_tool' AND end_ms>=?2)
			AND NOT EXISTS(SELECT 1 FROM messages WHERE turn_id=t.id AND at>=?2) ORDER BY t.started_at`, e.Root, now-abandoned)
	if err != nil {
		return err
	}
	for _, session := range sessions {
		if err := e.finishOpenTurn(context.Background(), session, now); err != nil {
			return err
		}
	}
	return nil
}
