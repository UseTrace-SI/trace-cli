package restore

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/UseTrace-SI/trace-cli/internal/blob"
	"github.com/UseTrace-SI/trace-cli/internal/manifest"
)

func TestRestoreWorkerCopiesVerifiedContentIndependently(t *testing.T) {
	root := t.TempDir()
	bs, err := blob.Open(filepath.Join(root, "objects"))
	if err != nil {
		t.Fatal(err)
	}
	var worker restoreWorker
	for _, size := range []int{0, restoreBufferSize - 1, restoreBufferSize, restoreBufferSize + 1, 16*restoreBufferSize + 3, 7} {
		data := bytes.Repeat([]byte("abcd"), size/4+1)[:size]
		h, err := bs.PutBytes(data)
		if err != nil {
			t.Fatal(err)
		}
		var first os.FileInfo
		for _, mode := range []os.FileMode{0600, 0755} {
			rel := fmt.Sprintf("copy-%d-%o", size, mode)
			dst := filepath.Join(root, rel)
			if err := worker.writeRestoredFile(bs, manifest.Entry{Hash: h, Mode: mode}, rel, root, dst); err != nil {
				t.Fatal(err)
			}
			got, err := os.ReadFile(dst)
			if err != nil || !bytes.Equal(got, data) {
				t.Fatalf("%s: got %d bytes, want %d matching bytes: %v", rel, len(got), len(data), err)
			}
			info, err := os.Stat(dst)
			if err != nil {
				t.Fatal(err)
			}
			if first != nil && os.SameFile(first, info) {
				t.Fatalf("%s shares a file with the previous restore", rel)
			}
			if runtime.GOOS != "windows" && info.Mode().Perm() != mode {
				t.Fatalf("%s: got mode %o", rel, info.Mode().Perm())
			}
			first = info
		}
	}
}

func TestRestoreWorkerVerifiesThroughEOF(t *testing.T) {
	root, staging := t.TempDir(), t.TempDir()
	objects := filepath.Join(root, "objects")
	bs, err := blob.Open(objects)
	if err != nil {
		t.Fatal(err)
	}
	put := func(data []byte) blob.Hash {
		t.Helper()
		hash, err := bs.PutBytes(data)
		if err != nil {
			t.Fatal(err)
		}
		return hash
	}
	object := func(h blob.Hash) string { return filepath.Join(objects, string(h[:2]), string(h[2:])) }
	dst := filepath.Join(root, "work")
	if err := os.WriteFile(dst, []byte("keep me"), 0600); err != nil {
		t.Fatal(err)
	}
	var worker restoreWorker
	for _, size := range []int{10, restoreBufferSize, restoreBufferSize + 1} {
		h := put(bytes.Repeat([]byte("a"), size))
		// A well-formed compressed object whose hash disagrees only at EOF.
		bad, err := os.ReadFile(object(put(bytes.Repeat([]byte("b"), size))))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(object(h), bad, 0600); err != nil {
			t.Fatal(err)
		}
		for range 2 {
			if err := worker.writeRestoredFile(bs, manifest.Entry{Hash: h, Mode: 0600}, "work", staging, dst); err == nil {
				t.Fatalf("accepted mismatched object of size %d", size)
			}
			if got, err := os.ReadFile(dst); err != nil || string(got) != "keep me" {
				t.Fatalf("failed restore changed destination: %q, %v", got, err)
			}
			if files, err := os.ReadDir(staging); err != nil || len(files) != 0 {
				t.Fatalf("failed restore left staging files: %v, %v", files, err)
			}
		}
	}
}

