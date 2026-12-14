package gitx

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func blobOf(t *testing.T, root, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "b")
	if err := os.WriteFile(p, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	return notesGit(t, root, "hash-object", "-w", p)
}

func TestLineMap(t *testing.T) {
	gitIdentity(t)
	root := t.TempDir()
	notesGit(t, root, "init", "-q", "-b", "main")
	cases := []struct {
		name, a, b string
		want       []int
	}{
		{"same", "x\ny\n", "x\ny\n", []int{1, 2}},
		{"insert at top", "a\nb\n", "new\na\nb\n", []int{0, 1, 2}},
		{"insert in middle and end", "a\nb\nc\n", "a\nn1\nb\nc\nn2\n", []int{1, 0, 2, 3, 0}},
		{"delete", "a\nb\nc\nd\n", "a\nd\n", []int{1, 4}},
		{"change", "a\nb\nc\n", "a\nB\nc\n", []int{1, 0, 3}},
		{"delete then insert", "a\nb\nc\nd\ne\n", "a\nc\nd\nX\nY\ne\n", []int{1, 3, 4, 0, 0, 5}},
		{"no final newline", "a\nb", "z\na\nb", []int{0, 1, 2}},
		{"empty old", "", "a\nb\n", []int{0, 0}},
	}
	for _, c := range cases {
		a, b := blobOf(t, root, c.a), blobOf(t, root, c.b)
		n, err := CountLines(root, b)
		if err != nil {
			t.Fatal(err)
		}
		got, err := LineMap(root, a, b, n)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
	if _, err := LineMap(root, "HEAD", "x", 1); err == nil {
		t.Fatal("accepted a non-blob")
	}
}

func TestBlameRangeAndParents(t *testing.T) {
	gitIdentity(t)
	root := t.TempDir()
	notesGit(t, root, "init", "-q", "-b", "main")
	write := func(s string) {
		if err := os.WriteFile(filepath.Join(root, "f.txt"), []byte(s), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("old 1\nold 2\n")
	notesGit(t, root, "add", "f.txt")
	notesGit(t, root, "commit", "-q", "-m", "base")
	base := notesGit(t, root, "rev-parse", "HEAD")
	write("old 1\nfirst\nold 2\n")
	notesGit(t, root, "commit", "-q", "-am", "one")
	one := notesGit(t, root, "rev-parse", "HEAD")
	write("old 1\nfirst\nold 2\nsecond\n")
	notesGit(t, root, "commit", "-q", "-am", "two")
	two := notesGit(t, root, "rev-parse", "HEAD")

	got, err := BlameRange(root, base, two, "f.txt")
	if err != nil {
		t.Fatal(err)
	}
	want := []RangeBlameLine{{"", "f.txt", 1}, {one, "f.txt", 2}, {"", "f.txt", 2}, {two, "f.txt", 4}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("blame range:\n got %v\nwant %v", got, want)
	}
	if _, err := BlameRange(root, "HEAD", two, "f.txt"); err == nil {
		t.Fatal("accepted a symbolic base")
	}
	parents, err := Parents(root, two)
	if err != nil || !reflect.DeepEqual(parents, []string{one}) {
		t.Fatalf("parents: %v %v", parents, err)
	}
	if mb, err := MergeBase(root, one, two); err != nil || mb != one {
		t.Fatalf("merge base: %s %v", mb, err)
	}
	blob, ok, err := BlobAt(root, two, "f.txt")
	if err != nil || !ok || !strings.HasPrefix(notesGit(t, root, "rev-parse", two+":f.txt"), blob) {
		t.Fatalf("blob: %s %v %v", blob, ok, err)
	}
	if _, ok, err := BlobAt(root, two, "missing.txt"); err != nil || ok {
		t.Fatalf("missing path: %v %v", ok, err)
	}
}
