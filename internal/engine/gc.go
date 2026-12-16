package engine

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/UseTrace-SI/trace-cli/internal/blob"
	"github.com/UseTrace-SI/trace-cli/internal/id"
	"github.com/UseTrace-SI/trace-cli/internal/manifest"
	"github.com/UseTrace-SI/trace-cli/internal/platform"
	"github.com/UseTrace-SI/trace-cli/internal/repo"
)

type GCResult struct {
	RemovedKeyframes int `json:"removed_keyframes"`
	RemovedBlobs     int `json:"removed_blobs"`
	// BusyBlobs counts unreferenced objects left in place because another
	// process had them open (Windows); the next collection removes them.
	BusyBlobs       int  `json:"busy_blobs,omitempty"`
	RemovedSessions int  `json:"removed_sessions"`
	DryRun          bool `json:"dry_run"`
}

// GCOptions selects what GC removes.
type GCOptions struct {
	KeepDays int
	DryRun   bool
	// MinBlobAge keeps unreferenced objects modified more recently than this.
	// Another Trace process can be storing objects for a keyframe it has not
	// recorded yet; an unattended collection must not race it.
	MinBlobAge time.Duration
}

func (e *Engine) GC(keepDays int, dryRun bool) (GCResult, error) {
	return e.GCWith(GCOptions{KeepDays: keepDays, DryRun: dryRun})
}

