package restore

import (
	"bytes"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/UseTrace-SI/trace-cli/internal/blob"
	"github.com/UseTrace-SI/trace-cli/internal/manifest"
	"github.com/UseTrace-SI/trace-cli/internal/platform"
)

func safePath(root, rel string) (string, error) {
	rel = filepath.ToSlash(filepath.Clean(rel))
	if rel == "." || rel == ".." || strings.HasPrefix(rel, "../") || filepath.IsAbs(rel) || manifest.Excluded(rel) {
		return "", fmt.Errorf("unsafe restore path %q", rel)
	}
	parts := strings.Split(rel, "/")
	p := root
	for _, part := range parts[:len(parts)-1] {
		p = filepath.Join(p, part)
		info, err := os.Lstat(p)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return "", fmt.Errorf("checking restore path: %w", err)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return "", fmt.Errorf("symlink parent in restore path %q", rel)
		}
	}
	return filepath.Join(root, filepath.FromSlash(rel)), nil
}

// Plan lists the paths a restore from current to target changes. Excluded
// paths are left alone: an older keyframe may list one captured before it was
// excluded, and a restore must never write or delete it.
func Plan(current, target manifest.Manifest) []string {
	add, change, remove := manifest.Diff(current, target)
	paths := make([]string, 0, len(add)+len(change)+len(remove))
	for _, group := range [][]string{add, change, remove} {
		for _, p := range group {
			if !manifest.Excluded(p) {
				paths = append(paths, p)
			}
		}
	}
	sort.Strings(paths)
	return paths
}

// removeDirectoryTree removes only directories. A restore must never remove an
// ignored or untracked file that happens to live under a replaced path.
func removeDirectoryTree(root string) error {
	var dirs []string
	if err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !entry.IsDir() {
			return fmt.Errorf("directory contains an untracked or ignored file: %s", path)
		}
		dirs = append(dirs, path)
		return nil
	}); err != nil {
		return err
	}
	for i := len(dirs) - 1; i >= 0; i-- {
		if err := os.Remove(dirs[i]); err != nil {
			return err
		}
	}
	return nil
}

// checkObjects confirms that every object, and every chunk of a chunked
// object, the restore will read is stored. It runs before anything is removed,
// so a missing object (an interrupted GC, a partial import) fails the restore
// with the tree unchanged.
func checkObjects(target manifest.Manifest, changed []string, bs *blob.Store) error {
	checked := map[blob.Hash]bool{}
	for _, rel := range changed {
		entry, exists := target[rel]
		if !exists || checked[entry.Hash] {
			continue
		}
		checked[entry.Hash] = true
		chunks, err := bs.Chunks(entry.Hash)
		if err != nil {
			return fmt.Errorf("loading %s: %w", rel, err)
		}
		for _, chunk := range chunks {
			if !bs.HasChunk(chunk) {
				return fmt.Errorf("loading %s: missing chunk %s", rel, chunk)
			}
		}
	}
	return nil
}

func Apply(target manifest.Manifest, root string, ig manifest.Ignorer, bs *blob.Store) ([]string, error) {
	current, err := manifest.Scan(root, ig, bs)
	if err != nil {
		return nil, err
	}
	return ApplyPlanned(target, root, Plan(current, target), bs)
}

// CheckPaths verifies that the plan can replace directories using only the
// planned deletions. A directory can also contain uncaptured or ignored files.
func CheckPaths(target manifest.Manifest, root string, changed []string) error {
	removals := make(map[string]bool)
	for _, rel := range changed {
		if _, retained := target[rel]; !retained {
			removals[rel] = true
		}
	}
	for _, rel := range changed {
		p, err := safePath(root, rel)
		if err != nil {
			return err
		}
		if removals[rel] {
			continue
		}
		info, err := os.Lstat(p)
		if err != nil || !info.IsDir() {
			continue
		}
		if err := filepath.WalkDir(p, func(name string, entry fs.DirEntry, err error) error {
			if err != nil || entry.IsDir() {
				return err
			}
			file, err := filepath.Rel(root, name)
			if err != nil {
				return err
			}
			if !removals[filepath.ToSlash(file)] {
				return fmt.Errorf("directory contains a file outside the restore plan: %q", file)
			}
			return nil
		}); err != nil {
			return fmt.Errorf("checking directory for %s: %w", rel, err)
		}
	}
	return nil
}

// ApplyPlanned restores a plan computed from a saved manifest. Reusing the
// manifest avoids scanning and storing the working tree a second time.
func ApplyPlanned(target manifest.Manifest, root string, changed []string, bs *blob.Store) ([]string, error) {
	return ApplyPlannedInStage(target, root, changed, bs, "")
}

