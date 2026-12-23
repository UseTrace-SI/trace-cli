package explain

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

func itoa(n int) string { return strconv.Itoa(n) }

func TestFind(t *testing.T) {
	r := newGitRepo(t)
	r.write("a.txt", "root one\nroot two\n")
	r.write("sub/a.txt", "sub one\n")
	r.write("sub/only.txt", "only\r\n")
	r.write("gone.txt", "was here\n")
	r.write("binary.dat", "a\x00b\n")
	r.write("empty.txt", "")
	r.write("private/key.txt", "excluded\n")
	r.write(".traceignore", "private/\n")
	old := r.commit("old")
	r.git("rm", "-q", "gone.txt")
	r.write("a.txt", "root one\nroot TWO\nroot three")
	r.write("new.txt", "new\n")
	r.write("long.txt", strings.Repeat("line\n", 300_000)+"end\n")
	r.write("huge.txt", "")
	if err := os.Truncate(filepath.Join(r.root, "huge.txt"), maxFile+1); err != nil {
		t.Fatal(err)
	}

	sub := filepath.Join(r.root, "sub")
	outside := t.TempDir()
	for _, tc := range []struct {
		name string
		dir  string
		Target
		want string // FILE:LINE CODE, or the error
	}{
		{"from the root", "", Target{File: "a.txt", Line: 2}, "a.txt:2 root TWO"},
		{"the last line without its end", "", Target{File: "a.txt", Line: 3}, "a.txt:3 root three"},
		{"from a folder", sub, Target{File: "a.txt", Line: 1}, "sub/a.txt:1 sub one"},
		{"from a folder, named from the root", sub, Target{File: "sub/only.txt", Line: 1}, "sub/only.txt:1 only"},
		{"from a folder, above it", sub, Target{File: "../new.txt", Line: 1}, "new.txt:1 new"},
		{"from outside", outside, Target{File: "a.txt", Line: 1}, "a.txt:1 root one"},
		{"an absolute path", outside, Target{File: filepath.Join(r.root, "sub", "a.txt"), Line: 1}, "sub/a.txt:1 sub one"},
		{"in a commit", "", Target{File: "a.txt", Line: 2, Rev: "HEAD"}, "a.txt:2 root two"},
		{"in a commit, from a folder", sub, Target{File: "a.txt", Line: 1, Rev: "main"}, "sub/a.txt:1 sub one"},
		{"in a commit, named from the root", sub, Target{File: "gone.txt", Line: 1, Rev: old}, "gone.txt:1 was here"},
		{"in a commit, by an absolute path", "", Target{File: filepath.Join(r.root, "gone.txt"), Line: 1, Rev: old}, "gone.txt:1 was here"},
		{"deleted", "", Target{File: "gone.txt", Line: 1}, "reading file"},
		{"after the end", "", Target{File: "a.txt", Line: 4}, "line is outside the file"},
		{"in a file that attribution does not read", "", Target{File: "long.txt", Line: 300_001}, "long.txt:300001 end"},
		{"after the end of such a file", "", Target{File: "long.txt", Line: 300_002}, "line is outside the file"},
		{"in a file that is too large", "", Target{File: "huge.txt", Line: 1}, "the file is larger than 64 MiB"},
		{"in an empty file", "", Target{File: "empty.txt", Line: 1}, "line is outside the file"},
		{"in an empty committed file", "", Target{File: "empty.txt", Line: 1, Rev: "HEAD"}, "line is outside the file"},
		{"line zero", "", Target{File: "a.txt"}, "invalid line number"},
		{"excluded", "", Target{File: "private/key.txt", Line: 1}, "file is excluded from Trace"},
		{"excluded in the commit", "", Target{File: "private/key.txt", Line: 1, Rev: "HEAD"}, "file is excluded from Trace"},
		{"outside the repository", "", Target{File: "../a.txt", Line: 1}, "unsafe file path"},
		{"outside, by an absolute path", "", Target{File: filepath.Join(outside, "a.txt"), Line: 1}, "unsafe file path"},
		{"outside, in a commit", "", Target{File: "../a.txt", Line: 1, Rev: "HEAD"}, "--rev requires a file of the repository"},
		{"the folder itself", "", Target{File: ".", Line: 1, Rev: "HEAD"}, "--rev requires a file of the repository"},
		{"inside .git", "", Target{File: ".git/config", Line: 1}, "unsafe file path"},
		{"not in the commit", "", Target{File: "new.txt", Line: 1, Rev: "HEAD"}, "the commit does not contain a regular file at that path"},
		{"a folder in the commit", "", Target{File: "sub", Line: 1, Rev: "HEAD"}, "the commit does not contain a regular file at that path"},
		{"no text", "", Target{File: "binary.dat", Line: 1, Rev: "HEAD"}, "not readable text"},
		{"no such revision", "", Target{File: "a.txt", Line: 1, Rev: "nope"}, `resolving commit "nope"`},
		{"an option for a revision", "", Target{File: "a.txt", Line: 1, Rev: "--all"}, `resolving commit "--all"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			place, err := Find(t.Context(), r.root, tc.dir, tc.Target)
			got := fmt.Sprintf("%s:%d %s", place.File, place.Line, place.Code())
			if err != nil {
				got = err.Error()
			}
			if err == nil && got != tc.want || err != nil && !strings.Contains(got, tc.want) {
				t.Errorf("got %q, want %q", got, tc.want)
			}
			if err == nil && (place.Revision != "") != (tc.Rev != "") {
				t.Errorf("revision %q for %q", place.Revision, tc.Rev)
			}
		})
	}
	if runtime.GOOS == "windows" {
		return
	}
	// A link in the checkout does not lead to the file it points to: a commit
	// has the link, not that file.
	if err := os.Symlink("a.txt", filepath.Join(r.root, "link.txt")); err != nil {
		t.Fatal(err)
	}
	r.commit("link")
	if place, err := Find(t.Context(), r.root, "", Target{File: "link.txt", Line: 1, Rev: "HEAD"}); err == nil {
		t.Errorf("a committed link was read as %+v", place)
	}
	if err := os.Symlink(filepath.Join(outside, "secret.txt"), filepath.Join(r.root, "out.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("secret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if place, err := Find(t.Context(), r.root, "", Target{File: "out.txt", Line: 1}); err == nil {
		t.Errorf("a link out of the repository was read as %+v", place)
	}
}