// GCWith removes expired keyframes and the objects no remaining keyframe or
// operation references.
func (e *Engine) GCWith(opts GCOptions) (GCResult, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	keepDays, dryRun := opts.KeepDays, opts.DryRun
	if keepDays < 0 {
		return GCResult{}, fmt.Errorf("keep-days must be nonnegative")
	}
	result := GCResult{DryRun: dryRun}
	if !dryRun {
		lock, err := repo.LockRestore(e.Root)
		if err != nil {
			return result, err
		}
		defer lock.Close()
	}
	cutoff := time.Now().AddDate(0, 0, -keepDays).UnixMilli()
	rows, err := e.DB.Query(`SELECT k.id,COALESCE(k.turn_id,''),COALESCE(t.session_id,'') FROM keyframes k
		LEFT JOIN turns t ON t.id=k.turn_id
		WHERE k.seq!=0 AND k.created_at<? AND NOT EXISTS(SELECT 1 FROM commits c WHERE c.keyframe_id=k.id)
 AND NOT EXISTS(SELECT 1 FROM rewind_plans p WHERE p.safety_id=k.id AND p.pending=1)
 AND NOT EXISTS(SELECT 1 FROM comments c WHERE c.turn_id=k.turn_id)
 AND NOT EXISTS(SELECT 1 FROM trails t WHERE k.seq BETWEEN min(t.base_step,t.head_step) AND max(t.base_step,t.head_step))`, cutoff)
	if err != nil {
		return result, fmt.Errorf("finding old keyframes: %w", err)
	}
	type victim struct{ id, turnID, sessionID string }
	var victims []victim
	for rows.Next() {
		var v victim
		if err := rows.Scan(&v.id, &v.turnID, &v.sessionID); err != nil {
			rows.Close()
			return result, err
		}
		victims = append(victims, v)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return result, err
	}
	rows.Close()
	result.RemovedKeyframes = len(victims)
	if dryRun {
		return result, nil
	}
	var current manifest.Manifest
	if len(victims) > 0 {
		// Keep a full scan of the current tree before removing historical snapshots.
		var err error
		current, err = manifest.Scan(e.Root, nil, e.Blobs)
		if err != nil {
			return result, err
		}
		h, err := current.Save(e.Blobs)
		if err != nil {
			return result, err
		}
		keyID, err := id.New()
		if err != nil {
			return result, err
		}
		gitHead := e.head()
		tx, err := e.DB.Begin()
		if err != nil {
			return result, err
		}
		defer tx.Rollback()
		var seq int64
		if err := tx.QueryRow("SELECT COALESCE(MAX(seq),0)+1 FROM keyframes").Scan(&seq); err != nil {
			return result, err
		}
		if _, err := tx.Exec("INSERT INTO keyframes(id,seq,manifest_hash,git_head,tag,created_at) VALUES(?,?,?,?,?,?)", keyID, seq, h, gitHead, "gc-safety", time.Now().UnixMilli()); err != nil {
			return result, fmt.Errorf("saving GC safety keyframe: %w", err)
		}
		removedSessions := map[string]bool{}
		for _, v := range victims {
			if v.sessionID != "" {
				removedSessions[v.sessionID] = true
			}
			if v.turnID != "" {
				if _, err := tx.Exec("UPDATE ops SET parent_op_id=NULL WHERE parent_op_id IN (SELECT id FROM ops WHERE turn_id=?)", v.turnID); err != nil {
					return result, err
				}
				if _, err := tx.Exec("DELETE FROM sync_updates WHERE table_name='ops' AND row_id IN (SELECT id FROM ops WHERE turn_id=?)", v.turnID); err != nil {
					return result, fmt.Errorf("removing obsolete operation updates: %w", err)
				}
				if _, err := tx.Exec("DELETE FROM sync_updates WHERE table_name='turns' AND row_id=?", v.turnID); err != nil {
					return result, fmt.Errorf("removing obsolete turn update: %w", err)
				}
				if _, err := tx.Exec("DELETE FROM messages WHERE turn_id=?", v.turnID); err != nil {
					return result, fmt.Errorf("removing obsolete messages: %w", err)
				}
				if _, err := tx.Exec("DELETE FROM spans WHERE turn_id=?", v.turnID); err != nil {
					return result, fmt.Errorf("removing obsolete spans: %w", err)
				}
				if _, err := tx.Exec("DELETE FROM ops WHERE turn_id=?", v.turnID); err != nil {
					return result, err
				}
			}
			if _, err := tx.Exec("DELETE FROM keyframes WHERE id=?", v.id); err != nil {
				return result, err
			}
			if v.turnID != "" {
				if _, err := tx.Exec("DELETE FROM turns WHERE id=?", v.turnID); err != nil {
					return result, err
				}
			}
		}
		// Only drop session child rows and sync_updates when the session has no
		// remaining turns; delete FK children before the parent session row.
		for sessionID := range removedSessions {
			var remaining int
			if err := tx.QueryRow("SELECT count(*) FROM turns WHERE session_id=?", sessionID).Scan(&remaining); err != nil {
				return result, fmt.Errorf("counting remaining turns: %w", err)
			}
			if remaining > 0 {
				continue
			}
			if _, err := tx.Exec("DELETE FROM transcript_offsets WHERE session_id=?", sessionID); err != nil {
				return result, fmt.Errorf("removing obsolete transcript offsets: %w", err)
			}
			if _, err := tx.Exec("DELETE FROM messages WHERE session_id=?", sessionID); err != nil {
				return result, fmt.Errorf("removing obsolete session messages: %w", err)
			}
			if _, err := tx.Exec("DELETE FROM spans WHERE session_id=?", sessionID); err != nil {
				return result, fmt.Errorf("removing obsolete session spans: %w", err)
			}
			if _, err := tx.Exec("DELETE FROM sync_updates WHERE table_name='sessions' AND row_id=?", sessionID); err != nil {
				return result, fmt.Errorf("removing obsolete session updates: %w", err)
			}
			res, err := tx.Exec("DELETE FROM sessions WHERE id=?", sessionID)
			if err != nil {
				return result, fmt.Errorf("removing empty session: %w", err)
			}
			deleted, err := res.RowsAffected()
			if err != nil {
				return result, err
			}
			if deleted > 0 {
				result.RemovedSessions++
			}
		}
		if err := tx.Commit(); err != nil {
			return result, err
		}
	}
	// Remove any orphaned or expired spans left behind by prior collections.
	if _, err := e.DB.Exec(`DELETE FROM spans
		WHERE (turn_id != '' AND turn_id NOT IN (SELECT id FROM turns))
		   OR (session_id != '' AND session_id NOT IN (SELECT id FROM sessions))
		   OR (session_id = '' AND turn_id = '' AND start_ms < ?)`, cutoff); err != nil {
		return result, fmt.Errorf("removing orphaned spans: %w", err)
	}
	marked := map[blob.Hash]bool{}
	rows, err = e.DB.Query("SELECT manifest_hash FROM keyframes UNION SELECT target_hash FROM rewind_plans")
	if err != nil {
		return result, err
	}
	var hashes []string
	for rows.Next() {
		var h string
		if err := rows.Scan(&h); err != nil {
			rows.Close()
			return result, err
		}
		hashes = append(hashes, h)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return result, err
	}
	rows.Close()
	for _, hash := range hashes {
		marked[blob.Hash(hash)] = true
		m, err := manifest.Load(blob.Hash(hash), e.Blobs)
		if err != nil {
			return result, err
		}
		for _, entry := range m {
			marked[entry.Hash] = true
		}
	}
	rows, err = e.DB.Query("SELECT COALESCE(before_hash,''),COALESCE(after_hash,'') FROM ops")
	if err != nil {
		return result, err
	}
	for rows.Next() {
		var a, b string
		if err := rows.Scan(&a, &b); err != nil {
			rows.Close()
			return result, err
		}
		if a != "" {
			marked[blob.Hash(a)] = true
		}
		if b != "" {
			marked[blob.Hash(b)] = true
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return result, err
	}
	rows.Close()
	parents := make([]blob.Hash, 0, len(marked))
	for hash := range marked {
		parents = append(parents, hash)
	}
	for _, hash := range parents {
		children, err := e.Blobs.Chunks(hash)
		if err != nil {
			return result, fmt.Errorf("marking chunks for %s: %w", hash, err)
		}
		for _, child := range children {
			marked[child] = true
		}
	}
	objects := e.Blobs.Dir()
	if objects == "" {
		objects = filepath.Join(repo.TraceDir(e.Root), "objects")
	}
	err = filepath.WalkDir(objects, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(objects, p)
		if err != nil {
			return err
		}
		dir, file := filepath.Split(rel)
		prefix := filepath.Base(filepath.Clean(dir))
		hash := blob.Hash(prefix + file)
		if len(hash) != 64 || marked[hash] {
			return nil
		}
		if opts.MinBlobAge > 0 {
			info, err := d.Info()
			if err != nil || time.Since(info.ModTime()) < opts.MinBlobAge {
				return nil
			}
		}
		if err := os.Remove(p); err != nil {
			// Windows cannot remove a file another process has open, such as
			// a blob a concurrent restore is reading. It stays unreferenced,
			// so the next collection removes it.
			if platform.IsSharingViolation(err) {
				result.BusyBlobs++
				return nil
			}
			return fmt.Errorf("removing unused blob: %w", err)
		}
		result.RemovedBlobs++
		return nil
	})
	if err != nil {
		return result, err
	}
	if len(victims) > 0 {
		e.current = current
		if err := os.WriteFile(filepath.Join(repo.TraceDir(e.Root), "force-scan"), []byte("1\n"), 0600); err != nil {
			return result, fmt.Errorf("marking full scan after GC: %w", err)
		}
	}
	return result, nil
}
