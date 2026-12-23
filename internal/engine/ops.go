package engine

import (
	"cmp"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/UseTrace-SI/trace-cli/internal/attribution"
	"github.com/UseTrace-SI/trace-cli/internal/blob"
	"github.com/UseTrace-SI/trace-cli/internal/id"
	"github.com/UseTrace-SI/trace-cli/internal/manifest"
	"github.com/UseTrace-SI/trace-cli/internal/repo"
	"github.com/UseTrace-SI/trace-cli/internal/structure"
)

type hunk struct{ start, end int }

func lines(s string) []string {
	if s == "" {
		return nil
	}
	return strings.Split(strings.TrimSuffix(s, "\n"), "\n")
}

func changedHunks(before, after string) []hunk {
	a, b := lines(before), lines(after)
	n, m := len(a), len(b)
	prefix := 0
	for prefix < n && prefix < m && a[prefix] == b[prefix] {
		prefix++
	}
	suffix := 0
	for suffix < n-prefix && suffix < m-prefix && a[n-suffix-1] == b[m-suffix-1] {
		suffix++
	}
	a, b = a[prefix:n-suffix], b[prefix:m-suffix]
	n, m = len(a), len(b)
	if n == 0 && m == 0 {
		return nil
	}
	if n > 2000 || m > 2000 {
		if m == 0 {
			return []hunk{{0, 0}}
		}
		return []hunk{{prefix + 1, prefix + m}}
	}
	dp := make([][]int, n+1)
	for i := range dp {
		dp[i] = make([]int, m+1)
	}
	for i := n - 1; i >= 0; i-- {
		for j := m - 1; j >= 0; j-- {
			if a[i] == b[j] {
				dp[i][j] = dp[i+1][j+1] + 1
			} else if dp[i+1][j] >= dp[i][j+1] {
				dp[i][j] = dp[i+1][j]
			} else {
				dp[i][j] = dp[i][j+1]
			}
		}
	}
	var out []hunk
	for i, j := 0, 0; i < n || j < m; {
		if i < n && j < m && a[i] == b[j] {
			i++
			j++
			continue
		}
		start := j
		for i < n || j < m {
			if i < n && j < m && a[i] == b[j] {
				break
			}
			if i < n && (j == m || dp[i+1][j] >= dp[i][j+1]) {
				i++
			} else {
				j++
			}
		}
		if j > start {
			out = append(out, hunk{prefix + start + 1, prefix + j})
		} else {
			out = append(out, hunk{0, 0})
		}
	}
	return out
}

func (e *Engine) blobText(h blob.Hash) (string, error) {
	if h == "" {
		return "", nil
	}
	r, err := e.Blobs.Get(h)
	if err != nil {
		return "", err
	}
	defer r.Close()
	b, err := io.ReadAll(io.LimitReader(r, 1<<20))
	if err != nil {
		return "", fmt.Errorf("reading changed blob: %w", err)
	}
	return string(b), nil
}

type preparedFileChange struct {
	path     string
	oldHash  blob.Hash
	newHash  blob.Hash
	baseKind string
	hunks    []hunk
	symbols  []structure.Change
	at       int64 // when the file changed, as far as known
	undated  bool  // at is only when the change was found
	// unrecorded marks a change whose content before or after it could not be
	// stored. unstored is why, when that is the content after it, and noted the
	// record of the file's previous change when that has the same gap.
	unrecorded bool
	unstored   string
	noted      *Unstored
}

// RecordChanges records the current content of files that just changed.
func (e *Engine) RecordChanges(dirty []string) error {
	now := time.Now()
	changed := make(map[string]time.Time, len(dirty))
	for _, p := range dirty {
		changed[p] = now
	}
	return e.RecordChangesAt(changed)
}

// RecordChangesAt records the current content of files and when each changed.
func (e *Engine) RecordChangesAt(changed map[string]time.Time) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.recordChangesAt(changed, attribution.SourceWatcher)
}

// recordChangesAt records changes with the given source when no turn was
// running.
func (e *Engine) recordChangesAt(changed map[string]time.Time, outside string) error {
	next, changes, err := e.prepareChanges(slices.Sorted(maps.Keys(changed)), false)
	if err != nil {
		return err
	}
	now := time.Now().UnixMilli()
	at := make(map[string]int64, len(changed))
	for p, t := range changed {
		if rel, err := repo.RelativePath(e.Root, p); err == nil {
			at[rel] = min(t.UnixMilli(), now)
		}
	}
	for i := range changes {
		ch := &changes[i]
		if ch.at = at[ch.path]; ch.at == 0 {
			ch.at = now
		}
		ch.at = e.seenAt(ch.path, ch.at)
	}
	return e.commitChanges(next, changes, outside)
}

