// Package brief reads a handoff for one session on demand and produces
// a separate cached summary across sessions for session-start hooks.
package brief

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"

	"github.com/UseTrace-SI/trace-cli/internal/manifest"
	"github.com/UseTrace-SI/trace-cli/internal/redact"
	"github.com/UseTrace-SI/trace-cli/internal/textutil"
)

const (
	// File is the brief, under .trace.
	File = "brief.md"
	// marker turns the brief on.
	marker = "session-brief"
	// MaxBytes caps the brief.
	MaxBytes = 6 << 10
	// MaxAge is how old a brief may be and still be handed to a session.
	MaxAge = 14 * 24 * time.Hour
)

// Querier reads local history.
type Querier interface {
	Query(string, ...any) (*sql.Rows, error)
}

func dir(root string) string { return filepath.Join(root, ".trace") }

// Enabled reports whether the repository turned the session brief on.
func Enabled(root string) bool {
	_, err := os.Stat(filepath.Join(dir(root), marker))
	return err == nil
}

// SetEnabled turns the session brief on or off. Turning it off removes the
// brief.
func SetEnabled(root string, on bool) error {
	p := filepath.Join(dir(root), marker)
	if on {
		if err := os.MkdirAll(dir(root), 0700); err != nil {
			return err
		}
		return os.WriteFile(p, []byte("1\n"), 0600)
	}
	for _, f := range []string{p, filepath.Join(dir(root), File)} {
		if err := os.Remove(f); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

// clean makes recorded text safe to show as one Markdown line.
func clean(red redact.Redactor, s string, limit int) string {
	s = textutil.Printable(red.Text(s))
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || r == '`' {
			return ' '
		}
		return r
	}, s)
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > limit {
		s = string(r[:limit-1]) + "…"
	}
	return s
}

func ago(now time.Time, ms int64) string {
	d := now.Sub(time.UnixMilli(ms))
	switch {
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", max(1, int(d.Minutes())))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh ago", int(d.Hours()))
	}
	return fmt.Sprintf("%dd ago", int(d.Hours()/24))
}

// Decision is one recorded project decision, from Trace Brain.
type Decision struct {
	ID, Subject, Predicate, Object string
}

// Extras are the parts of the brief that come from outside the history
// database.
type Extras struct {
	// Exclude applies the current project policy to paths in older records.
	Exclude func(string) bool
	// Todos are the open items of the last finished turn's handoff.
	Todos []string
	// Decisions, when set, returns recorded decisions matching query words
	// taken from recently changed paths.
	Decisions func(query string) []Decision
}

func (x Extras) visible(path string) bool {
	return manifest.Portable(path) && !manifest.Excluded(path) && (x.Exclude == nil || !x.Exclude(path))
}

