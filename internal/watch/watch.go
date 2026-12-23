package watch

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/UseTrace-SI/trace-cli/internal/manifest"
	"github.com/fsnotify/fsnotify"
)

const (
	// quiet is how long a path must be left alone before it is reported, so
	// that a file written in several steps is reported once.
	quiet = 150 * time.Millisecond
	// minInterval limits how often a burst of changes is reported.
	minInterval = 50 * time.Millisecond
)

// Options configures logging and degraded-watch notifications for RunWithOptions.
type Options struct {
	Logger *slog.Logger
	// Watching is called once every existing directory is watched. Changes
	// made after that are reported.
	Watching func()
	// OnOverflow is called when watcher events may have been missed (such as an
	// fsnotify queue overflow, OS watch limit like EMFILE/ENOSPC, or a burst of
	// directory creations exceeding the async watch queue). Callers can schedule
	// a full repository scan so edits are not silently dropped.
	OnOverflow func(error)
}

type dirWatcher interface {
	Add(name string) error
}

// addDirs watches every directory Git considers relevant. Asking git for the
// tracked and untracked-but-not-ignored files avoids descending into large
// ignored trees such as node_modules or build output.
func addDirs(w *fsnotify.Watcher, root string) error {
	_, _, err := addDirsWithStats(w, root)
	return err
}

func addDirsWithStats(w dirWatcher, root string) (skipped int, firstErr error, err error) {
	dirs, err := dirsToWatch(root)
	if err != nil {
		return 0, nil, err
	}
	for _, dir := range dirs {
		if addErr := w.Add(dir); addErr != nil {
			if os.IsNotExist(addErr) {
				continue
			}
			// Do not abort the whole watcher when a directory cannot be watched
			// (e.g. EMFILE / ENOSPC). Report the shortfall to the caller so it
			// can log and schedule a full scan, and keep watching the rest.
			skipped++
			if firstErr == nil {
				firstErr = fmt.Errorf("watching %s: %w", dir, addErr)
			}
		}
	}
	return skipped, firstErr, nil
}

func dirsToWatch(root string) ([]string, error) {
	dirs := map[string]bool{root: true}
	out, err := exec.Command("git", "-C", root, "ls-files", "-z", "--cached", "--others", "--exclude-standard").Output()
	if err != nil {
		return walkDirs(root)
	}
	for _, raw := range bytes.Split(out, []byte{0}) {
		if len(raw) == 0 {
			continue
		}
		rel := filepath.ToSlash(string(raw))
		if manifest.Excluded(rel) {
			continue
		}
		dir := filepath.Join(root, filepath.Dir(filepath.FromSlash(rel)))
		for {
			if !insideRoot(root, dir) || dirs[dir] {
				break
			}
			dirs[dir] = true
			if dir == root {
				break
			}
			dir = filepath.Dir(dir)
		}
	}
	// Pre-existing empty directories are intentionally not discovered with a
	// full walk: walking ignored trees is exactly what this avoids. Directories
	// created while the daemon runs are added on their fsnotify create event.
	outDirs := make([]string, 0, len(dirs))
	for dir := range dirs {
		outDirs = append(outDirs, dir)
	}
	sort.Strings(outDirs)
	return outDirs, nil
}

// ignoredPaths checks a batch of repository-relative slash paths against Git's
// ignore rules in a single `git check-ignore --stdin -z` invocation.
func ignoredPaths(ctx context.Context, root string, rels []string) map[string]bool {
	ignored := make(map[string]bool)
	if len(rels) == 0 {
		return ignored
	}
	var stdin bytes.Buffer
	for _, rel := range rels {
		stdin.WriteString(rel)
		stdin.WriteByte(0)
	}
	cmd := exec.CommandContext(ctx, "git", "-C", root, "check-ignore", "--stdin", "-z")
	cmd.Stdin = &stdin
	out, err := cmd.Output()
	if err != nil {
		// git check-ignore exits 1 when none of the paths are ignored.
		var exitErr *exec.ExitError
		if !errors.As(err, &exitErr) || exitErr.ExitCode() != 1 {
			return ignored
		}
	}
	for _, raw := range bytes.Split(out, []byte{0}) {
		if len(raw) == 0 {
			continue
		}
		ignored[filepath.ToSlash(string(raw))] = true
	}
	return ignored
}

func insideRoot(root, p string) bool {
	rel, err := filepath.Rel(root, p)
	if err != nil {
		return false
	}
	rel = filepath.ToSlash(rel)
	return rel != ".." && !strings.HasPrefix(rel, "../")
}

