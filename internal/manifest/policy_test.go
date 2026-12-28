package manifest

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/UseTrace-SI/trace-cli/internal/blob"
)

func TestCapturePolicyExcludesTrackedFilesAndBoundsReads(t *testing.T) {
	root := t.TempDir()
	if err := exec.Command("git", "init", "-q", root).Run(); err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{"keep.txt": "kept", "private.json": "credential fixture", ".traceignore": "private.json\n"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := exec.Command("git", "-C", root, "add", ".").Run(); err != nil {
		t.Fatal(err)
	}
	bs, err := blob.Open(filepath.Join(root, ".trace", "objects"))
	if err != nil {
		t.Fatal(err)
	}
	m, err := Scan(root, nil, bs)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := m["private.json"]; ok {
		t.Fatal("tracked excluded file captured")
	}
	t.Setenv("TRACE_MAX_FILE_BYTES", "32")
	if err := os.WriteFile(filepath.Join(root, "keep.txt"), []byte(strings.Repeat("a", 33)), 0600); err != nil {
		t.Fatal(err)
	}
	for _, snapshot := range []func() (Manifest, []Skipped, error){
		func() (Manifest, []Skipped, error) { return UpdateSkipping(m, root, []string{"keep.txt"}, nil, bs) },
		func() (Manifest, []Skipped, error) { return ScanSkipping(root, nil, bs) },
	} {
		got, skipped, err := snapshot()
		if _, stored := got["keep.txt"]; stored || err != nil || !reflect.DeepEqual(skipped, []Skipped{{"keep.txt", TooLarge}}) {
			t.Fatalf("oversized file: stored %t, skipped %v, %v", stored, skipped, err)
		}
	}
	// A file can grow after its size was checked.
	policy, err := loadPolicy(root)
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(filepath.Join(root, ".traceignore"))
	if err != nil {
		t.Fatal(err)
	}
	grown := fileStore{root: root, policy: policy, save: bs.Put}
	if err := grown.put(Manifest{}, "keep.txt", info); err != nil || !reflect.DeepEqual(grown.skipped, []Skipped{{"keep.txt", TooLarge}}) {
		t.Fatalf("a file that grew: skipped %v, %v", grown.skipped, err)
	}
	t.Setenv("TRACE_MAX_FILE_BYTES", "100")
	t.Setenv("TRACE_MAX_CAPTURE_BYTES", "2")
	if _, err := Scan(root, nil, bs); err == nil || !strings.Contains(err.Error(), "TRACE_MAX_CAPTURE_BYTES") {
		t.Fatalf("capture budget ignored: %v", err)
	}
}
