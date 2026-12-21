package cli

import (
	"database/sql"
	"fmt"
	"strings"

	"github.com/UseTrace-SI/trace-cli/internal/search"
	"github.com/UseTrace-SI/trace-cli/internal/textutil"
)

// searchLocalTypes answers the `trails` and `sessions` search types from the
// local database: trails by title/goal/kind/status, sessions by their latest
// turn's intent. Entire's `entire search --types` filters the same kinds.
func searchLocalTypes(db *sql.DB, query string, limit int) (trails, sessions search.Source, err error) {
	like := "%" + strings.ReplaceAll(query, "%", "\\%") + "%"
	trows, err := db.Query(`SELECT id, title, kind, goal, status, updated_at FROM trails
		WHERE title LIKE ? ESCAPE '\' OR goal LIKE ? ESCAPE '\' OR kind LIKE ? ESCAPE '\' OR status LIKE ? ESCAPE '\'
		ORDER BY updated_at DESC LIMIT ?`, like, like, like, like, limit)
	if err != nil {
		return search.Source{}, search.Source{}, fmt.Errorf("searching trails: %w", err)
	}
	defer trows.Close()
	trailResults := []search.Result{}
	for trows.Next() {
		var r search.Result
		var goal string
		if err := trows.Scan(&r.ID, &r.Text, &r.Kind, &goal, &r.Snippet, &r.At); err != nil {
			return search.Source{}, search.Source{}, fmt.Errorf("reading trail: %w", err)
		}
		r.Kind = "trail"
		if goal != "" {
			r.Snippet = goal
		}
		trailResults = append(trailResults, r)
	}
	if err := trows.Err(); err != nil {
		return search.Source{}, search.Source{}, err
	}
	srows, err := db.Query(`SELECT s.id, s.agent, s.started_at, COALESCE(t.prompt,'')
		FROM sessions s
		LEFT JOIN turns t ON t.id = (SELECT id FROM turns WHERE session_id = s.id ORDER BY seq DESC LIMIT 1)
		ORDER BY s.started_at DESC LIMIT ?`, limit)
	if err != nil {
		return search.Source{}, search.Source{}, fmt.Errorf("searching sessions: %w", err)
	}
	defer srows.Close()
	sessionResults := []search.Result{}
	for srows.Next() {
		var r search.Result
		var prompt string
		if err := srows.Scan(&r.ID, &r.Agent, &r.At, &prompt); err != nil {
			return search.Source{}, search.Source{}, fmt.Errorf("reading session: %w", err)
		}
		r.Kind = "session"
		r.Intent = textutil.Intent(prompt)
		if r.Intent == "" || !strings.Contains(strings.ToLower(r.Intent+" "+prompt), strings.ToLower(query)) {
			continue
		}
		r.Text = r.Intent
		sessionResults = append(sessionResults, r)
	}
	if err := srows.Err(); err != nil {
		return search.Source{}, search.Source{}, err
	}
	return search.OK(trailResults), search.OK(sessionResults), nil
}
