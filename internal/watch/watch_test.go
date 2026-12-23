package watch

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/fsnotify/fsnotify"
)

func TestAddDirsSkipsGitIgnoredTrees(t *testing.T) {
	root := t.TempDir()
	if out, err := exec.Command("git", "-C", root, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("git init: %s: %v", out, err)
	}
	if err := os.WriteFile(filepath.Join(root, ".gitignore"), []byte("node_modules/\n"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"src", "node_modules/dep", "docs"} {
		if err := os.MkdirAll(filepath.Join(root, name), 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "src", "main.go"), []byte("package main"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "node_modules", "dep", "index.js"), []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "README.md"), []byte("hi"), 0600); err != nil {
		t.Fatal(err)
	}
	w, err := fsnotify.NewWatcher()
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	if err := addDirs(w, root); err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, p := range w.WatchList() {
		seen[p] = true
	}
	if !seen[root] || !seen[filepath.Join(root, "src")] {
		t.Fatalf("missing watched directories: %v", w.WatchList())
	}
	if seen[filepath.Join(root, "node_modules")] || seen[filepath.Join(root, "node_modules", "dep")] {
		t.Fatalf("watched ignored tree: %v", w.WatchList())
	}
	if seen[filepath.Join(root, ".git")] {
		t.Fatalf("watched .git: %v", w.WatchList())
	}
}

func TestAddDirsExcludesPrivatePaths(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"src", ".trace", ".aws", ".ssh"} {
		if err := os.MkdirAll(filepath.Join(root, name), 0700); err != nil {
			t.Fatal(err)
		}
	}
	w, err := fsnotify.NewWatcher()
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	if err := addDirs(w, root); err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, p := range w.WatchList() {
		seen[p] = true
	}
	for _, tc := range []struct {
		name string
		want bool
	}{{"", true}, {"src", true}, {".trace", false}, {".aws", false}, {".ssh", false}} {
		p := filepath.Join(root, tc.name)
		if seen[p] != tc.want {
			t.Fatalf("watch %s=%t want %t", tc.name, seen[p], tc.want)
		}
	}
}

type fakeDirWatcher struct {
	mu      sync.Mutex
	added   map[string]bool
	failFor map[string]error
	// beforeAdd runs before a directory counts as watched, so whatever it
	// creates there produces no event, as in the real registration window.
	beforeAdd func(name string)
}

func (f *fakeDirWatcher) Add(name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.beforeAdd != nil && !f.added[name] {
		f.beforeAdd(name)
	}
	if err, ok := f.failFor[name]; ok {
		return err
	}
	if f.added == nil {
		f.added = map[string]bool{}
	}
	f.added[name] = true
	return nil
}

func TestAddDirsWithStatsReportsWatchErrors(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"a", "b"} {
		if err := os.MkdirAll(filepath.Join(root, name), 0700); err != nil {
			t.Fatal(err)
		}
	}
	fw := &fakeDirWatcher{failFor: map[string]error{filepath.Join(root, "b"): syscall.EMFILE}}
	skipped, firstErr, err := addDirsWithStats(fw, root)
	if err != nil {
		t.Fatalf("addDirsWithStats returned fatal err: %v", err)
	}
	if skipped != 1 || !errors.Is(firstErr, syscall.EMFILE) {
		t.Fatalf("skipped=%d firstErr=%v, want 1 and EMFILE", skipped, firstErr)
	}
	if !fw.added[root] || !fw.added[filepath.Join(root, "a")] {
		t.Fatalf("expected remaining dirs to be watched, got %v", fw.added)
	}
}

