package export

import (
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/UseTrace-SI/trace-cli/internal/attribution"
	"github.com/UseTrace-SI/trace-cli/internal/redact"
	"github.com/UseTrace-SI/trace-cli/internal/review"
	"github.com/UseTrace-SI/trace-cli/internal/textutil"
)

const (
	maxPromptRunes   = 4000
	maxResponseRunes = 1500
)

// Sessions lists recorded session IDs, oldest first.
func Sessions(db attribution.Querier) ([]string, error) {
	rows, err := db.Query("SELECT id FROM sessions ORDER BY started_at,id")
	if err != nil {
		return nil, fmt.Errorf("listing sessions: %w", err)
	}
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		out = append(out, id)
	}
	return out, errors.Join(rows.Err(), rows.Close())
}

// LatestSession returns the most recently started session ID, or "" if none exist.
func LatestSession(db attribution.Querier) (string, error) {
	var id string
	err := db.QueryRow("SELECT id FROM sessions ORDER BY started_at DESC,id DESC LIMIT 1").Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("finding latest session: %w", err)
	}
	return id, nil
}

func stamp(ms int64) string {
	if ms <= 0 {
		return "—"
	}
	return time.UnixMilli(ms).UTC().Format(time.RFC3339)
}

func quote(s string) string {
	s = strings.TrimSpace(strings.ReplaceAll(s, "\r\n", "\n"))
	if s == "" {
		return "> _(none recorded)_\n"
	}
	return "> " + strings.ReplaceAll(s, "\n", "\n> ") + "\n"
}

type mdTurn struct {
	id             string
	step           int64
	prompt         string
	started, ended int64
	response       string
	files          map[string][]string
}

func loadSessionMarkdownData(db attribution.Querier, root, sessionID string) (string, int64, int64, []*mdTurn, error) {
	var agent string
	var started, ended int64
	if err := db.QueryRow("SELECT agent,started_at,COALESCE(ended_at,0) FROM sessions WHERE id=?", sessionID).Scan(&agent, &started, &ended); err != nil {
		return "", 0, 0, nil, fmt.Errorf("reading session %s: %w", sessionID, err)
	}
	rows, err := db.Query(`SELECT t.id,COALESCE(k.seq,0),COALESCE(t.prompt,''),t.started_at,COALESCE(t.ended_at,0)
		FROM turns t LEFT JOIN keyframes k ON k.turn_id=t.id WHERE t.session_id=? ORDER BY t.seq`, sessionID)
	if err != nil {
		return "", 0, 0, nil, fmt.Errorf("reading turns: %w", err)
	}
	var turns []*mdTurn
	for rows.Next() {
		t := &mdTurn{files: map[string][]string{}}
		if err := rows.Scan(&t.id, &t.step, &t.prompt, &t.started, &t.ended); err != nil {
			rows.Close()
			return "", 0, 0, nil, err
		}
		turns = append(turns, t)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return "", 0, 0, nil, err
	}
	for _, t := range turns {
		err := db.QueryRow(`SELECT COALESCE(content,'') FROM messages WHERE turn_id=? AND role='assistant'
			AND COALESCE(content,'')!='' ORDER BY at DESC,id DESC LIMIT 1`, t.id).Scan(&t.response)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return "", 0, 0, nil, fmt.Errorf("reading messages: %w", err)
		}
		ops, err := db.Query("SELECT path,kind FROM ops WHERE turn_id=? AND path!='' ORDER BY at,id", t.id)
		if err != nil {
			return "", 0, 0, nil, fmt.Errorf("reading edits: %w", err)
		}
		for ops.Next() {
			var path, kind string
			if err := ops.Scan(&path, &kind); err != nil {
				ops.Close()
				return "", 0, 0, nil, err
			}
			if !exportable(root, path) {
				continue
			}
			kinds := t.files[path]
			if len(kinds) == 0 || kinds[len(kinds)-1] != kind {
				t.files[path] = append(kinds, kind)
			}
		}
		if err := errors.Join(ops.Err(), ops.Close()); err != nil {
			return "", 0, 0, nil, err
		}
	}
	return agent, started, ended, turns, nil
}

