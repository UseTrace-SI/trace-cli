package attribution

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"

	"github.com/UseTrace-SI/trace-cli/internal/blob"
	"github.com/UseTrace-SI/trace-cli/internal/manifest"
	"github.com/UseTrace-SI/trace-cli/internal/why"
)

// Confidence describes how a line was matched to its origin.
type Confidence string

const (
	// Exact: every step matched the line byte for byte.
	Exact Confidence = "exact"
	// Normalized: some step matched the line only after ignoring formatting.
	Normalized Confidence = "normalized"
	// Inferred: the line was matched to a commit by content because no
	// recorded rewrite named its source, or its change is tied to the turn
	// only by when it was made (see Evidence).
	Inferred Confidence = "inferred"
	// Uncertain: no origin could be established.
	Uncertain Confidence = "uncertain"
)

func weaker(a, b Confidence) Confidence {
	rank := map[Confidence]int{Exact: 0, Normalized: 1, Inferred: 2, Uncertain: 3}
	if rank[b] > rank[a] {
		return b
	}
	return a
}

const (
	messageLargeEdit = "origin uncertain after a large edit"
	messageUnmatched = "origin uncertain: line cannot be matched to the recorded history"
	messageBaseline  = "present at baseline"
	messageReformat  = "reformatted"
	messageRenamed   = "the file was renamed and changed at the same time; its former name was found by content"
)

// verdict is the origin of one line before turn details are looked up.
type verdict struct {
	kind       string // "turn", "human", "baseline" or "unknown"
	turnID     string
	agent      string
	at         int64
	symbol     string
	message    string
	confidence Confidence
	// evidence ties the change to its author. candidates are the turns that
	// could have made it when that is not known.
	evidence   Evidence
	candidates []string
	// path is the file's name when the line was written, if it had another one.
	path string
	// commit is the commit whose content was explained, origin the commit in
	// which the line was first committed; rewrites lead from origin to commit.
	commit, origin string
	rewrites       []Rewrite
	imported       *ImportedOrigin
	// trail lists formatting-only edits passed on the way to the origin.
	trail []verdict
}

type change struct {
	id, path, before, after, turnID, detail string
	source, kind                            string
	reported                                bool // a tool call of the turn named the file
	at                                      int64
	start, end                              int
}

type cachedText struct {
	text      string
	truncated bool
}

// walker reads recorded history. It caches file states and per-path change
// lists for the duration of one command.
type walker struct {
	root    string
	db      Querier
	blobs   *blob.Store
	texts   map[string]cachedText
	changes map[string][]change
	base    *baselineState
	turns   map[string]turnDetails
	// follow explains lines of a file that has been renamed since; walkFrom
	// when it is not set.
	follow func(path, text string, lines []int, cutoff int64, depth int, all bool) ([]verdict, error)
	// allowed reports whether a path can be read; nil allows all.
	allowed func(path string) bool
}

type baselineState struct {
	loaded bool
	exists bool
	at     int64
	files  manifest.Manifest
}

func newWalker(db Querier, blobs *blob.Store, root string) *walker {
	return &walker{db: db, blobs: blobs, root: root, texts: map[string]cachedText{"": {}}, changes: map[string][]change{}}
}

func (w *walker) text(hash string) (cachedText, error) {
	if value, ok := w.texts[hash]; ok {
		return value, nil
	}
	text, truncated, err := textLimited(w.blobs, blob.Hash(hash))
	if err != nil {
		return cachedText{}, err
	}
	value := cachedText{text: text, truncated: truncated}
	if len(w.texts) >= 256 {
		w.texts = map[string]cachedText{"": {}}
	}
	w.texts[hash] = value
	return value, nil
}

func (w *walker) fileChanges(file string) ([]change, error) {
	return w.changesThrough(file, "")
}

