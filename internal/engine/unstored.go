package engine

import (
	"database/sql"
	"errors"
	"fmt"
	"math"
	"slices"

	"github.com/UseTrace-SI/trace-cli/internal/attribution"
	"github.com/UseTrace-SI/trace-cli/internal/blob"
	"github.com/UseTrace-SI/trace-cli/internal/manifest"
)

// Unstored is a file that changed while Trace could not store its content.
// Its last such change is recorded without hashes, and the reason as its kind.
type Unstored struct {
	Path   string `json:"path"`
	Reason string `json:"reason"`
	At     int64  `json:"changed_at"`
	// TurnID is the turn that was running when the file changed.
	TurnID string `json:"turn_id,omitempty"`
}

func (u Unstored) String() string {
	why := "not readable"
	if u.Reason == manifest.TooLarge {
		why = "larger than TRACE_MAX_FILE_BYTES"
	}
	return u.Path + " (" + why + ")"
}

// Unstored returns the files whose present content Trace could not store.
func (e *Engine) Unstored() ([]Unstored, error) {
	files, err := e.unstoredAt(math.MaxInt64)
	if err != nil || len(files) == 0 {
		return files, err
	}
	paths := make([]string, len(files))
	for i, file := range files {
		paths[i] = file.Path
	}
	// Leaving a file out by choice is no gap.
	excluded, err := manifest.LeftOut(e.Root, paths)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(files, func(u Unstored) bool { return excluded[u.Path] || e.isGone(u.Path) }), nil
}

// UnstoredAt returns the files that existed at a step without their content
// being recorded.
func (e *Engine) UnstoredAt(step int64) ([]Unstored, error) {
	at, err := e.stepTime(step)
	if err != nil {
		return nil, err
	}
	return e.unstoredAt(at)
}

func (e *Engine) stepTime(step int64) (int64, error) {
	var at int64
	if err := e.DB.QueryRow("SELECT created_at FROM keyframes WHERE seq=?", step).Scan(&at); err != nil {
		return 0, fmt.Errorf("finding step %d: %w", step, err)
	}
	return at, nil
}

func (e *Engine) unstoredAt(at int64) ([]Unstored, error) {
	rows, err := e.DB.Query(`SELECT path,kind,at,COALESCE(turn_id,'') FROM ops o
		WHERE source='`+attribution.SourceUnrecorded+`' AND before_hash IS NULL AND after_hash IS NULL AND at<=?1
		AND NOT EXISTS(SELECT 1 FROM ops n WHERE n.path=o.path AND n.at>=o.at AND n.at<=?1 AND (n.at>o.at OR n.id>o.id)
			AND (n.source='`+attribution.SourceUnrecorded+`' OR n.before_hash IS NOT NULL OR n.after_hash IS NOT NULL))
		ORDER BY path`, at)
	if err != nil {
		return nil, fmt.Errorf("finding files without recorded content: %w", err)
	}
	defer rows.Close()
	files := []Unstored{}
	for rows.Next() {
		var u Unstored
		if err := rows.Scan(&u.Path, &u.Reason, &u.At, &u.TurnID); err != nil {
			return nil, fmt.Errorf("reading files without recorded content: %w", err)
		}
		if !manifest.Excluded(u.Path) {
			files = append(files, u)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("reading files without recorded content: %w", err)
	}
	return files, nil
}

// lastStored is the content a file had when Trace could last store it.
func (e *Engine) lastStored(path string) (blob.Hash, error) {
	var hash blob.Hash
	err := e.DB.QueryRow(`SELECT COALESCE(after_hash,'') FROM ops WHERE path=? AND (before_hash IS NOT NULL OR after_hash IS NOT NULL)
		ORDER BY at DESC,id DESC LIMIT 1`, path).Scan(&hash)
	if errors.Is(err, sql.ErrNoRows) {
		// It had not changed since Trace was set up.
		err = e.DB.QueryRow("SELECT manifest_hash FROM keyframes WHERE seq=0").Scan(&hash)
		if errors.Is(err, sql.ErrNoRows) {
			return "", nil
		}
		if err == nil {
			var first manifest.Manifest
			first, err = manifest.Load(hash, e.Blobs)
			hash = first[path].Hash
		}
	}
	if err != nil {
		return "", fmt.Errorf("finding the last recorded content of %s: %w", path, err)
	}
	return hash, nil
}

// RestorableAt returns the files of a step as they can be restored over
// current. A file that existed at the step, but whose content is not
// recorded, stays as it is in current; the second result lists those.
func (e *Engine) RestorableAt(step int64, current manifest.Manifest) (manifest.Manifest, []Unstored, error) {
	tree, err := e.treeAt(step)
	if err != nil {
		return nil, nil, err
	}
	return tree.Over(current), tree.Unstored, nil
}