// SessionMarkdown renders one session: each turn's prompt, a summary of the
// last assistant response and the files its recorded edits touched. Text is
// passed through the redactor again and secret or .traceignore'd paths are
// left out.
func SessionMarkdown(db attribution.Querier, root, sessionID string) (string, error) {
	agent, started, ended, turns, err := loadSessionMarkdownData(db, root, sessionID)
	if err != nil {
		return "", err
	}
	red := redact.Redactor{}
	var b strings.Builder
	fmt.Fprintf(&b, "# Trace session %s\n\n- Agent: %s\n- Started: %s\n- Ended: %s\n- Turns: %d\n", sessionID, agent, stamp(started), stamp(ended), len(turns))
	for i, t := range turns {
		fmt.Fprintf(&b, "\n## Turn %d", i+1)
		if t.step > 0 {
			fmt.Fprintf(&b, " (step %d)", t.step)
		}
		fmt.Fprintf(&b, "\n\nTurn `%s`, %s to %s\n\n### Prompt\n\n%s", t.id, stamp(t.started), stamp(t.ended), quote(textutil.Truncate(red.Text(t.prompt), maxPromptRunes)))
		fmt.Fprintf(&b, "\n### Response summary\n\n%s", quote(textutil.Truncate(red.Text(t.response), maxResponseRunes)))
		b.WriteString("\n### Files touched\n\n")
		if len(t.files) == 0 {
			b.WriteString("_(none recorded)_\n")
			continue
		}
		paths := make([]string, 0, len(t.files))
		for p := range t.files {
			paths = append(paths, p)
		}
		sort.Strings(paths)
		for _, p := range paths {
			fmt.Fprintf(&b, "- `%s` (%s)\n", strings.ReplaceAll(p, "`", "'"), strings.Join(t.files[p], ", "))
		}
	}
	trails, err := SessionTrails(db, sessionID)
	if err != nil {
		return "", err
	}
	if len(trails) > 0 {
		b.WriteString("\n## Trails\n")
		writeTrailsMarkdown(&b, "###", trails, red)
	}
	return b.String(), nil
}

func tableCell(s string, maxRunes int) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.Join(strings.Fields(s), " ")
	s = textutil.Truncate(s, maxRunes)
	s = strings.ReplaceAll(s, "|", `\|`)
	if s == "" {
		return "_(none)_"
	}
	return s
}

// SessionPRMarkdown renders a concise, GitHub PR-ready redacted summary of one
// session: session metadata, step/prompt table, deduplicated touched files, and
// a collapsible latest assistant summary. Secret and .traceignore'd paths are
// excluded.
func SessionPRMarkdown(db attribution.Querier, root, sessionID string) (string, error) {
	agent, started, ended, turns, err := loadSessionMarkdownData(db, root, sessionID)
	if err != nil {
		return "", err
	}
	red := redact.Redactor{}
	allFiles := map[string][]string{}
	fileSeenKind := map[string]map[string]bool{}
	var latestResponse string
	for _, t := range turns {
		if strings.TrimSpace(t.response) != "" {
			latestResponse = t.response
		}
		for p, kinds := range t.files {
			if fileSeenKind[p] == nil {
				fileSeenKind[p] = map[string]bool{}
			}
			for _, k := range kinds {
				if !fileSeenKind[p][k] {
					fileSeenKind[p][k] = true
					allFiles[p] = append(allFiles[p], k)
				}
			}
		}
	}
	paths := make([]string, 0, len(allFiles))
	for p := range allFiles {
		paths = append(paths, p)
	}
	sort.Strings(paths)

	var b strings.Builder
	b.WriteString("## Trace PR Summary\n\n")
	fmt.Fprintf(&b, "- **Session:** `%s`\n", strings.ReplaceAll(sessionID, "`", "'"))
	fmt.Fprintf(&b, "- **Agent:** %s\n", red.Text(agent))
	fmt.Fprintf(&b, "- **Window:** %s → %s\n", stamp(started), stamp(ended))
	fmt.Fprintf(&b, "- **Turns:** %d · **Files touched:** %d\n\n", len(turns), len(paths))

	b.WriteString("### Prompts & Steps\n\n")
	if len(turns) == 0 {
		b.WriteString("_(no turns recorded)_\n")
	} else {
		b.WriteString("| # | Step | Intent | Files |\n")
		b.WriteString("| --- | --- | --- | --- |\n")
		for i, t := range turns {
			stepStr := "—"
			if t.step > 0 {
				stepStr = fmt.Sprintf("`%d`", t.step)
			}
			turnPaths := make([]string, 0, len(t.files))
			for p := range t.files {
				turnPaths = append(turnPaths, "`"+strings.ReplaceAll(p, "`", "'")+"`")
			}
			sort.Strings(turnPaths)
			filesCell := "_(none)_"
			if len(turnPaths) > 0 {
				filesCell = strings.Join(turnPaths, ", ")
			}
			fmt.Fprintf(&b, "| %d | %s | %s | %s |\n", i+1, stepStr, tableCell(textutil.Intent(red.Text(t.prompt)), 160), filesCell)
		}
	}

	b.WriteString("\n### Files Touched\n\n")
	if len(paths) == 0 {
		b.WriteString("_(none recorded)_\n")
	} else {
		for _, p := range paths {
			fmt.Fprintf(&b, "- `%s` (%s)\n", strings.ReplaceAll(p, "`", "'"), strings.Join(allFiles[p], ", "))
		}
	}

	if strings.TrimSpace(latestResponse) != "" {
		b.WriteString("\n<details>\n<summary>Latest assistant summary</summary>\n\n")
		b.WriteString(quote(textutil.Truncate(red.Text(latestResponse), maxResponseRunes)))
		b.WriteString("\n</details>\n")
	}
	trails, err := SessionTrails(db, sessionID)
	if err != nil {
		return "", err
	}
	if len(trails) > 0 {
		b.WriteString("\n### Trails\n")
		writeTrailsMarkdown(&b, "####", trails, red)
	}
	return b.String(), nil
}