// changesThrough reads oldest first so a return to an exact file state can
// stop at its first occurrence. The walk starts there and never consults
// newer edits. Read the full history for callers that need every change.
func (w *walker) changesThrough(file, hash string) ([]change, error) {
	if changes, ok := w.changes[file]; ok {
		return changes, nil
	}
	rows, err := w.db.Query(`SELECT id,before_hash,after_hash,COALESCE(turn_id,''),at,COALESCE(detail,''),COALESCE(start_line,0),COALESCE(end_line,0),source,kind,
			source='`+SourceWatcher+`' AND EXISTS(SELECT 1 FROM ops r WHERE r.turn_id=ops.turn_id AND r.path=ops.path AND r.source='`+SourceTool+`')
		FROM ops WHERE path=? AND (before_hash IS NOT NULL OR after_hash IS NOT NULL) ORDER BY at,id`, file)
	if err != nil {
		return nil, fmt.Errorf("querying file history: %w", err)
	}
	var changes []change
	complete := true
	for rows.Next() {
		ch := change{path: file}
		var before, after sql.NullString
		if err := rows.Scan(&ch.id, &before, &after, &ch.turnID, &ch.at, &ch.detail, &ch.start, &ch.end, &ch.source, &ch.kind, &ch.reported); err != nil {
			rows.Close()
			return nil, err
		}
		ch.before, ch.after = before.String, after.String
		changes = append(changes, ch)
		if hash != "" && (ch.before == hash || ch.after == hash) {
			complete = false
			break
		}
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return nil, err
	}
	slices.Reverse(changes) // the walk and TurnEdit both expect newest first
	if complete {
		w.changes[file] = changes
	}
	return changes, nil
}

func (w *walker) baseline() (*baselineState, error) {
	if w.base != nil {
		return w.base, nil
	}
	w.base = &baselineState{loaded: true}
	var hash string
	err := w.db.QueryRow("SELECT manifest_hash,created_at FROM keyframes WHERE seq=0").Scan(&hash, &w.base.at)
	if errors.Is(err, sql.ErrNoRows) {
		return w.base, nil
	}
	if err != nil {
		return nil, fmt.Errorf("finding baseline: %w", err)
	}
	files, err := manifest.Load(blob.Hash(hash), w.blobs)
	if err != nil {
		return nil, fmt.Errorf("loading baseline: %w", err)
	}
	w.base.exists, w.base.files = true, files
	return w.base, nil
}

func contentHash(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:])
}

// walk explains 1-based lines of text, the content of file at some moment,
// through the recorded changes made at or before cutoff (0 means no cutoff).
//
// Recorded states form a timeline. A state that recurs later, such as a file
// re-created by a rebase, checkout or rewind, is explained from its earliest
// occurrence: the changes in between returned the file to that exact content,
// so they cannot have authored any of its lines.
func (w *walker) walk(file, text string, lines []int, cutoff int64, all bool) ([]verdict, error) {
	return w.walkFrom(file, text, lines, cutoff, 0, all)
}

