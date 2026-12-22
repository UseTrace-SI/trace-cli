package engine

import (
	"database/sql"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/UseTrace-SI/trace-cli/internal/blob"
	"github.com/UseTrace-SI/trace-cli/internal/id"
	"github.com/UseTrace-SI/trace-cli/internal/manifest"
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
}

func (e *Engine) RecordChanges(dirty []string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	_, err := e.recordChanges(dirty, false, nil)
	return err
}

func (e *Engine) recordChanges(dirty []string, full bool, tx *sql.Tx) (manifest.Manifest, error) {
	next, changes, err := e.prepareChanges(dirty, full)
	if err != nil {
		return nil, err
	}
	return e.commitPreparedChanges(next, changes, tx, "", "", "")
}

// prepareChanges scans or updates the manifest and computes all file diffs and
// structural classifications. Callers should run this outside any SQLite write
// transaction so filesystem walks, blob I/O, LCS diffing and AST parsing never
// hold the database write lock.
func (e *Engine) prepareChanges(dirty []string, full bool) (manifest.Manifest, []preparedFileChange, error) {
	var next manifest.Manifest
	var err error
	if full || e.current == nil {
		next, err = manifest.Scan(e.Root, nil, e.Blobs)
	} else {
		next, err = manifest.Update(e.current, e.Root, dirty, nil, e.Blobs)
	}
	if err != nil {
		return nil, nil, err
	}
	changes, err := e.prepareManifestChanges(next)
	if err != nil {
		return nil, nil, err
	}
	return next, changes, nil
}

// prepareManifestChanges diffs e.current against next and computes hunks and
// structural symbols for every non-excluded changed path without touching SQLite.
func (e *Engine) prepareManifestChanges(next manifest.Manifest) ([]preparedFileChange, error) {
	if e.current == nil {
		return nil, nil
	}
	added, modified, deleted := manifest.Diff(e.current, next)
	// A keyframe recorded before a path was excluded can list it; scans now
	// skip it, which must not be recorded as a deletion nobody made.
	changed := make([]string, 0, len(added)+len(modified)+len(deleted))
	for _, group := range [][]string{added, modified, deleted} {
		for _, p := range group {
			if !manifest.Excluded(p) {
				changed = append(changed, p)
			}
		}
	}
	if len(changed) == 0 {
		return nil, nil
	}
	prepared := make([]preparedFileChange, 0, len(changed))
	for _, p := range changed {
		oldHash := e.current[p].Hash
		newHash := next[p].Hash
		before, err := e.blobText(oldHash)
		if err != nil {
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
		prepared = append(prepared, preparedFileChange{
			path:     p,
			oldHash:  oldHash,
			newHash:  newHash,
			baseKind: kind,
			hunks:    changedHunks(before, after),
			symbols:  structure.Classify(p, before, after),
		})
	}
	return prepared, nil
}

// commitPreparedChanges persists prepared file-change ops. When tx is nil it
// opens a transaction only when changes exist and updates e.current after
// committing; callers that pass a transaction commit it and update e.current.
func (e *Engine) commitPreparedChanges(next manifest.Manifest, changes []preparedFileChange, tx *sql.Tx, turnID, sessionID, agent string) (manifest.Manifest, error) {
	if e.current == nil || len(changes) == 0 {
		if tx == nil {
			e.current = next
		}
		return next, nil
	}
	owned := tx == nil
	if owned {
		var err error
		tx, err = e.DB.Begin()
		if err != nil {
			return nil, fmt.Errorf("starting change record: %w", err)
		}
		defer tx.Rollback()
	}
	if err := e.writePreparedChanges(tx, changes, turnID, sessionID, agent); err != nil {
		return nil, err
	}
	if owned {
		if err := tx.Commit(); err != nil {
			return nil, fmt.Errorf("committing change record: %w", err)
		}
		e.current = next
	}
	return next, nil
}

// writePreparedChanges persists precomputed file and symbol ops inside tx
// without performing filesystem I/O, blob decoding, diffing or parsing.
func (e *Engine) writePreparedChanges(tx *sql.Tx, changes []preparedFileChange, turnID, sessionID, agent string) error {
	if len(changes) == 0 {
		return nil
	}
	if turnID == "" {
		err := tx.QueryRow(`SELECT t.id,t.session_id,s.agent FROM turns t JOIN sessions s ON s.id=t.session_id
			WHERE s.worktree=? AND t.ended_at IS NULL AND s.ended_at IS NULL ORDER BY t.started_at DESC LIMIT 1`, e.Root).Scan(&turnID, &sessionID, &agent)
		if err != nil && err != sql.ErrNoRows {
			return fmt.Errorf("finding active turn: %w", err)
		}
		if err == sql.ErrNoRows {
			turnID, sessionID = "", ""
		}
	}
	for _, ch := range changes {
		p := ch.path
		kind := ch.baseKind
		opAt := time.Now().UnixMilli()
		if turnID != "" {
			var count int
			err := tx.QueryRow(`SELECT COUNT(*) FROM ops WHERE path=? AND session_id IS NOT NULL
				AND session_id<>? AND at>=? AND at<=?`, p, sessionID, opAt-2000, opAt).Scan(&count)
			if err != nil {
				return fmt.Errorf("checking concurrent edits: %w", err)
			}
			if count > 0 {
				kind = "contested"
			}
		}
		source := "watcher"
		if turnID != "" {
			var n int
			if err := tx.QueryRow("SELECT COUNT(*) FROM ops WHERE turn_id=? AND path=? AND source='tool'", turnID, p).Scan(&n); err != nil {
				return fmt.Errorf("checking tool edit: %w", err)
			}
			if n > 0 {
				source = "tool"
			}
		}
		var tid, sid any
		if turnID != "" {
			tid = turnID
			sid = sessionID
		}
		actor := agent
		if actor == "" {
			actor = "watcher"
		}
		if turnID == "" {
			actor = "human"
		}
		for _, h := range ch.hunks {
			opID, err := id.New()
			if err != nil {
				return err
			}
			var parent any
			var pid string
			if err := tx.QueryRow("SELECT id FROM ops WHERE path=? ORDER BY at DESC, id DESC LIMIT 1", p).Scan(&pid); err == nil {
				parent = pid
			}
			_, err = tx.Exec("INSERT INTO ops(id,turn_id,session_id,path,kind,start_line,end_line,before_hash,after_hash,source,actor,at,parent_op_id) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)", opID, tid, sid, p, kind, h.start, h.end, ch.oldHash, ch.newHash, source, actor, opAt, parent)
			if err != nil {
				return fmt.Errorf("recording file change: %w", err)
			}
		}
		for _, symbol := range ch.symbols {
			opID, err := id.New()
			if err != nil {
				return err
			}
			var parent any
			var pid string
			if err := tx.QueryRow("SELECT id FROM ops WHERE path=? ORDER BY at DESC, id DESC LIMIT 1", p).Scan(&pid); err == nil {
				parent = pid
			}
			_, err = tx.Exec("INSERT INTO ops(id,turn_id,session_id,path,kind,detail,start_line,end_line,before_hash,after_hash,source,actor,at,parent_op_id) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?)",
				opID, tid, sid, p, symbol.Kind, symbol.Name, symbol.StartLine, symbol.EndLine, ch.oldHash, ch.newHash, source, actor, time.Now().UnixMilli(), parent)
			if err != nil {
				return fmt.Errorf("recording structural change: %w", err)
			}
		}
	}
	return nil
}
