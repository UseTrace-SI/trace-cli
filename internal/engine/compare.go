package engine

import (
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/UseTrace-SI/trace-cli/internal/manifest"
)

// Tree is the working tree at one moment, or the files of a step.
type Tree struct {
	Files manifest.Manifest
	// Unstored files exist as well, but their content could not be stored.
	Unstored []Unstored
	at       int64
}

// Difference is how one tree differs from another.
type Difference struct {
	Before, After            manifest.Manifest
	Added, Modified, Deleted []string
	// Unstored files differ too, but the content on one side is not recorded.
	Unstored []Unstored
}

// Paths returns the added, modified and deleted files, sorted.
func (d Difference) Paths() []string {
	paths := append(append(append([]string{}, d.Added...), d.Modified...), d.Deleted...)
	slices.Sort(paths)
	return paths
}

// ChangedFile is a path with the mark "A" (added), "M" (modified) or "D"
// (deleted).
type ChangedFile struct{ Mark, Path string }

// Marked returns the files of Paths with their marks.
func (d Difference) Marked() []ChangedFile {
	files := make([]ChangedFile, 0, len(d.Added)+len(d.Modified)+len(d.Deleted))
	for _, group := range []struct {
		mark  string
		paths []string
	}{{"A", d.Added}, {"M", d.Modified}, {"D", d.Deleted}} {
		for _, path := range group.paths {
			files = append(files, ChangedFile{group.mark, path})
		}
	}
	slices.SortFunc(files, func(a, b ChangedFile) int { return strings.Compare(a.Path, b.Path) })
	return files
}

// WorkingTree compares files by content without saving them.
func (e *Engine) WorkingTree() (Tree, error) {
	return e.workingTree(manifest.Inspect(e.Root))
}

// CaptureWorkingTree also saves the files so a fork can copy the exact
// contents that were compared, even if the source changes in the meantime.
func (e *Engine) CaptureWorkingTree() (Tree, error) {
	return e.workingTree(manifest.ScanSkipping(e.Root, nil, e.Blobs))
}

func (e *Engine) workingTree(files manifest.Manifest, skipped []manifest.Skipped, err error) (Tree, error) {
	if err != nil {
		return Tree{}, err
	}
	tree := Tree{Files: files.WithoutExcluded(), at: time.Now().UnixMilli()}
	for _, file := range skipped {
		tree.Unstored = append(tree.Unstored, Unstored{Path: file.Path, Reason: file.Reason, At: e.changedAt(file.Path)})
	}
	return tree, nil
}

// Over returns the tree's files. Those whose content is not known are as they
// are in current.
func (t Tree) Over(current manifest.Manifest) manifest.Manifest {
	files := maps.Clone(t.Files)
	for _, file := range t.Unstored {
		if entry, ok := current[file.Path]; ok {
			files[file.Path] = entry
		}
	}
	return files
}

// AtStep reports whether a tree has the files of a step, as far as recorded.
func (e *Engine) AtStep(tree Tree, step int64) (bool, error) {
	at, err := e.treeAt(step)
	if err != nil {
		return false, err
	}
	d := compare(at, tree)
	return len(d.Paths())+len(d.Unstored) == 0, nil
}

// treeAt reads the files of a step. It leaves out what Trace no longer
// captures: a restore leaves such a file alone, so its result must not claim
// to hold it.
func (e *Engine) treeAt(step int64) (Tree, error) {
	files, err := e.ManifestAt(step)
	if err != nil {
		return Tree{}, err
	}
	at, err := e.stepTime(step)
	if err != nil {
		return Tree{}, err
	}
	unstored, err := e.unstoredAt(at)
	return Tree{Files: files.WithoutExcluded(), Unstored: unstored, at: at}, err
}

// Compare returns how step to differs from step from.
func (e *Engine) Compare(from, to int64) (Difference, error) {
	before, err := e.treeAt(from)
	if err != nil {
		return Difference{}, fmt.Errorf("loading step %d: %w", from, err)
	}
	after, err := e.treeAt(to)
	if err != nil {
		return Difference{}, fmt.Errorf("loading step %d: %w", to, err)
	}
	return compare(before, after), nil
}

// StepChanges returns how a step differs from the one before it.
func (e *Engine) StepChanges(step int64) (Difference, error) {
	var previous int64
	err := e.DB.QueryRow("SELECT seq FROM keyframes WHERE seq<? ORDER BY seq DESC LIMIT 1", step).Scan(&previous)
	if errors.Is(err, sql.ErrNoRows) {
		after, err := e.treeAt(step)
		if err != nil {
			return Difference{}, fmt.Errorf("loading step %d: %w", step, err)
		}
		return compare(Tree{Files: manifest.Manifest{}}, after), nil
	}
	if err != nil {
		return Difference{}, fmt.Errorf("finding the step before %d: %w", step, err)
	}
	return e.Compare(previous, step)
}

// NotCredited returns which of the files a step changed are not known to have
// been changed by its turn. A person or another agent can have changed them
// since the step before. A step without a turn has none.
func (e *Engine) NotCredited(step int64, changed []string) ([]string, error) {
	rows, err := e.DB.Query(`SELECT COALESCE(o.path,'') FROM keyframes k JOIN turns t ON t.id=k.turn_id LEFT JOIN ops o ON o.turn_id=t.id WHERE k.seq=? GROUP BY 1`, step)
	if err != nil {
		return nil, fmt.Errorf("reading the files of step %d: %w", step, err)
	}
	defer rows.Close()
	turn := false
	credited := map[string]bool{}
	for rows.Next() {
		var path string
		if err := rows.Scan(&path); err != nil {
			return nil, fmt.Errorf("reading the files of step %d: %w", step, err)
		}
		turn, credited[path] = true, true
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("reading the files of step %d: %w", step, err)
	}
	if !turn {
		return nil, nil
	}
	return slices.DeleteFunc(slices.Clone(changed), func(path string) bool { return credited[path] }), nil
}

func compare(before, after Tree) Difference {
	d := Difference{Before: before.Files, After: after.Files}
	was, is := map[string]Unstored{}, map[string]Unstored{}
	for _, file := range before.Unstored {
		was[file.Path] = file
	}
	for _, file := range after.Unstored {
		is[file.Path] = file
	}
	added, modified, deleted := manifest.Diff(before.Files, after.Files)
	stored := func(paths []string) []string {
		return slices.DeleteFunc(paths, func(p string) bool {
			_, unstoredBefore := was[p]
			_, unstoredAfter := is[p]
			return unstoredBefore || unstoredAfter
		})
	}
	d.Added, d.Modified, d.Deleted = stored(added), stored(modified), stored(deleted)
	for _, path := range slices.Sorted(maps.Keys(is)) {
		// Without content, only a change in between tells two states apart.
		if old, both := was[path]; !both || max(old.At, is[path].At) > min(before.at, after.at) {
			d.Unstored = append(d.Unstored, is[path])
		}
	}
	for _, path := range slices.Sorted(maps.Keys(was)) {
		if _, both := is[path]; both {
			continue
		}
		if _, stored := after.Files[path]; stored {
			d.Unstored = append(d.Unstored, was[path])
		} else {
			d.Deleted = append(d.Deleted, path)
		}
	}
	slices.Sort(d.Deleted)
	return d
}
