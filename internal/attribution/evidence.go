package attribution

import (
	"fmt"
	"slices"
)

// How a recorded file change was tied to its author, in ops.source. The file
// watcher and repository scans see that a file changed, never who changed it.
// The tool calls an agent reports say which changes are its own.
const (
	// SourceTool: a tool call of the turn named the file.
	SourceTool = "tool"
	// SourceCommand: the file changed while a command of the turn, or another
	// tool call that names no file, was running.
	SourceCommand = "command"
	// SourceTurn: the file changed while the turn was running and nothing more
	// is known. Either the turn has not ended, or its agent does not report
	// every tool call.
	SourceTurn = "turn"
	// SourceUnreported: the file changed while a turn was running, but no tool
	// call its agent reported accounts for it. Such a change has no turn.
	SourceUnreported = "unreported"
	// SourceUnwatched: the file changed while Trace was not running.
	SourceUnwatched = "unwatched"
	// SourceUnrecorded: Trace could not store the file's content before or
	// after the change.
	SourceUnrecorded = "unrecorded"
	// SourceWatcher: the file changed outside every turn. Trace 0.0.3 and
	// older also used it for changes inside one.
	SourceWatcher = "watcher"
)

// KindContested marks a change that two sessions could have made.
const KindContested = "contested"

// Evidence says how a line's change was tied to its author. It is separate
// from how well the line matched that change.
type Evidence string

const (
	// ByTool: a tool call of the turn named the file.
	ByTool Evidence = "tool"
	// ByCommand: it changed while a command of the turn was running.
	ByCommand Evidence = "command"
	// ByTurn: it changed while the turn was running.
	ByTurn Evidence = "turn"
	// ByNoTurn: it changed outside every recorded turn.
	ByNoTurn Evidence = "outside"
	// Contested: two sessions could have made the change.
	Contested Evidence = "contested"
	// Unreported: it changed while a turn was running that did not do it, as
	// far as its agent reported.
	Unreported Evidence = "unreported"
	// Unwatched: it changed while Trace was not running.
	Unwatched Evidence = "unwatched"
	// Unrecorded: it changed while Trace could not store the file.
	Unrecorded Evidence = "unrecorded"
)

var evidenceMessages = map[Evidence]string{
	ByCommand:  "changed while a command of this turn was running",
	ByTurn:     "changed while this turn was running; no tool call names the file",
	ByNoTurn:   "changed outside every recorded agent turn",
	Contested:  "more than one agent session was editing this file at that moment",
	Unreported: "changed while an agent turn was running, but no tool call it reported accounts for the change",
	Unwatched:  "changed while Trace was not running",
	Unrecorded: "changed while the file was too large or not readable, so Trace has no record of the change",
}

// Inferred reports whether the evidence ties a change to a turn only by when
// it was made.
func (e Evidence) Inferred() bool { return e == ByCommand || e == ByTurn }

// Reason says in words what the evidence shows. It is empty when a tool call
// of the turn named the file.
func (e Evidence) Reason() string { return evidenceMessages[e] }

func (e Evidence) known() bool {
	_, ok := evidenceMessages[e]
	return ok || e == ByTool || e == ""
}

// Candidate is a turn that could have made a change. Nothing shows that it did.
type Candidate struct {
	TurnID string `json:"turn_id"`
	Step   int64  `json:"step,omitempty"`
	Agent  string `json:"agent,omitempty"`
	Model  string `json:"model,omitempty"`
}

const maxCandidateTurns = 5

// evidence reads what is known about who made a change.
func (ch change) evidence() Evidence {
	switch {
	case ch.kind == KindContested:
		return Contested
	case ch.source == SourceUnrecorded:
		return Unrecorded
	case ch.turnID == "" && ch.source == SourceUnreported:
		return Unreported
	case ch.turnID == "" && ch.source == SourceUnwatched:
		return Unwatched
	case ch.turnID == "":
		return ByNoTurn
	case ch.source == SourceCommand:
		return ByCommand
	case ch.source == SourceTurn, ch.source == SourceWatcher && !ch.reported:
		return ByTurn
	}
	return ByTool
}

// candidates lists the turns that could have made a change whose author is not
// known: those running at the time or, when two sessions reported the file,
// theirs.
func (w *walker) candidates(ch change, evidence Evidence) ([]string, error) {
	var query string
	var args []any
	switch evidence {
	case Contested:
		query = `SELECT DISTINCT turn_id FROM ops WHERE path=? AND source='` + SourceTool + `' AND turn_id IS NOT NULL
			AND at BETWEEN ?-10000 AND ?+10000 LIMIT ?`
		args = []any{ch.path, ch.at, ch.at, maxCandidateTurns}
	case Unreported, Unwatched, Unrecorded:
		query = `SELECT t.id FROM sessions s JOIN turns t ON t.session_id=s.id
			WHERE s.worktree=? AND (s.ended_at IS NULL OR s.ended_at>=?) AND t.started_at<=? AND (t.ended_at IS NULL OR t.ended_at>=?)
			ORDER BY t.started_at DESC LIMIT ?`
		args = []any{w.root, ch.at, ch.at, ch.at, maxCandidateTurns}
	default:
		return nil, nil
	}
	rows, err := w.db.Query(query, args...)
	if err != nil {
		return nil, fmt.Errorf("finding possible origins: %w", err)
	}
	defer rows.Close()
	var turns []string
	if ch.turnID != "" {
		turns = append(turns, ch.turnID)
	}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("reading possible origins: %w", err)
		}
		if !slices.Contains(turns, id) {
			turns = append(turns, id)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("reading possible origins: %w", err)
	}
	return turns, nil
}
