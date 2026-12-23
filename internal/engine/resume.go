package engine

import (
	"cmp"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/UseTrace-SI/trace-cli/internal/adapters"
	"github.com/UseTrace-SI/trace-cli/internal/attribution"
	"github.com/UseTrace-SI/trace-cli/internal/event"
)

// ResumePoint is where recorded work is continued.
type ResumePoint struct {
	Step int64
	// Session is set when the work of a session is continued, not a step that
	// was asked for. Step is then its latest one or, when the session has none
	// yet, the one before it began.
	Session string
}

// resumeSession finds where a session is continued.
func (e *Engine) resumeSession(session string) (ResumePoint, error) {
	var step sql.NullInt64
	err := e.DB.QueryRow(`SELECT CASE WHEN EXISTS(SELECT 1 FROM turns WHERE session_id=?1) THEN COALESCE(
			(SELECT MAX(k.seq) FROM keyframes k JOIN turns t ON t.id=k.turn_id WHERE t.session_id=?1),
			(SELECT MAX(k.seq) FROM keyframes k WHERE k.created_at<=(SELECT MIN(started_at) FROM turns WHERE session_id=?1)),
			(SELECT MIN(k.seq) FROM keyframes k)) END`, session).Scan(&step)
	if err != nil {
		return ResumePoint{}, fmt.Errorf("finding session step: %w", err)
	}
	if !step.Valid {
		return ResumePoint{}, fmt.Errorf("session %s has no recorded steps", session)
	}
	return ResumePoint{Step: step.Int64, Session: session}, nil
}

// UnfinishedTurn is a request whose end was never recorded: its agent was
// stopped, or it is still running.
type UnfinishedTurn struct {
	TurnID    string `json:"turn_id"`
	Prompt    string `json:"prompt"`
	StartedAt int64  `json:"started_at"`
	// Finished is set when the agent's own session file shows that it did
	// finish: only the report of the end is missing.
	Finished bool `json:"finished"`
	// response is what the agent wrote so far.
	response string
}

func (e *Engine) unfinishedTurn(session string) (*UnfinishedTurn, error) {
	var t UnfinishedTurn
	var agent, path, state string
	var offset int64
	err := e.DB.QueryRow(`SELECT t.id,COALESCE(t.prompt,''),t.started_at,COALESCE(t.reasoning,''),s.agent,COALESCE(o.path,''),COALESCE(o.offset,0),COALESCE(o.last_entry_id,'')
		FROM turns t JOIN sessions s ON s.id=t.session_id LEFT JOIN transcript_offsets o ON o.session_id=s.id
		WHERE t.session_id=? AND t.ended_at IS NULL ORDER BY t.started_at DESC,t.id DESC LIMIT 1`, session).
		Scan(&t.TurnID, &t.Prompt, &t.StartedAt, &t.response, &agent, &path, &offset, &state)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("finding the unfinished turn: %w", err)
	}
	if transcript, ok := transcriptReader(event.Event{Agent: agent, TranscriptPath: path}); ok {
		var turn adapters.TranscriptTurn
		if cursor, ok := transcript.(adapters.CursorTranscriptReader); ok {
			turn, _, _ = cursor.ReadTranscriptCursor(path, offset, 0, state, e.Root)
		} else {
			turn, _ = transcript.ReadTranscript(path, offset, 0, e.Root)
		}
		t.Finished = turn.Finished
		t.Prompt = cmp.Or(t.Prompt, turn.Prompt)
		t.response = mergeTurnContext(t.response, turn.Reasoning)
	}
	t.Prompt, t.response = e.Redactor.Text(t.Prompt), e.Redactor.Text(t.response)
	return &t, nil
}

// changedBy says for each file who changed it after a time, as far as that is
// recorded.
func (e *Engine) changedBy(after int64, unfinished *UnfinishedTurn) (map[string]string, error) {
	rows, err := e.DB.Query(`SELECT o.path,o.source,COALESCE(o.turn_id,''),COALESCE(s.agent,''),
			COALESCE((SELECT MIN(seq) FROM keyframes WHERE turn_id=o.turn_id),0),
			EXISTS(SELECT 1 FROM ops r WHERE r.turn_id=o.turn_id AND r.path=o.path AND r.source='`+attribution.SourceTool+`')
		FROM ops o LEFT JOIN turns t ON t.id=o.turn_id LEFT JOIN sessions s ON s.id=t.session_id
		WHERE o.at>? AND o.path<>'' AND (o.source='`+attribution.SourceUnrecorded+`' OR o.before_hash IS NOT NULL OR o.after_hash IS NOT NULL)
		ORDER BY o.at,o.id`, after)
	if err != nil {
		return nil, fmt.Errorf("finding who changed files after the step: %w", err)
	}
	defer rows.Close()
	who := map[string]map[string]bool{}
	for rows.Next() {
		var path, source, turn, agent string
		var step int64
		var named bool
		if err := rows.Scan(&path, &source, &turn, &agent, &step, &named); err != nil {
			return nil, fmt.Errorf("reading who changed files after the step: %w", err)
		}
		var by string
		switch {
		case turn != "" && unfinished != nil && turn == unfinished.TurnID && named:
			by = "the unfinished request"
		case turn != "" && unfinished != nil && turn == unfinished.TurnID:
			by = "changed while the unfinished request was open"
		case step > 0:
			by = fmt.Sprintf("%s in step %d", agent, step)
		case turn != "":
			by = agent + ", in a turn that is still open"
		case source == attribution.SourceUnwatched:
			by = "changed while Trace was not running"
		case source == attribution.SourceUnreported:
			by = "changed during a turn, but not by a reported tool call"
		default:
			by = "changed outside every recorded turn"
		}
		if who[path] == nil {
			who[path] = map[string]bool{}
		}
		who[path][by] = true
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("reading who changed files after the step: %w", err)
	}
	out := make(map[string]string, len(who))
	for path, names := range who {
		out[path] = strings.Join(slices.Sorted(maps.Keys(names)), "; ")
	}
	return out, nil
}
