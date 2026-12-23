package engine

import (
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/UseTrace-SI/trace-cli/internal/attribution"
	"github.com/UseTrace-SI/trace-cli/internal/blob"
	"github.com/UseTrace-SI/trace-cli/internal/manifest"
)

// CatchUp records what changed while nothing was watching the worktree. The
// recorder calls it when it starts to watch: otherwise the next turn to end
// would find those changes and be credited with them.
func (e *Engine) CatchUp() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.catchUp()
}

func (e *Engine) catchUp() error {
	e.watched = true
	if e.current == nil {
		return nil // no baseline to compare with
	}
	last, err := e.replayChanges()
	if err != nil {
		return err
	}
	now := time.Now().UnixMilli()
	next, skipped, err := manifest.ScanSkipping(e.Root, nil, e.Blobs)
	if err != nil {
		return err
	}
	for p, entry := range next {
		// The record of a change does not include the permissions.
		if known, ok := e.current[p]; ok && known.Hash == entry.Hash {
			e.current[p] = entry
		}
	}
	changes, err := e.prepareManifestChanges(next, skipped)
	if err != nil {
		return err
	}
	earlier, changes, later := e.dateChanges(changes, last, now)
	if err := e.commitChanges(next, slices.Concat(earlier, changes, later), attribution.SourceUnwatched); err != nil {
		return err
	}
	return e.endAbandonedTurns(now)
}

// replayChanges applies the changes recorded after the latest snapshot to
// e.current, which Open loads from that snapshot, so that they are not
// recorded twice. It returns the time of the latest record.
func (e *Engine) replayChanges() (int64, error) {
	var last int64
	var snapshot string
	if err := e.DB.QueryRow("SELECT id,created_at FROM keyframes ORDER BY seq DESC LIMIT 1").Scan(&snapshot, &last); err != nil {
		return 0, fmt.Errorf("finding the latest snapshot: %w", err)
	}
	// IDs sort by the time they were made, which is when a change was
	// recorded; its own time can be earlier.
	rows, err := e.DB.Query(`SELECT path,COALESCE(after_hash,''),at FROM ops
		WHERE id>? AND path<>'' AND (after_hash IS NOT NULL OR source='`+attribution.SourceUnrecorded+`') ORDER BY id`, snapshot)
	if err != nil {
		return 0, fmt.Errorf("reading changes since the latest snapshot: %w", err)
	}
	defer rows.Close()
	current := maps.Clone(e.current)
	for rows.Next() {
		var p, after string
		var at int64
		if err := rows.Scan(&p, &after, &at); err != nil {
			return 0, fmt.Errorf("reading changes since the latest snapshot: %w", err)
		}
		last = max(last, at)
		if after == "" {
			delete(current, p)
			continue
		}
		entry := current[p]
		entry.Hash = blob.Hash(after)
		current[p] = entry
	}
	if err := rows.Err(); err != nil {
		return 0, fmt.Errorf("reading changes since the latest snapshot: %w", err)
	}
	e.current = current
	return last, nil
}