// prepareChanges scans or updates the manifest and computes all file diffs and
// structural classifications. Callers should run this outside any SQLite write
// transaction so filesystem walks, blob I/O, LCS diffing and AST parsing never
// hold the database write lock.
func (e *Engine) prepareChanges(dirty []string, full bool) (manifest.Manifest, []preparedFileChange, error) {
	var next manifest.Manifest
	var skipped []manifest.Skipped
	var err error
	if full || e.current == nil {
		next, skipped, err = manifest.ScanSkipping(e.Root, nil, e.Blobs)
	} else {
		next, skipped, err = manifest.UpdateSkipping(e.current, e.Root, dirty, nil, e.Blobs)
	}
	if err != nil {
		return nil, nil, err
	}
	changes, err := e.prepareManifestChanges(next, skipped)
	if err != nil {
		return nil, nil, err
	}
	return next, changes, nil
}

// prepareManifestChanges diffs e.current against next and computes hunks and
// structural symbols for every non-excluded changed path without writing to
// SQLite. The skipped files exist, but next could not store them.
func (e *Engine) prepareManifestChanges(next manifest.Manifest, skipped []manifest.Skipped) ([]preparedFileChange, error) {
	if e.current == nil {
		return nil, nil
	}
	known, err := e.unstoredAt(math.MaxInt64)
	if err != nil {
		return nil, err
	}
	noted := make(map[string]*Unstored, len(known))
	for i := range known {
		noted[known[i].Path] = &known[i]
	}
	prepared := []preparedFileChange{}
	unstored := make(map[string]bool, len(skipped))
	for _, file := range skipped {
		unstored[file.Path] = true
		prepared = append(prepared, preparedFileChange{path: file.Path, unrecorded: true, unstored: file.Reason, noted: noted[file.Path]})
	}
	for _, file := range known {
		if _, stored := next[file.Path]; stored || unstored[file.Path] || !e.isGone(file.Path) {
			continue
		}
		prepared = append(prepared, preparedFileChange{path: file.Path, unrecorded: true, baseKind: "delete", hunks: []hunk{{}}})
	}
	added, modified, deleted := manifest.Diff(e.current, next)
	// A keyframe recorded before a path was excluded can list it; scans now
	// skip it, which must not be recorded as a deletion nobody made.
	changed := make([]string, 0, len(added)+len(modified)+len(deleted))
	for _, group := range [][]string{added, modified, deleted} {
		for _, p := range group {
			if !manifest.Excluded(p) && !unstored[p] {
				changed = append(changed, p)
			}
		}
	}
	for _, p := range changed {
		oldHash := e.current[p].Hash
		if noted[p] != nil {
			var err error
			if oldHash, err = e.lastStored(p); err != nil {
				return nil, err
			}
		}
		newHash := next[p].Hash
		before, err := e.blobText(oldHash)
		// Without the former content nothing can be compared, but failing here
		// would lose this turn and all later ones.
		lost := errors.Is(err, fs.ErrNotExist)
		if err != nil && !lost {
			return nil, err
		}
		after, err := e.blobText(newHash)
		if err != nil {
			return nil, err
		}
		kind := "modify"
		if oldHash == "" {
			kind = "add"
		} else if newHash == "" {
			kind = "delete"
		}
		ch := preparedFileChange{path: p, oldHash: oldHash, newHash: newHash, baseKind: kind, hunks: changedHunks(before, after)}
		if lost {
			ch.oldHash, ch.hunks = "", nil
		}
		// No line differs when the file is empty, only its last newline changed
		// or the change is past what is compared. It is recorded all the same:
		// a revert has to know of it, and the content must stay in use. A file
		// that could not be stored can also have its former content again.
		if len(ch.hunks) == 0 && (oldHash != newHash || noted[p] != nil) {
			ch.hunks = []hunk{{}}
		}
		if noted[p] != nil || lost {
			ch.unrecorded = true
		} else {
			ch.symbols = structure.Classify(p, before, after)
		}
		prepared = append(prepared, ch)
	}
	return prepared, nil
}

// isGone reports whether no file is left at a repository path.
func (e *Engine) isGone(rel string) bool {
	_, err := os.Lstat(filepath.Join(e.Root, filepath.FromSlash(rel)))
	return errors.Is(err, fs.ErrNotExist)
}

// commitChanges records changes and makes next the state that later changes
// are compared with.
func (e *Engine) commitChanges(next manifest.Manifest, changes []preparedFileChange, outside string) error {
	if len(changes) > 0 {
		tx, err := e.DB.Begin()
		if err != nil {
			return fmt.Errorf("starting change record: %w", err)
		}
		defer tx.Rollback()
		if err := e.writeSeenChanges(tx, changes, outside); err != nil {
			return err
		}
		if err := tx.Commit(); err != nil {
			return fmt.Errorf("committing change record: %w", err)
		}
	}
	e.current = next
	return nil
}

// writeSeenChanges records each change in the latest turn that was running
// when it was made. A change made outside every turn gets the source outside,
// and one made while the running turns had long been silent has no known author.
func (e *Engine) writeSeenChanges(tx *sql.Tx, changes []preparedFileChange, outside string) error {
	open, err := e.openTurns(tx)
	if err != nil {
		return err
	}
	if outside == attribution.SourceUnwatched {
		// Nothing shows that the change was made by a turn that was open. Its
		// tool calls can still account for it when it ends.
		open = nil
	}
	for i := range changes {
		var turn turnWindow
		source := outside
		for _, w := range open {
			at := notBefore(changes[i].at, w.start)
			if w.start > at {
				continue
			}
			if !w.silentAt(at) {
				turn, changes[i].at = w, at
				break
			}
			source = attribution.SourceUnreported
		}
		if _, _, err := e.writeChanges(tx, changes[i:i+1], turn, source); err != nil {
			return err
		}
	}
	return nil
}