func walkDirs(root string) ([]string, error) {
	var dirs []string
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if !d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		if rel != "." && manifest.Excluded(filepath.ToSlash(rel)) {
			return filepath.SkipDir
		}
		dirs = append(dirs, p)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return dirs, nil
}

// walkCreatedSubtree gathers directories and files under a newly created dir
// without forking git. Excluded paths are pruned immediately; transient
// disappearance errors are ignored.
func walkCreatedSubtree(root, dir string) (dirs []string, files []string) {
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			if os.IsNotExist(walkErr) {
				return nil
			}
			return filepath.SkipDir
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return filepath.SkipDir
		}
		rel = filepath.ToSlash(rel)
		if rel == ".." || strings.HasPrefix(rel, "../") || (rel != "." && manifest.Excluded(rel)) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			dirs = append(dirs, p)
		} else {
			files = append(files, p)
		}
		return nil
	})
	return dirs, files
}

// RunWithOptions reports the paths that change below root, with the time of the
// latest event for each, until ctx is done.
func RunWithOptions(ctx context.Context, root string, onDirty func(map[string]time.Time), opts Options) error {
	w, err := fsnotify.NewWatcher()
	if err != nil {
		return fmt.Errorf("creating watcher: %w", err)
	}
	defer w.Close()

	var overflowMu sync.Mutex
	var lastOverflow time.Time
	notifyOverflow := func(reason error) {
		if reason == nil {
			return
		}
		overflowMu.Lock()
		now := time.Now()
		shouldLog := lastOverflow.IsZero() || now.Sub(lastOverflow) >= 5*time.Second
		shouldNotify := lastOverflow.IsZero() || now.Sub(lastOverflow) >= time.Second
		if shouldNotify {
			lastOverflow = now
		}
		overflowMu.Unlock()
		if shouldLog && opts.Logger != nil {
			opts.Logger.Warn("file watcher degraded; scheduling full scan", "error", reason)
		}
		if shouldNotify && opts.OnOverflow != nil {
			opts.OnOverflow(reason)
		}
	}

	skipped, firstErr, err := addDirsWithStats(w, root)
	if err != nil {
		return err
	}
	if skipped > 0 {
		notifyOverflow(fmt.Errorf("could not watch %d directories: %w", skipped, firstErr))
	}
	if opts.Watching != nil {
		opts.Watching()
	}

	workerCtx, cancelWorker := context.WithCancel(ctx)
	dirCh := make(chan string, 256)
	discoveredCh := make(chan []string, 64)
	var workerWG sync.WaitGroup
	workerWG.Add(1)
	go func() {
		defer workerWG.Done()
		watchCreatedDirsWorker(workerCtx, w, root, dirCh, discoveredCh, notifyOverflow)
	}()
	defer func() {
		cancelWorker()
		workerWG.Wait()
	}()

	// Each path waits for itself: a file that is written all the time must not
	// hold back the others.
	pending := map[string]time.Time{}
	var tick <-chan time.Time
	changed := func(paths ...string) {
		now := time.Now()
		for _, p := range paths {
			pending[p] = now
		}
		if tick == nil && len(pending) > 0 {
			tick = time.After(quiet)
		}
	}
	flush := func(all bool) {
		tick = nil
		due := map[string]time.Time{}
		wait := quiet
		for p, at := range pending {
			if left := quiet - time.Since(at); left > 0 && !all {
				wait = min(wait, left)
				continue
			}
			due[p] = at
			delete(pending, p)
		}
		if len(due) > 0 {
			onDirty(due)
		}
		if len(pending) > 0 {
			tick = time.After(max(wait, minInterval))
		}
	}
	for {
		select {
		case <-ctx.Done():
			flush(true)
			return nil
		case ev, ok := <-w.Events:
			if !ok {
				flush(true)
				return nil
			}
			rel, err := filepath.Rel(root, ev.Name)
			if err != nil {
				continue
			}
			rel = filepath.ToSlash(rel)
			if rel == ".." || strings.HasPrefix(rel, "../") || manifest.Excluded(rel) {
				continue
			}
			if ev.Op&fsnotify.Create != 0 {
				if info, err := os.Lstat(ev.Name); err == nil && info.IsDir() {
					select {
					case dirCh <- ev.Name:
					default:
						notifyOverflow(errors.New("watcher directory registration queue overflow"))
					}
				}
			}
			changed(ev.Name)
		case paths := <-discoveredCh:
			changed(paths...)
		case <-tick:
			flush(false)
		case watchErr, ok := <-w.Errors:
			if !ok {
				flush(true)
				return nil
			}
			if watchErr != nil {
				notifyOverflow(watchErr)
			}
		}
	}
}