func TestSafePathRejectsUnsafeTargets(t *testing.T) {
	root := t.TempDir()
	if err := os.Symlink(t.TempDir(), filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{"../escape", ".env.local", ".git/config", "link/child.go", "sub/.git/hooks/pre-commit", ".GIT/config", ".Trace/trace.db"} {
		if _, err := safePath(root, rel); err == nil {
			t.Fatalf("accepted unsafe path %q", rel)
		}
	}
}

func TestLoadCreatedDirsRejectsSymlink(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, ".trace"), 0700); err != nil {
		t.Fatal(err)
	}
	secret := filepath.Join(t.TempDir(), ".env.local")
	if err := os.WriteFile(secret, []byte("secret"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(secret, createdDirsPath(root)); err != nil {
		t.Fatal(err)
	}
	if _, err := loadCreatedDirs(root); err == nil {
		t.Fatal("created directories record followed a symlink")
	}
}

func TestApplyRestoresBytesAndMode(t *testing.T) {
	root := t.TempDir()
	if out, err := exec.Command("git", "-C", root, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("git init: %s: %v", out, err)
	}
	if err := os.WriteFile(filepath.Join(root, "old.txt"), []byte("remove me"), 0600); err != nil {
		t.Fatal(err)
	}
	bs, err := blob.Open(filepath.Join(root, ".trace", "objects"))
	if err != nil {
		t.Fatal(err)
	}
	hash, err := bs.PutBytes([]byte{0, 1, 2, 3})
	if err != nil {
		t.Fatal(err)
	}
	target := manifest.Manifest{"nested/new.bin": {Hash: hash, Mode: 0755}}
	changed, err := Apply(target, root, nil, bs)
	if err != nil {
		t.Fatal(err)
	}
	if len(changed) != 2 {
		t.Fatalf("changed paths: %v", changed)
	}
	if _, err := os.Stat(filepath.Join(root, "old.txt")); !os.IsNotExist(err) {
		t.Fatalf("old file remains: %v", err)
	}
	p := filepath.Join(root, "nested", "new.bin")
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != string([]byte{0, 1, 2, 3}) {
		t.Fatalf("restored bytes: %v", b)
	}
	info, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	// Windows has no Unix modes or executable bit to restore.
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0755 {
		t.Fatalf("mode: %o", info.Mode().Perm())
	}
}

func TestApplyRemovesOnlyEmptyDirectoriesCreatedByTrace(t *testing.T) {
	root := t.TempDir()
	if out, err := exec.Command("git", "-C", root, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("git init: %s: %v", out, err)
	}
	userDir := filepath.Join(root, "user-empty")
	if err := os.Mkdir(userDir, 0700); err != nil {
		t.Fatal(err)
	}
	bs, err := blob.Open(filepath.Join(root, ".trace", "objects"))
	if err != nil {
		t.Fatal(err)
	}
	hash, err := bs.PutBytes([]byte("restored"))
	if err != nil {
		t.Fatal(err)
	}
	target := manifest.Manifest{"user-empty/nested/deeper/file.txt": {Hash: hash, Mode: 0600}}
	if _, err := Apply(target, root, nil, bs); err != nil {
		t.Fatal(err)
	}
	marker, err := os.Stat(createdDirsPath(root))
	if err != nil || (runtime.GOOS != "windows" && marker.Mode().Perm() != 0600) {
		t.Fatalf("created directories record mode: %v, %v", marker, err)
	}
	if _, err := Apply(manifest.Manifest{}, root, nil, bs); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(userDir, "nested")); !os.IsNotExist(err) {
		t.Fatalf("Trace-created directory remains: %v", err)
	}
	if info, err := os.Stat(userDir); err != nil || !info.IsDir() {
		t.Fatalf("user directory was removed: %v", err)
	}
}

