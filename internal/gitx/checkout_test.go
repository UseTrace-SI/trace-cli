package gitx

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestParseCheckout(t *testing.T) {
	head := strings.Repeat("a", 40)
	headers := "# branch.oid " + head + "\x00# branch.head (detached)\x00# other header\x00"
	changes := "1 .M N... 100644 100644 100644 h h has spaces\nand newlines\x00" +
		"u UU N... 100644 100644 100644 100644 h h h both modified\x00?  leading space\x00"
	got, err := parseCheckout([]byte(headers + changes))
	want := Checkout{Head: head, Changes: []Change{
		{Path: "has spaces\nand newlines", Code: ".M"},
		{Path: "both modified", Code: "UU", Conflict: true},
		{Path: " leading space", Code: "?"},
	}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("checkout = %+v, %v", got, err)
	}
	for _, input := range []string{"", "# branch.oid ???\x00", headers + "1 .M", headers + "u ?", headers + "2 R.", headers + "? "} {
		if _, err := parseCheckout([]byte(input)); err == nil {
			t.Errorf("accepted incomplete status %q", input)
		}
	}
}

func TestInspectCheckout(t *testing.T) {
	root := t.TempDir()
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", root}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %s, %v", args, out, err)
		}
	}
	git("init", "-q", "-b", "work")
	got, err := InspectCheckout(context.Background(), root)
	if err != nil || got.Head != "" || got.Branch != "work" || len(got.Changes) != 0 {
		t.Fatalf("unborn = %+v, %v", got, err)
	}
	if err := os.WriteFile(filepath.Join(root, "a b"), []byte("one"), 0600); err != nil {
		t.Fatal(err)
	}
	git("add", "a b")
	git("-c", "user.email=t@example.invalid", "-c", "user.name=Trace", "commit", "-qm", "one")
	git("mv", "a b", "new name")
	if err := os.WriteFile(filepath.Join(root, "new name"), []byte("a change"), 0600); err != nil {
		t.Fatal(err)
	}
	got, err = InspectCheckout(context.Background(), root)
	if err != nil || !ValidSHA(got.Head) || !reflect.DeepEqual(got.Changes, []Change{
		{Code: "D.", Path: "a b"}, {Code: "AM", Path: "new name"},
	}) {
		t.Fatalf("renamed and edited = %+v, %v", got, err)
	}
}
