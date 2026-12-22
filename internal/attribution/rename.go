package attribution

import (
	"database/sql"
	"fmt"
	"strings"

	"github.com/UseTrace-SI/trace-cli/internal/why"
)

const (
	// renameWindow is how far apart, in milliseconds, the two halves of a
	// rename can be recorded. Within one turn they can be further apart.
	renameWindow = 10_000
	// maxRenameSources bounds how many deleted files are compared with a new
	// one, and maxRenameDepth how many renames in a row are followed.
	maxRenameSources = 20
	maxRenameDepth   = 8
)

// formerFile is the file that a new one was made from.
type formerFile struct {
	path, text string
	at         int64 // when it was removed
	// matches maps the lines of the new file to the former one. They are the
	// same file when identical is set; else most of the lines agree, which is
	// how Git tells a rename from a new file too.
	matches   []why.Match
	identical bool
}

// formerly finds the file that was renamed to the one created by ch. The
// recorder sees a rename as one file going and another one appearing.
func (w *walker) formerly(ch change, text string) (*formerFile, error) {
	if strings.TrimSpace(text) == "" {
		return nil, nil
	}
	rows, err := w.db.Query(`SELECT path,before_hash,MIN(at) FROM ops
		WHERE COALESCE(after_hash,'')='' AND before_hash<>'' AND path<>?1
			AND (at BETWEEN ?2-?3 AND ?2+?3 OR (?4<>'' AND turn_id=?4))
		GROUP BY path,before_hash
		ORDER BY before_hash<>?5, COALESCE(turn_id,'')<>?4, ABS(at-?2), path LIMIT ?6`,
		ch.path, ch.at, renameWindow, ch.turnID, ch.after, maxRenameSources)
	if err != nil {
		return nil, fmt.Errorf("finding the former name of %s: %w", ch.path, err)
	}
	type candidate struct {
		path string
		hash sql.NullString
		at   int64
	}
	var found []candidate
	for rows.Next() {
		var c candidate
		if err := rows.Scan(&c.path, &c.hash, &c.at); err != nil {
			rows.Close()
			return nil, fmt.Errorf("finding the former name of %s: %w", ch.path, err)
		}
		found = append(found, c)
	}
	if err := rows.Close(); err != nil {
		return nil, fmt.Errorf("finding the former name of %s: %w", ch.path, err)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("finding the former name of %s: %w", ch.path, err)
	}
	lines := len(splitLines(text))
	var best *formerFile
	bestShared := 0
	for _, c := range found {
		if c.hash.String == ch.after {
			matches := make([]why.Match, lines)
			for i := range matches {
				matches[i].Line = i + 1
			}
			return &formerFile{path: c.path, text: text, at: c.at, matches: matches, identical: true}, nil
		}
		old, err := w.text(c.hash.String)
		if err != nil {
			return nil, err
		}
		size := max(lines, len(splitLines(old.text)))
		if old.truncated || 2*min(lines, len(splitLines(old.text))) < size {
			continue
		}
		matches := why.MapLines(old.text, text)
		shared := 0
		for _, m := range matches {
			if m.Line > 0 {
				shared++
			}
		}
		if 2*shared >= size && shared > bestShared {
			best, bestShared = &formerFile{path: c.path, text: old.text, at: c.at, matches: matches}, shared
		}
	}
	return best, nil
}

// explainFormer explains lines that the file already had under its old name.
func (w *walker) explainFormer(former *formerFile, lines []int, depth int, all bool) ([]verdict, error) {
	if w.allowed != nil && !w.allowed(former.path) {
		out := make([]verdict, len(lines))
		for i := range out {
			out[i] = unknownVerdict(messageExcludedOrigin)
		}
		return out, nil
	}
	explain := w.follow
	if explain == nil {
		explain = w.walkFrom
	}
	at := make([]int, len(lines))
	for i, line := range lines {
		at[i] = former.matches[line-1].Line
	}
	verdicts, err := explain(former.path, former.text, at, former.at, depth+1, all)
	if err != nil {
		return nil, err
	}
	for i, line := range lines {
		v := &verdicts[i]
		if v.path == "" {
			v.path = former.path
		}
		if v.kind == "unknown" {
			continue
		}
		if former.matches[line-1].Normalized {
			v.confidence = weaker(v.confidence, Normalized)
		}
		if !former.identical {
			v.confidence = weaker(v.confidence, Inferred)
			if v.message == "" {
				v.message = messageRenamed
			}
		}
	}
	return verdicts, nil
}