func TestApplyReplacesFileAndDirectoryAtSamePath(t *testing.T) {
	for _, tc := range []struct {
		name    string
		initial string
		final   string
	}{
		{"file to directory", "entry", "entry/child.txt"},
		{"directory to file", "entry/nested/child.txt", "entry"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			if out, err := exec.Command("git", "-C", root, "init", "-q").CombinedOutput(); err != nil {
				t.Fatalf("git init: %s: %v", out, err)
			}
			bs, err := blob.Open(filepath.Join(root, ".trace", "objects"))
			if err != nil {
				t.Fatal(err)
			}
			initialHash, err := bs.PutBytes([]byte("old"))
			if err != nil {
				t.Fatal(err)
			}
			finalHash, err := bs.PutBytes([]byte("new"))
			if err != nil {
				t.Fatal(err)
			}
			if _, err := Apply(manifest.Manifest{tc.initial: {Hash: initialHash, Mode: 0600}}, root, nil, bs); err != nil {
				t.Fatal(err)
			}
			if _, err := Apply(manifest.Manifest{tc.final: {Hash: finalHash, Mode: 0600}}, root, nil, bs); err != nil {
				t.Fatal(err)
			}
			content, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(tc.final)))
			if err != nil || string(content) != "new" {
				t.Fatalf("replacement content = %q, err = %v", content, err)
			}
			if tc.final == "entry" {
				if info, err := os.Stat(filepath.Join(root, "entry")); err != nil || !info.Mode().IsRegular() {
					t.Fatalf("entry was not replaced by a file: %v, %v", info, err)
				}
			} else if _, err := os.Stat(filepath.Join(root, "entry", "child.txt")); err != nil {
				t.Fatalf("entry was not replaced by a directory: %v", err)
			}
		})
	}
}

func TestApplyKeepsIgnoredFileUnderReplacedDirectory(t *testing.T) {
	root := t.TempDir()
	if out, err := exec.Command("git", "-C", root, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("git init: %s: %v", out, err)
	}
	ignore := []byte("entry/local.txt\n")
	if err := os.WriteFile(filepath.Join(root, ".gitignore"), ignore, 0600); err != nil {
		t.Fatal(err)
	}
	bs, err := blob.Open(filepath.Join(root, ".trace", "objects"))
	if err != nil {
		t.Fatal(err)
	}
	ignoreHash, err := bs.PutBytes(ignore)
	if err != nil {
		t.Fatal(err)
	}
	contentHash, err := bs.PutBytes([]byte("tracked"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Apply(manifest.Manifest{
		".gitignore":             {Hash: ignoreHash, Mode: 0600},
		"keep.txt":               {Hash: contentHash, Mode: 0600},
		"entry/nested/child.txt": {Hash: contentHash, Mode: 0600},
	}, root, nil, bs); err != nil {
		t.Fatal(err)
	}
	ignored := filepath.Join(root, "entry", "local.txt")
	if err := os.WriteFile(ignored, []byte("keep me"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Apply(manifest.Manifest{
		".gitignore": {Hash: ignoreHash, Mode: 0600},
		"entry":      {Hash: contentHash, Mode: 0600},
	}, root, nil, bs); err == nil {
		t.Fatal("restore replaced directory containing an ignored file")
	}
	if content, err := os.ReadFile(ignored); err != nil || string(content) != "keep me" {
		t.Fatalf("ignored file was removed: %q, %v", content, err)
	}
	for _, file := range []string{"keep.txt", "entry/nested/child.txt"} {
		if content, err := os.ReadFile(filepath.Join(root, file)); err != nil || string(content) != "tracked" {
			t.Fatalf("refused restore changed %s: %q, %v", file, content, err)
		}
	}
}

// Keyframes recorded before a path was excluded may list it. A plan never
// writes or deletes such a path, in either direction.
func TestPlanSkipsExcludedPaths(t *testing.T) {
	a := manifest.Entry{Hash: "a", Mode: 0600}
	b := manifest.Entry{Hash: "b", Mode: 0600}
	current := manifest.Manifest{"app.go": a, ".git-credentials": a}
	target := manifest.Manifest{"app.go": b, ".npmrc": b, "infra/terraform.tfstate": b}
	got := Plan(current, target)
	if len(got) != 1 || got[0] != "app.go" {
		t.Fatalf("Plan = %v; want only app.go", got)
	}
	if got := Plan(target, current); len(got) != 1 || got[0] != "app.go" {
		t.Fatalf("reverse Plan = %v; want only app.go", got)
	}
}
