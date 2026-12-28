package gitx

import (
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRegularFileSizes(t *testing.T) {
	root := t.TempDir()
	git := func(args ...string) string { return notesGit(t, root, args...) }
	gitIdentity(t)
	git("init", "-q", "-b", "main")
	if err := os.Mkdir(filepath.Join(root, "dir"), 0700); err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string]string{"file name": "abc", "dir/nested": "abcd", "empty": "", "other": "not selected"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	// Include a Git symlink in the tree without requiring permission
	// to create a symlink on this platform.
	git("add", ".")
	git("update-index", "--add", "--cacheinfo", "120000,"+git("hash-object", "other")+",link")
	git("commit", "-qm", "tree")
	sha := git("rev-parse", "HEAD")
	names := []string{"file name", "dir/nested", "empty", "*", "dir", "deleted", "link"}
	// Span batches. The wildcard above must never select another file.
	for i := 0; i < 110; i++ {
		names = append(names, strings.Repeat("z", 100))
	}
	want := map[string]int64{"file name": 3, "dir/nested": 4, "empty": 0}
	sizes, err := RegularFileSizes(t.Context(), root, sha, names)
	if err != nil || !maps.Equal(sizes, want) {
		t.Fatalf("literal sizes = %v, %v", sizes, err)
	}
	want["other"] = 12
	sizes, err = RegularFileSizes(t.Context(), root, sha, append(names, "other"))
	if err != nil || !maps.Equal(sizes, want) {
		t.Fatalf("sizes = %v, %v", sizes, err)
	}
	for _, bad := range []struct{ sha, path string }{{"HEAD", "a"}, {sha, ""}, {sha, strings.Repeat("x", 4097)}} {
		if _, err := RegularFileSizes(t.Context(), root, bad.sha, []string{bad.path}); err == nil {
			t.Error("invalid revision or path was accepted")
		}
	}
}