// ApplyPlannedInStage uses a private worktree staging directory when a rename
// is possible from there. The caller owns that directory and its cleanup.
func ApplyPlannedInStage(target manifest.Manifest, root string, changed []string, bs *blob.Store, staging string) (applied []string, retErr error) {
	if err := CheckPaths(target, root, changed); err != nil {
		return nil, err
	}
	if err := checkObjects(target, changed, bs); err != nil {
		return nil, err
	}
	created, err := loadCreatedDirs(root)
	if err != nil {
		return nil, err
	}
	dirtyDirs := false
	defer func() {
		if dirtyDirs {
			if err := saveCreatedDirs(root, created); err != nil && retErr == nil {
				retErr = err
			}
		}
	}()
	// Remove obsolete files before writing replacements. A file may become a
	// directory (or the reverse) between keyframes, regardless of path order.
	for _, rel := range changed {
		if _, exists := target[rel]; exists {
			continue
		}
		p, err := safePath(root, rel)
		if err != nil {
			return nil, err
		}
		if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
			return nil, fmt.Errorf("removing %s: %w", rel, err)
		}
	}
	type restoreJob struct {
		rel    string
		entry  manifest.Entry
		dir    string
		parent string
		dest   string
	}
	jobs := make([]restoreJob, 0, len(changed))
	for _, rel := range changed {
		entry, exists := target[rel]
		if !exists {
			continue
		}
		p, err := safePath(root, rel)
		if err != nil {
			return nil, err
		}
		if info, err := os.Lstat(p); err == nil && info.IsDir() {
			if err := removeDirectoryTree(p); err != nil {
				return nil, fmt.Errorf("removing directory for %s: %w", rel, err)
			}
			if created[rel] {
				delete(created, rel)
				dirtyDirs = true
			}
		} else if err != nil && !os.IsNotExist(err) {
			return nil, fmt.Errorf("checking restore target %s: %w", rel, err)
		}
		missing, err := missingParentDirs(root, rel)
		if err != nil {
			return nil, err
		}
		if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
			return nil, fmt.Errorf("creating directory for %s: %w", rel, err)
		}
		for _, dir := range missing {
			if !created[dir] {
				created[dir] = true
				dirtyDirs = true
			}
		}
		parent := filepath.Dir(p)
		dir := staging
		if dir == "" {
			dir = parent
		}
		jobs = append(jobs, restoreJob{rel: rel, entry: entry, dir: dir, parent: parent, dest: p})
	}
	runJob := func(worker *restoreWorker, j restoreJob) error {
		err := worker.writeRestoredFile(bs, j.entry, j.rel, j.dir, j.dest)
		if j.dir != j.parent && platform.IsCrossDevice(err) {
			// A separately mounted directory requires a temporary sibling.
			err = worker.writeRestoredFile(bs, j.entry, j.rel, j.parent, j.dest)
		}
		return err
	}
	workers := runtime.GOMAXPROCS(0)
	if workers > 8 {
		workers = 8
	}
	if workers < 1 {
		workers = 1
	}
	if workers == 1 || len(jobs) <= 1 {
		var worker restoreWorker
		for _, j := range jobs {
			if err := runJob(&worker, j); err != nil {
				return nil, err
			}
		}
	} else {
		if workers > len(jobs) {
			workers = len(jobs)
		}
		errs := make([]error, len(jobs))
		var next atomic.Int64
		var failed atomic.Bool
		var wg sync.WaitGroup
		wg.Add(workers)
		for range workers {
			go func() {
				defer wg.Done()
				var worker restoreWorker
				for !failed.Load() {
					idx := int(next.Add(1) - 1)
					if idx >= len(jobs) {
						return
					}
					if err := runJob(&worker, jobs[idx]); err != nil {
						errs[idx] = err
						failed.Store(true)
						return
					}
				}
			}()
		}
		wg.Wait()
		for _, err := range errs {
			if err != nil {
				return nil, err
			}
		}
	}
	pruned, err := pruneCreatedDirs(root, created)
	dirtyDirs = dirtyDirs || pruned
	if err != nil {
		return nil, err
	}
	return changed, nil
}

// A worker owns its copy buffer for one restore. Reuse the last small
// object's bytes only after the blob reader verified them at EOF. Each path
// still gets a separate temporary file, permissions and atomic replacement.
type restoreWorker struct {
	buf      bytes.Buffer
	verified blob.Hash
}

const restoreBufferSize = 32 << 10

func (w *restoreWorker) writeRestoredFile(bs *blob.Store, entry manifest.Entry, rel, staging, dest string) error {
	var stream io.ReadCloser
	if w.verified == "" || w.verified != entry.Hash {
		r, err := bs.Get(entry.Hash)
		if err != nil {
			return fmt.Errorf("loading %s: %w", rel, err)
		}
		defer r.Close()
		w.verified = ""
		w.buf.Reset()
		n, err := w.buf.ReadFrom(io.LimitReader(r, restoreBufferSize))
		if err != nil {
			return fmt.Errorf("writing %s: %w", rel, err)
		}
		if n < restoreBufferSize {
			w.verified = entry.Hash
		} else {
			// At the limit the blob itself may not have reached EOF yet.
			stream = r
		}
	}
	tmp, err := os.CreateTemp(staging, ".trace-restore-*")
	if err != nil {
		return fmt.Errorf("creating temporary file for %s: %w", rel, err)
	}
	replaced := false
	defer func() {
		if !replaced {
			tmp.Close()
			os.Remove(tmp.Name())
		}
	}()
	if _, err := tmp.Write(w.buf.Bytes()); err != nil {
		return fmt.Errorf("writing %s: %w", rel, err)
	}
	if stream != nil {
		// Hide File.ReadFrom, which would allocate a new buffer for each path.
		if _, err := io.CopyBuffer(struct{ io.Writer }{tmp}, stream, w.buf.Bytes()); err != nil {
			return fmt.Errorf("writing %s: %w", rel, err)
		}
	}
	if err := tmp.Chmod(entry.Mode.Perm()); err != nil {
		return fmt.Errorf("setting mode on %s: %w", rel, err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("closing %s: %w", rel, err)
	}
	if err := platform.ReplaceFile(tmp.Name(), dest); err != nil {
		return fmt.Errorf("replacing %s: %w", rel, err)
	}
	replaced = true
	return nil
}