func TestWatchCreatedDirsWorkerBatchesAndFiltersIgnored(t *testing.T) {
	root := t.TempDir()
	if out, err := exec.Command("git", "-C", root, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("git init: %s: %v", out, err)
	}
	if err := os.WriteFile(filepath.Join(root, ".gitignore"), []byte("ignored_dir/\n"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{
		filepath.Join(root, "src", "nested", "a.go"),
		filepath.Join(root, "ignored_dir", "deep", "b.go"),
		filepath.Join(root, "blocked_dir", "c.go"),
	} {
		if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("package x\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}

	fw := &fakeDirWatcher{failFor: map[string]error{filepath.Join(root, "blocked_dir"): syscall.ENOSPC}}
	dirCh := make(chan string, 8)
	discoveredCh := make(chan []string, 8)
	var overflowErr atomic.Value

	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		watchCreatedDirsWorker(ctx, fw, root, dirCh, discoveredCh, func(err error) {
			overflowErr.Store(err)
		})
	}()

	dirCh <- filepath.Join(root, "src")
	dirCh <- filepath.Join(root, "ignored_dir")
	dirCh <- filepath.Join(root, "blocked_dir")

	var discovered []string
	deadline := time.After(5 * time.Second)
	for len(discovered) < 2 {
		select {
		case batch := <-discoveredCh:
			discovered = append(discovered, batch...)
		case <-deadline:
			cancel()
			wg.Wait()
			t.Fatalf("timed out waiting for discovered files, got %v", discovered)
		}
	}
	cancel()
	wg.Wait()

	fw.mu.Lock()
	defer fw.mu.Unlock()
	if !fw.added[filepath.Join(root, "src")] || !fw.added[filepath.Join(root, "src", "nested")] {
		t.Fatalf("missing watched created dirs: %v", fw.added)
	}
	if fw.added[filepath.Join(root, "ignored_dir")] || fw.added[filepath.Join(root, "ignored_dir", "deep")] {
		t.Fatalf("watched git-ignored created dir: %v", fw.added)
	}
	seenFiles := map[string]bool{}
	for _, f := range discovered {
		seenFiles[f] = true
	}
	if !seenFiles[filepath.Join(root, "src", "nested", "a.go")] {
		t.Fatalf("expected src/nested/a.go in discovered files: %v", discovered)
	}
	if seenFiles[filepath.Join(root, "ignored_dir", "deep", "b.go")] {
		t.Fatalf("git-ignored file leaked into discovered files: %v", discovered)
	}
	gotErr, _ := overflowErr.Load().(error)
	if !errors.Is(gotErr, syscall.ENOSPC) {
		t.Fatalf("expected ENOSPC overflow notification, got %v", gotErr)
	}
}

// Entries created after a new directory is listed but before it is watched
// produce no event, so the worker has to find them itself.
func TestWatchCreatedDirsWorkerFindsEntriesCreatedBeforeWatch(t *testing.T) {
	root := t.TempDir()
	if out, err := exec.Command("git", "-C", root, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("git init: %s: %v", out, err)
	}
	if err := os.WriteFile(filepath.Join(root, ".gitignore"), []byte("*.log\nbuild/\n"), 0600); err != nil {
		t.Fatal(err)
	}
	pkg := filepath.Join(root, "pkg")
	sub := filepath.Join(pkg, "sub")
	if err := os.Mkdir(pkg, 0700); err != nil {
		t.Fatal(err)
	}
	write := func(p string) {
		if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
			t.Error(err)
		}
		if err := os.WriteFile(p, []byte("x\n"), 0600); err != nil {
			t.Error(err)
		}
	}
	fw := &fakeDirWatcher{beforeAdd: func(name string) {
		switch name {
		case pkg:
			write(filepath.Join(pkg, "late.go"))
			write(filepath.Join(pkg, "late.log"))
			write(filepath.Join(pkg, "build", "out.go"))
			write(filepath.Join(sub, "deep.go"))
		case sub:
			write(filepath.Join(sub, "later.go"))
		}
	}}
	dirCh := make(chan string, 1)
	discoveredCh := make(chan []string, 8)
	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		watchCreatedDirsWorker(ctx, fw, root, dirCh, discoveredCh, func(err error) {
			t.Errorf("unexpected overflow: %v", err)
		})
	}()
	dirCh <- pkg

	var got []string
	select {
	case got = <-discoveredCh:
	case <-time.After(5 * time.Second):
	}
	cancel()
	wg.Wait()

	sort.Strings(got)
	want := []string{filepath.Join(pkg, "late.go"), filepath.Join(sub, "deep.go"), filepath.Join(sub, "later.go")}
	if !slices.Equal(got, want) {
		t.Fatalf("discovered %v, want %v", got, want)
	}
	if !fw.added[sub] {
		t.Fatalf("directory created before the watch is not watched: %v", fw.added)
	}
	if fw.added[filepath.Join(pkg, "build")] {
		t.Fatalf("watched git-ignored directory: %v", fw.added)
	}
}

func TestRunWithOptionsWatchesCreatedSubdir(t *testing.T) {
	root := t.TempDir()
	if out, err := exec.Command("git", "-C", root, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("git init: %s: %v", out, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var mu sync.Mutex
	seen := map[string]bool{}
	done, watching := make(chan struct{}), make(chan struct{})
	errCh := make(chan error, 1)
	go func() {
		errCh <- RunWithOptions(ctx, root, func(changed map[string]time.Time) {
			mu.Lock()
			defer mu.Unlock()
			for p := range changed {
				seen[p] = true
			}
			if seen[filepath.Join(root, "pkg", "hello.go")] {
				select {
				case <-done:
				default:
					close(done)
				}
			}
		}, Options{Watching: func() { close(watching) }})
	}()

	<-watching
	target := filepath.Join(root, "pkg", "hello.go")
	if err := os.MkdirAll(filepath.Dir(target), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte("package pkg\n"), 0600); err != nil {
		t.Fatal(err)
	}

	select {
	case <-done:
	case err := <-errCh:
		t.Fatalf("RunWithOptions exited early before reporting %s: %v", target, err)
	case <-time.After(5 * time.Second):
		t.Fatalf("watcher did not report created file %s", target)
	}
	cancel()
	if err := <-errCh; err != nil {
		t.Fatalf("RunWithOptions returned error: %v", err)
	}
}

// A log that is written all the time must not delay the report of another file.
func TestBusyFileDoesNotHoldBackOthers(t *testing.T) {
	root := t.TempDir()
	if out, err := exec.Command("git", "-C", root, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("git init: %s: %v", out, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	watching, reported := make(chan struct{}), make(chan time.Time, 1)
	errCh := make(chan error, 1)
	busy, quietFile := filepath.Join(root, "busy.txt"), filepath.Join(root, "main.go")
	go func() {
		errCh <- RunWithOptions(ctx, root, func(changed map[string]time.Time) {
			if at, ok := changed[quietFile]; ok {
				reported <- at
			}
		}, Options{Watching: func() { close(watching) }})
	}()
	<-watching
	stop, stopped := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(stopped)
		for i := 0; ; i++ {
			select {
			case <-stop:
				return
			case <-time.After(20 * time.Millisecond):
				_ = os.WriteFile(busy, []byte(strconv.Itoa(i)), 0600)
			}
		}
	}()
	before := time.Now()
	if err := os.WriteFile(quietFile, []byte("package main\n"), 0600); err != nil {
		t.Fatal(err)
	}
	select {
	case at := <-reported:
		if at.Before(before) || time.Since(at) < quiet {
			t.Fatalf("reported as changed at %v, written after %v", at, before)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the other file held back the report")
	}
	close(stop)
	<-stopped
	cancel()
	if err := <-errCh; err != nil {
		t.Fatal(err)
	}
}

func TestInsideRoot(t *testing.T) {
	parent := t.TempDir()
	root := filepath.Join(parent, "repo")
	sibling := filepath.Join(parent, "other")
	siblingPrefix := filepath.Join(parent, "repo-extra")
	for _, tc := range []struct {
		path string
		want bool
	}{
		{root, true},
		{filepath.Join(root, "pkg", "file.go"), true},
		{parent, false},
		{sibling, false},
		{siblingPrefix, false},
		{filepath.Join(sibling, "file.go"), false},
	} {
		if got := insideRoot(root, tc.path); got != tc.want {
			t.Errorf("insideRoot(%q, %q) = %v, want %v", root, tc.path, got, tc.want)
		}
	}
}