// openTurns returns the worktree's running turns, the latest first.
func (e *Engine) openTurns(tx *sql.Tx) ([]turnWindow, error) {
	rows, err := tx.Query(`SELECT t.id,t.session_id,s.agent,t.started_at,
		COALESCE((SELECT MAX(end_ms) FROM spans WHERE turn_id=t.id AND operation='execute_tool'),0) FROM sessions s JOIN turns t ON t.session_id=s.id
		WHERE s.worktree=? AND s.ended_at IS NULL AND t.ended_at IS NULL ORDER BY t.started_at DESC,t.id DESC`, e.Root)
	if err != nil {
		return nil, fmt.Errorf("finding active turns: %w", err)
	}
	defer rows.Close()
	var open []turnWindow
	for rows.Next() {
		var w turnWindow
		if err := rows.Scan(&w.id, &w.session, &w.agent, &w.start, &w.heard); err != nil {
			return nil, fmt.Errorf("reading active turns: %w", err)
		}
		open = append(open, w)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("reading active turns: %w", err)
	}
	return open, nil
}

// writeChanges persists precomputed file and symbol ops inside tx without
// performing filesystem I/O, blob decoding, diffing or parsing. It returns the
// ops it wrote, and those whose time is not known. Who made a change that no
// tool call has named yet is settled when the turn ends (creditChanges).
func (e *Engine) writeChanges(tx *sql.Tx, changes []preparedFileChange, turn turnWindow, outside string) (written, undated map[string]bool, err error) {
	written, undated = map[string]bool{}, map[string]bool{}
	turnID, sessionID := turn.id, turn.session
	for _, ch := range changes {
		p := ch.path
		kind := ch.baseKind
		opAt := ch.at
		source, actor := outside, "human"
		if outside == attribution.SourceUnwatched || outside == attribution.SourceUnreported {
			actor = "unknown"
		}
		var tid, sid any
		if turnID != "" {
			tid, sid = turnID, sessionID
			source, actor = attribution.SourceTurn, cmp.Or(turn.agent, "watcher")
		}
		if ch.unrecorded {
			source, actor = attribution.SourceUnrecorded, "unknown"
		}
		if ch.unstored != "" {
			// One record is enough until the file is stored again or changes in
			// another turn.
			if ch.noted != nil && (turnID == "" || turnID == ch.noted.TurnID) {
				continue
			}
			opID, err := id.New()
			if err != nil {
				return nil, nil, err
			}
			if _, err := tx.Exec("INSERT INTO ops(id,turn_id,session_id,path,kind,source,actor,at) VALUES(?,?,?,?,?,?,?,?)", opID, tid, sid, p, ch.unstored, source, actor, opAt); err != nil {
				return nil, nil, fmt.Errorf("recording a file that cannot be stored: %w", err)
			}
			continue
		}
		record := func(opID string) {
			written[opID] = true
			if ch.undated {
				undated[opID] = true
			}
		}
		for _, h := range ch.hunks {
			opID, err := id.New()
			if err != nil {
				return nil, nil, err
			}
			record(opID)
			var parent any
			var pid string
			if err := tx.QueryRow("SELECT id FROM ops WHERE path=? ORDER BY at DESC, id DESC LIMIT 1", p).Scan(&pid); err == nil {
				parent = pid
			}
			_, err = tx.Exec("INSERT INTO ops(id,turn_id,session_id,path,kind,start_line,end_line,before_hash,after_hash,source,actor,at,parent_op_id) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)", opID, tid, sid, p, kind, h.start, h.end, ch.oldHash, ch.newHash, source, actor, opAt, parent)
			if err != nil {
				return nil, nil, fmt.Errorf("recording file change: %w", err)
			}
		}
		for _, symbol := range ch.symbols {
			opID, err := id.New()
			if err != nil {
				return nil, nil, err
			}
			record(opID)
			var parent any
			var pid string
			if err := tx.QueryRow("SELECT id FROM ops WHERE path=? ORDER BY at DESC, id DESC LIMIT 1", p).Scan(&pid); err == nil {
				parent = pid
			}
			_, err = tx.Exec("INSERT INTO ops(id,turn_id,session_id,path,kind,detail,start_line,end_line,before_hash,after_hash,source,actor,at,parent_op_id) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?)",
				opID, tid, sid, p, symbol.Kind, symbol.Name, symbol.StartLine, symbol.EndLine, ch.oldHash, ch.newHash, source, actor, opAt, parent)
			if err != nil {
				return nil, nil, fmt.Errorf("recording structural change: %w", err)
			}
		}
	}
	return written, undated, nil
}