// walkFrom is walk after following a number of renames.
func (w *walker) walkFrom(file, text string, lines []int, cutoff int64, depth int, all bool) ([]verdict, error) {
	current, currentHash := text, contentHash(text)
	// Historical queries often visit the same file at many different commits.
	// Keep one complete timeline for them, independent of the working copy.
	stopAt := currentHash
	if cutoff > 0 {
		stopAt = ""
	}
	recorded, err := w.changesThrough(file, stopAt)
	if err != nil {
		return nil, err
	}
	changes := recorded
	if cutoff > 0 {
		changes = nil
		for _, ch := range recorded {
			if ch.at <= cutoff {
				changes = append(changes, ch)
			}
		}
	}
	oldest := map[string]int{}
	for i, ch := range changes {
		oldest[ch.before] = i
		oldest[ch.after] = i
	}
	type pending struct {
		line       int
		confidence Confidence
		trail      []verdict
	}
	out := make([]verdict, len(lines))
	state := make([]*pending, len(lines))
	open := 0
	count := len(splitLines(text))
	for k, line := range lines {
		if line < 1 || line > count {
			out[k] = verdict{kind: "unknown", message: messageUnmatched, confidence: Uncertain}
			continue
		}
		state[k] = &pending{line: line, confidence: Exact}
		open++
	}
	finish := func(k int, v verdict) {
		v.trail = state[k].trail
		out[k] = v
		state[k] = nil
		open--
	}
	for i := 0; i < len(changes) && open > 0; {
		if at, ok := oldest[currentHash]; ok && at >= i {
			if changes[at].after == currentHash {
				i = at
			} else {
				i = at + 1
				continue
			}
		}
		ch := changes[i]
		j := i + 1
		for j < len(changes) && changes[j].before == ch.before && changes[j].after == ch.after && changes[j].turnID == ch.turnID {
			j++
		}
		group := changes[i:j]
		i = j
		oldText, err := w.text(ch.before)
		if err != nil {
			return nil, err
		}
		newText, err := w.text(ch.after)
		if err != nil {
			return nil, err
		}
		if oldText.truncated || newText.truncated {
			for k := range state {
				if state[k] != nil {
					finish(k, verdict{kind: "unknown", message: messageLargeEdit, confidence: Uncertain})
				}
			}
			break
		}
		if currentHash != ch.after {
			aligned := why.MapLines(newText.text, current)
			for k, p := range state {
				if p == nil {
					continue
				}
				match := aligned[p.line-1]
				switch {
				case match.Line < 0:
					finish(k, verdict{kind: "unknown", message: messageLargeEdit, confidence: Uncertain})
				case match.Line == 0:
					finish(k, verdict{kind: "unknown", message: messageUnmatched, confidence: Uncertain})
				default:
					p.line = match.Line
					if match.Normalized {
						p.confidence = weaker(p.confidence, Normalized)
					}
				}
			}
		}
		current, currentHash = oldText.text, ch.before
		if ch.before == "" && depth < maxRenameDepth {
			former, err := w.formerly(ch, newText.text)
			if err != nil {
				return nil, err
			}
			if former != nil {
				var had, at []int
				for k, p := range state {
					if p != nil && former.matches[p.line-1].Line > 0 {
						had, at = append(had, k), append(at, p.line)
					}
				}
				verdicts, err := w.explainFormer(former, at, depth, all)
				if err != nil {
					return nil, err
				}
				for i, k := range had {
					v := verdicts[i]
					if v.kind != "unknown" {
						v.confidence = weaker(v.confidence, state[k].confidence)
					}
					earlier := v.trail
					finish(k, v)
					out[k].trail = append(out[k].trail, earlier...)
				}
			}
		}
		var mapped []why.Match
		for k, p := range state {
			if p == nil {
				continue
			}
			laterInFile := true
			for _, candidate := range group {
				if candidate.start == 0 || candidate.start <= p.line {
					laterInFile = false
					break
				}
			}
			if laterInFile {
				continue
			}
			if mapped == nil {
				mapped = why.MapLines(oldText.text, newText.text)
			}
			match := mapped[p.line-1]
			switch {
			case match.Line < 0:
				finish(k, verdict{kind: "unknown", message: messageLargeEdit, confidence: Uncertain})
			case match.Line == 0:
				edit, err := w.editVerdict(group, p.line, p.confidence)
				if err != nil {
					return nil, err
				}
				finish(k, edit)
			default:
				if match.Normalized {
					if all {
						edit, err := w.editVerdict(group, p.line, p.confidence)
						if err != nil {
							return nil, err
						}
						edit.message = messageReformat
						p.trail = append(p.trail, edit)
					}
					p.confidence = weaker(p.confidence, Normalized)
				}
				p.line = match.Line
			}
		}
	}
	if open == 0 {
		return out, nil
	}
	if len(changes) == 0 {
		// Nothing was recorded for this file: only the baseline snapshot can
		// show that a line predates recording.
		base, err := w.baseline()
		if err != nil {
			return nil, err
		}
		if base.exists {
			entry, ok := base.files[file]
			var aligned []why.Match
			if ok {
				baseText, err := w.text(string(entry.Hash))
				if err != nil {
					return nil, err
				}
				if !baseText.truncated {
					aligned = why.MapLines(baseText.text, current)
				}
			}
			for k, p := range state {
				if p == nil {
					continue
				}
				if aligned == nil || aligned[p.line-1].Line <= 0 {
					finish(k, verdict{kind: "unknown", message: messageUnmatched, confidence: Uncertain})
					continue
				}
				confidence := p.confidence
				if aligned[p.line-1].Normalized {
					confidence = weaker(confidence, Normalized)
				}
				finish(k, verdict{kind: "baseline", message: messageBaseline, confidence: confidence})
			}
			return out, nil
		}
	}
	for k, p := range state {
		if p != nil {
			finish(k, verdict{kind: "baseline", message: messageBaseline, confidence: p.confidence})
		}
	}
	return out, nil
}

func (w *walker) editVerdict(group []change, line int, confidence Confidence) (verdict, error) {
	ch := group[0]
	v := verdict{at: ch.at, confidence: confidence, evidence: ch.evidence()}
	for _, part := range group {
		if part.kind == KindContested {
			v.evidence = Contested // structural records of the change do not say so
		}
		if v.symbol == "" && part.detail != "" && line >= part.start && line <= part.end {
			v.symbol = part.detail
		}
	}
	v.message = evidenceMessages[v.evidence]
	switch v.evidence {
	case Contested, Unreported, Unwatched, Unrecorded:
		v.kind, v.confidence = "unknown", Uncertain
		var err error
		v.candidates, err = w.candidates(ch, v.evidence)
		return v, err
	case ByNoTurn:
		v.kind = "human"
	default:
		v.kind, v.turnID = "turn", ch.turnID
		if v.evidence.Inferred() {
			v.confidence = weaker(confidence, Inferred)
		}
	}
	return v, nil
}