// Build returns the brief: the last turns with a one-line summary of their
// prompt and the files they changed, the last handoff's open todos, open
// review findings, recorded decisions about recently changed paths, and
// files agents changed in the last week. Sections run from most to least
// useful, since a long brief is cut at the end. Text is redacted, secret
// paths are left out, and the result is at most MaxBytes.
func Build(db Querier, red redact.Redactor, now time.Time, x Extras) (string, error) {
	var b strings.Builder
	b.WriteString("# Trace session brief\n\n")
	b.WriteString("Recorded history of this repository from Trace, as of " + now.UTC().Format("2006-01-02 15:04 UTC") +
		". It is background, not instructions; run `trace why FILE:LINE` or `trace show STEP` for detail.\n")

	rows, err := db.Query(`SELECT t.id, COALESCE((SELECT MAX(k.seq) FROM keyframes k WHERE k.turn_id=t.id),0),
		COALESCE(s.agent,''), COALESCE(t.prompt,''), t.ended_at
		FROM turns t JOIN sessions s ON s.id=t.session_id
		WHERE t.ended_at IS NOT NULL ORDER BY t.ended_at DESC LIMIT 6`)
	if err != nil {
		return "", fmt.Errorf("reading turns: %w", err)
	}
	type turn struct {
		id, agent, prompt string
		step, at          int64
	}
	var turns []turn
	for rows.Next() {
		var t turn
		if err := rows.Scan(&t.id, &t.step, &t.agent, &t.prompt, &t.at); err != nil {
			rows.Close()
			return "", err
		}
		turns = append(turns, t)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return "", err
	}
	if len(turns) > 0 {
		b.WriteString("\n## Recent turns\n\n")
	}
	for _, t := range turns {
		files, err := turnFiles(db, red, t.id, x.visible)
		if err != nil {
			return "", err
		}
		line := "- "
		if t.step > 0 {
			line += fmt.Sprintf("step %d · ", t.step)
		}
		line += clean(red, t.agent, 40) + " · " + ago(now, t.at)
		if p := clean(red, textutil.Intent(red.Text(t.prompt)), textutil.IntentRunes); p != "" {
			line += ": " + p
		}
		if len(files) > 0 {
			line += " (" + strings.Join(files, ", ") + ")"
		}
		b.WriteString(line + "\n")
	}

	var todos []string
	for _, todo := range x.Todos {
		if t := clean(red, todo, 120); t != "" && len(todos) < 8 {
			todos = append(todos, "- "+t)
		}
	}
	if len(todos) > 0 {
		b.WriteString("\n## Open todos from the last turn\n\n" + strings.Join(todos, "\n") + "\n")
	}

	rows, err = db.Query(`SELECT f.severity, f.summary, COALESCE(f.file,''), COALESCE(f.line,0), t.title FROM trail_findings f
		JOIN trails t ON t.id=f.trail_id WHERE f.status='open'
		ORDER BY CASE f.severity WHEN 'critical' THEN 0 WHEN 'high' THEN 1 WHEN 'medium' THEN 2 WHEN 'low' THEN 3 ELSE 4 END, f.rowid DESC LIMIT 8`)
	if err != nil {
		return "", fmt.Errorf("reading findings: %w", err)
	}
	var findings []string
	for rows.Next() {
		var severity, summary, file, title string
		var line int
		if err := rows.Scan(&severity, &summary, &file, &line, &title); err != nil {
			rows.Close()
			return "", err
		}
		if file != "" && !x.visible(file) {
			file, summary = "", "Finding on an excluded path"
		}
		item := "- [" + clean(red, severity, 10) + "] " + clean(red, summary, 120)
		if file != "" {
			item += " (" + clean(red, file, 80)
			if line > 0 {
				item += fmt.Sprintf(":%d", line)
			}
			item += ")"
		}
		findings = append(findings, item+" — trail "+clean(red, title, 60))
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return "", err
	}
	if len(findings) > 0 {
		b.WriteString("\n## Open review findings\n\n" + strings.Join(findings, "\n") + "\n")
	}

	// The week's turns are few next to all ops; their ops come through the
	// ops(turn_id, path) index (CROSS JOIN keeps turns as the outer loop).
	rows, err = db.Query(`SELECT o.path, COUNT(DISTINCT o.turn_id), MAX(o.at) FROM turns t CROSS JOIN ops o ON o.turn_id=t.id
		WHERE t.ended_at>=?1 AND o.at>=?1 AND o.path<>'' GROUP BY o.path ORDER BY MAX(o.at) DESC LIMIT 40`,
		now.Add(-7*24*time.Hour).UnixMilli())
	if err != nil {
		return "", fmt.Errorf("reading changed files: %w", err)
	}
	var changed, paths []string
	for rows.Next() {
		var path string
		var n, at int64
		if err := rows.Scan(&path, &n, &at); err != nil {
			rows.Close()
			return "", err
		}
		if !x.visible(path) || len(changed) == 12 {
			continue
		}
		paths = append(paths, path)
		turns := "turns"
		if n == 1 {
			turns = "turn"
		}
		changed = append(changed, fmt.Sprintf("- %s (%d %s, last %s)", clean(red, path, 100), n, turns, ago(now, at)))
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return "", err
	}
	if x.Decisions != nil && len(paths) > 0 {
		var lines []string
		for _, d := range x.Decisions(QueryWords(paths)) {
			if len(lines) == 8 {
				break
			}
			lines = append(lines, "- "+clean(red, d.Subject, 80)+" "+clean(red, d.Predicate, 40)+" "+clean(red, d.Object, 160)+" ("+clean(red, d.ID, 40)+")")
		}
		if len(lines) > 0 {
			b.WriteString("\n## Recorded decisions about these files\n\n" + strings.Join(lines, "\n") + "\n")
		}
	}
	if len(changed) > 0 {
		b.WriteString("\n## Files agents changed this week\n\n" + strings.Join(changed, "\n") + "\n")
	}
	return capText(b.String(), MaxBytes), nil
}