// watchCreatedDirsWorker registers newly created directories asynchronously so
// git check-ignore and subtree walks never stall the fsnotify event loop.
func watchCreatedDirsWorker(ctx context.Context, w dirWatcher, root string, dirCh <-chan string, discoveredCh chan<- []string, notifyOverflow func(error)) {
	for {
		var batch []string
		select {
		case <-ctx.Done():
			return
		case dir := <-dirCh:
			batch = append(batch, dir)
		}
		// Coalesce burst creations into one batched git check-ignore call.
	drain:
		for len(batch) < 64 {
			select {
			case dir := <-dirCh:
				batch = append(batch, dir)
			default:
				break drain
			}
		}
		dirty, skipped, firstErr := registerCreatedDirs(ctx, w, root, batch)
		if ctx.Err() != nil {
			return
		}
		if skipped > 0 {
			notifyOverflow(fmt.Errorf("could not watch %d created directories: %w", skipped, firstErr))
		}
		if len(dirty) > 0 {
			select {
			case discoveredCh <- dirty:
			case <-ctx.Done():
				return
			default:
				notifyOverflow(errors.New("watcher discovered-file queue overflow"))
			}
		}
	}
}

// registerCreatedDirs watches newly created directories and everything below
// them, and returns the files already there. An entry created after its parent
// was listed but before it was watched produces no event, so each directory is
// listed again once its watch is active. New subdirectories found that way go
// through another round, until a round finds none.
func registerCreatedDirs(ctx context.Context, w dirWatcher, root string, created []string) (dirty []string, skipped int, firstErr error) {
	seen := map[string]bool{}
	pending := created
	for len(pending) > 0 {
		var dirs, files []string
		for _, p := range pending {
			if seen[p] {
				continue
			}
			subDirs, subFiles := walkCreatedSubtree(root, p)
			for _, d := range subDirs {
				if !seen[d] {
					seen[d] = true
					dirs = append(dirs, d)
				}
			}
			for _, f := range subFiles {
				if !seen[f] {
					seen[f] = true
					files = append(files, f)
				}
			}
		}
		dirs, files = withoutIgnored(ctx, root, dirs, files)
		if ctx.Err() != nil {
			return dirty, skipped, firstErr
		}
		dirty = append(dirty, files...)
		pending = nil
		for _, d := range dirs {
			if err := w.Add(d); err != nil {
				if !os.IsNotExist(err) {
					skipped++
					if firstErr == nil {
						firstErr = fmt.Errorf("watching %s: %w", d, err)
					}
				}
				continue
			}
			// A directory removed meanwhile lists nothing.
			entries, _ := os.ReadDir(d)
			for _, entry := range entries {
				if p := filepath.Join(d, entry.Name()); !seen[p] {
					pending = append(pending, p)
				}
			}
		}
	}
	return dirty, skipped, firstErr
}

// withoutIgnored drops the paths Git ignores, using one git check-ignore call.
func withoutIgnored(ctx context.Context, root string, dirs, files []string) (keptDirs, keptFiles []string) {
	rels := make(map[string]string, len(dirs)+len(files))
	batch := make([]string, 0, len(dirs)+len(files))
	for _, paths := range [][]string{dirs, files} {
		for _, p := range paths {
			if rel, err := filepath.Rel(root, p); err == nil {
				rels[p] = filepath.ToSlash(rel)
				batch = append(batch, rels[p])
			}
		}
	}
	ignored := ignoredPaths(ctx, root, batch)
	keep := func(paths []string) (kept []string) {
		for _, p := range paths {
			if rel := rels[p]; rel != "" && !ignored[rel] && !hasIgnoredAncestor(rel, ignored) {
				kept = append(kept, p)
			}
		}
		return kept
	}
	return keep(dirs), keep(files)
}

func hasIgnoredAncestor(rel string, ignored map[string]bool) bool {
	for idx := strings.LastIndexByte(rel, '/'); idx > 0; idx = strings.LastIndexByte(rel[:idx], '/') {
		if ignored[rel[:idx]] {
			return true
		}
	}
	return false
}
