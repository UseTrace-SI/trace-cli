package engine

import (
	"fmt"

	"github.com/UseTrace-SI/trace-cli/internal/attribution"
)

// Gaps counts what a recording is known to be missing.
type Gaps struct {
	// Prompts are turns whose prompt was never reported. A subagent has none.
	Prompts int `json:"turns_without_prompt"`
	// Unwatched are files that changed while Trace was not running.
	Unwatched int `json:"files_changed_while_not_running"`
	// Unreported are files that changed during a turn although no tool call
	// its agent reported accounts for it.
	Unreported int `json:"files_changed_without_a_tool_call"`
	// Contested are files that two sessions could have changed.
	Contested int `json:"files_changed_by_either_of_two_sessions"`
	// Unstored are files that Trace could not store: too large or unreadable.
	Unstored int `json:"files_not_stored"`
}

// Gaps counts what the recording since a time, in Unix milliseconds, misses.
func (e *Engine) Gaps(since int64) (Gaps, error) {
	var g Gaps
	err := e.DB.QueryRow(`SELECT
			(SELECT COUNT(*) FROM turns t JOIN sessions s ON s.id=t.session_id
				WHERE t.started_at>=?1 AND COALESCE(t.prompt,'')='' AND COALESCE(s.parent_session_id,'')=''),
			COUNT(DISTINCT CASE WHEN source='`+attribution.SourceUnwatched+`' THEN path END),
			COUNT(DISTINCT CASE WHEN source='`+attribution.SourceUnreported+`' THEN path END),
			COUNT(DISTINCT CASE WHEN kind='`+attribution.KindContested+`' THEN path END),
			COUNT(DISTINCT CASE WHEN source='`+attribution.SourceUnrecorded+`' THEN path END)
		FROM ops WHERE at>=?1 AND (source<>'`+attribution.SourceTool+`' OR kind='`+attribution.KindContested+`')`, since).
		Scan(&g.Prompts, &g.Unwatched, &g.Unreported, &g.Contested, &g.Unstored)
	if err != nil {
		return Gaps{}, fmt.Errorf("counting recording gaps: %w", err)
	}
	return g, nil
}