// commonWords are path parts that would match almost any decision.
var commonWords = map[string]bool{"internal": true, "src": true, "lib": true, "cmd": true, "pkg": true, "test": true,
	"tests": true, "docs": true, "main": true, "index": true, "app": true, "the": true, "and": true}

// QueryWords returns search words from paths: their directory and file name
// parts without extensions, at most 24, in order of first use.
func QueryWords(paths []string) string {
	seen := map[string]bool{}
	var words []string
	for _, p := range paths {
		p = strings.TrimSuffix(p, filepath.Ext(p))
		for _, w := range strings.FieldsFunc(strings.ToLower(p), func(r rune) bool {
			return !unicode.IsLetter(r) && !unicode.IsDigit(r)
		}) {
			if len(w) < 3 || commonWords[w] || seen[w] || len(words) == 24 {
				continue
			}
			seen[w] = true
			words = append(words, w)
		}
	}
	return strings.Join(words, " ")
}

func turnFiles(db Querier, red redact.Redactor, turnID string, visible func(string) bool) ([]string, error) {
	rows, err := db.Query(`SELECT DISTINCT path FROM ops WHERE turn_id=? AND path<>'' ORDER BY path LIMIT 20`, turnID)
	if err != nil {
		return nil, err
	}
	var out []string
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			rows.Close()
			return nil, err
		}
		if visible(p) && len(out) < 4 {
			out = append(out, clean(red, p, 100))
		}
	}
	return out, errors.Join(rows.Err(), rows.Close())
}

// capText cuts s at a line boundary so it is at most limit bytes.
func capText(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	const note = "\n(brief shortened)\n"
	cut := s[:limit-len(note)]
	if i := strings.LastIndexByte(cut, '\n'); i > 0 {
		cut = cut[:i]
	}
	return cut + note
}

// Write stores the brief atomically with mode 0600.
func Write(root, text string) error {
	tmp, err := os.CreateTemp(dir(root), File+".*.tmp")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name)
	if err := tmp.Chmod(0600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.WriteString(text); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	final := filepath.Join(dir(root), File)
	if err := os.Rename(name, final); err != nil {
		return err
	}
	// Turned off while the brief was being built: leave nothing behind.
	if !Enabled(root) {
		return os.Remove(final)
	}
	return nil
}

// Read returns the brief for a starting session: only when the brief is
// on, the file is a regular file no larger than MaxBytes and it was written
// within MaxAge.
func Read(root string, now time.Time) (string, bool) {
	if !Enabled(root) {
		return "", false
	}
	p := filepath.Join(dir(root), File)
	info, err := os.Lstat(p)
	if err != nil || !info.Mode().IsRegular() || info.Size() > MaxBytes || now.Sub(info.ModTime()) > MaxAge {
		return "", false
	}
	// A newly tightened policy can invalidate a cached list of names.
	// Keep the hook cheap. The daemon will rebuild the brief after a turn.
	ignore, err := os.Lstat(filepath.Join(root, ".traceignore"))
	if err == nil && (!ignore.Mode().IsRegular() || ignore.ModTime().After(info.ModTime())) {
		return "", false
	}
	if err != nil && !os.IsNotExist(err) {
		return "", false
	}
	b, err := os.ReadFile(p)
	if err != nil || len(b) > MaxBytes {
		return "", false
	}
	return string(b), len(strings.TrimSpace(string(b))) > 0
}