// SessionTrails lists the trails whose step range covers a turn of the
// session, oldest first, each with the findings stored on it.
func SessionTrails(db attribution.Querier, sessionID string) ([]review.Trail, error) {
	rows, err := db.Query(`SELECT DISTINCT t.id,t.title,t.goal,t.status,t.base_step,t.head_step
FROM trails t
JOIN keyframes k ON k.seq BETWEEN MIN(t.base_step,t.head_step) AND MAX(t.base_step,t.head_step)
JOIN turns tu ON tu.id=k.turn_id
WHERE tu.session_id=?
ORDER BY t.created_at,t.id`, sessionID)
	if err != nil {
		return nil, fmt.Errorf("listing session trails: %w", err)
	}
	trails := []review.Trail{}
	for rows.Next() {
		t := review.Trail{Findings: []review.TrailFinding{}}
		if err := rows.Scan(&t.ID, &t.Title, &t.Goal, &t.Status, &t.BaseStep, &t.HeadStep); err != nil {
			rows.Close()
			return nil, err
		}
		trails = append(trails, t)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return nil, err
	}
	for i := range trails {
		if trails[i].Findings, err = trailFindings(db, trails[i].ID); err != nil {
			return nil, err
		}
	}
	return trails, nil
}

// trailFindings lists a trail's findings by severity, then location.
func trailFindings(db attribution.Querier, trailID string) ([]review.TrailFinding, error) {
	rows, err := db.Query(`SELECT finding_id,severity,summary,COALESCE(file,''),COALESCE(line,0),status
FROM trail_findings WHERE trail_id=?
ORDER BY CASE severity WHEN 'critical' THEN 0 WHEN 'high' THEN 1 WHEN 'medium' THEN 2 WHEN 'low' THEN 3 ELSE 4 END,
COALESCE(file,''),COALESCE(line,0),finding_id`, trailID)
	if err != nil {
		return nil, fmt.Errorf("listing trail findings: %w", err)
	}
	defer rows.Close()
	findings := []review.TrailFinding{}
	for rows.Next() {
		var f review.TrailFinding
		if err := rows.Scan(&f.ID, &f.Severity, &f.Summary, &f.File, &f.Line, &f.Status); err != nil {
			return nil, err
		}
		findings = append(findings, f)
	}
	return findings, rows.Err()
}

// writeTrailsMarkdown appends each trail with its goal, status, step range and
// findings. level is the heading prefix of one trail.
func writeTrailsMarkdown(b *strings.Builder, level string, trails []review.Trail, red redact.Redactor) {
	for _, t := range trails {
		fmt.Fprintf(b, "\n%s Trail `%s`: %s\n\n", level, strings.ReplaceAll(t.ID, "`", "'"), red.Text(t.Title))
		fmt.Fprintf(b, "- Goal: %s\n- Status: %s\n- Steps: %d..%d\n", red.Text(t.Goal), red.Text(t.Status), t.BaseStep, t.HeadStep)
		if len(t.Findings) == 0 {
			b.WriteString("- Findings: none recorded\n")
			continue
		}
		b.WriteString("\n| Severity | Location | Finding | Status |\n| --- | --- | --- | --- |\n")
		for _, f := range t.Findings {
			location := "—"
			if l := f.Location(); l != "" {
				location = "`" + strings.ReplaceAll(l, "`", "'") + "`"
			}
			fmt.Fprintf(b, "| %s | %s | %s | %s |\n", tableCell(red.Text(f.Severity), 20), location, tableCell(red.Text(f.Summary), 200), tableCell(red.Text(f.Status), 20))
		}
	}
}
