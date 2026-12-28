package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestNotesGitHub(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, workflowPath)
	run := func(asJSON bool, args ...string) (string, error) {
		cmd := notesCommand(&root, &asJSON)
		var b bytes.Buffer
		cmd.SetOut(&b)
		cmd.SetErr(&b)
		cmd.SetArgs(append([]string{"github"}, args...))
		err := cmd.Execute()
		return b.String(), err
	}
	preview, err := run(false)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"branches: ['main']", "fetch-depth: 0", "TRACE_NOTES_SIGNING_KEY", "require-signed: \"true\"", "pull-requests: read", "contents: write", "notes-carry@"} {
		if !strings.Contains(preview, s) {
			t.Errorf("missing %q in %s", s, preview)
		}
	}
	if _, err := os.Stat(filepath.Join(root, ".github")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("preview touched disk")
	}
	if output, err := exec.Command("git", "init", "-q", root).CombinedOutput(); err != nil {
		t.Fatalf("git init: %s", output)
	}
	for _, status := range []string{"preview", "created", "unchanged"} {
		args := []string{"--branch", "release/v2.1"}
		if status != "preview" {
			args = append(args, "--write")
		}
		out, err := run(true, args...)
		if err != nil {
			t.Fatal(err)
		}
		var res map[string]string
		if err := json.Unmarshal([]byte(out), &res); err != nil {
			t.Fatal(err)
		}
		if res["status"] != status || res["branch"] != "release/v2.1" || res["path"] != workflowPath || res["workflow"] != strings.Replace(preview, "['main']", "['release/v2.1']", 1) {
			t.Error(out)
		}
		if status != "preview" {
			if content, err := os.ReadFile(path); err != nil || string(content) != res["workflow"] {
				t.Fatalf("saved workflow: %s, %v", content, err)
			}
		}
	}
	if results, err := exec.Command("git", "-C", root, "ls-files").Output(); err != nil || len(results) != 0 {
		t.Errorf("index changed: %s, %v", results, err)
	}
	if err := os.WriteFile(path, []byte("custom\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := run(false, "--write"); err == nil {
		t.Fatal("replaced existing workflow")
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != "custom\n" {
		t.Fatal("edited existing workflow")
	}
}

func TestNotesGitHubLiteralBranch(t *testing.T) {
	for _, name := range []string{"", "HEAD", "-bad", "a/.bad", "a//b", "a/", "a.lock/b", "a..b", "a.", "main'", "a\nb", "!main", "features/**", "v+", "a?b", "${{github.ref}}", "foo[1]"} {
		if _, err := notesWorkflow(name); err == nil {
			t.Errorf("accepted %q", name)
		}
	}
}

func TestNotesGitHubRefusesSymlink(t *testing.T) {
	for _, name := range []string{".github", ".github/workflows", workflowPath} {
		root, outside := t.TempDir(), t.TempDir()
		link := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(link), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside, link); err != nil {
			t.Skip(err)
		}
		if _, err := saveNotesWorkflow(root, "workflow"); err == nil {
			t.Fatalf("followed %q", name)
		}
		if files, err := os.ReadDir(outside); err != nil || len(files) != 0 {
			t.Fatal("wrote outside checkout")
		}
	}
}
