package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/UseTrace-SI/trace-cli/internal/engine"
)

func TestDAGShortIDAndEmptyJSON(t *testing.T) {
	root := t.TempDir()
	if out, err := exec.Command("git", "-C", root, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("git init: %s: %v", out, err)
	}
	e, err := engine.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	e.Close()

	// Empty repo returns [] for --json
	jsonOut := true
	cmd := dagCommand(&root, &jsonOut)
	var out bytes.Buffer
	cmd.SetOut(&out)
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(out.String()) != "[]" {
		t.Fatalf("empty dag json = %q, want []", out.String())
	}

	// Short op ID (<8 chars) must not panic in text output
	e, err = engine.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.DB.Exec("INSERT INTO ops(id,path,kind,source,parent_op_id,at) VALUES('p1','a.go','modify','tool',NULL,1),('c1','a.go','modify','tool','p1',2)"); err != nil {
		t.Fatal(err)
	}
	e.Close()

	jsonOut = false
	cmd = dagCommand(&root, &jsonOut)
	out.Reset()
	cmd.SetOut(&out)
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "c1 tool a.go (parent p1)") {
		t.Fatalf("short id dag output = %q", out.String())
	}
}

func TestExpertsEscapesLikeWildcardsAndReturnsEmptyArray(t *testing.T) {
	root := t.TempDir()
	if out, err := exec.Command("git", "-C", root, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("git init: %s: %v", out, err)
	}
	e, err := engine.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		"INSERT INTO sessions(id,agent,worktree,started_at) VALUES('s1','codex','" + root + "',1),('s2','claude-code','" + root + "',2)",
		"INSERT INTO turns(id,session_id,seq,prompt,started_at) VALUES('t1','s1',1,'p1',1),('t2','s2',2,'p2',2)",
		"INSERT INTO ops(id,turn_id,path,kind,source,at) VALUES('o1','t1','my_pkg/a.go','modify','tool',1),('o2','t2','myXpkg/b.go','modify','tool',2)",
	} {
		if _, err := e.DB.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	e.Close()

	jsonOut := true
	cmd := expertsCommand(&root, &jsonOut)
	cmd.SetArgs([]string{"--path", "my_pkg/"})
	var out bytes.Buffer
	cmd.SetOut(&out)
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	var got []map[string]any
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatalf("invalid json %q: %v", out.String(), err)
	}
	if len(got) != 1 || got[0]["agent"] != "codex" {
		t.Fatalf("LIKE wildcard was not escaped: %v", got)
	}

	cmd = expertsCommand(&root, &jsonOut)
	cmd.SetArgs([]string{"--path", "nonexistent/"})
	out.Reset()
	cmd.SetOut(&out)
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(out.String()) != "[]" {
		t.Fatalf("empty experts json = %q, want []", out.String())
	}
}

func TestCommentsHonorsTraceignoreAndEmptyJSON(t *testing.T) {
	root := t.TempDir()
	if out, err := exec.Command("git", "-C", root, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("git init: %s: %v", out, err)
	}
	if err := os.WriteFile(filepath.Join(root, ".traceignore"), []byte("private.txt\n"), 0600); err != nil {
		t.Fatal(err)
	}
	e, err := engine.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	e.Close()

	jsonOut := true
	cmd := commentsCommand(&root, &jsonOut)
	cmd.SetArgs([]string{"list"})
	var out bytes.Buffer
	cmd.SetOut(&out)
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(out.String()) != "[]" {
		t.Fatalf("empty comments json = %q, want []", out.String())
	}

	cmd = commentsCommand(&root, &jsonOut)
	cmd.SetArgs([]string{"add", "private.txt", "1", "secret"})
	if err := cmd.Execute(); err == nil {
		t.Fatal("comments add accepted .traceignore file")
	}
}

func TestSplitShellWordsAndHookRootWithoutGit(t *testing.T) {
	words, err := splitShellWords(`trail create --title "Fix auth bug" --goal 'no spaces lost'`)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"trail", "create", "--title", "Fix auth bug", "--goal", "no spaces lost"}
	if strings.Join(words, "|") != strings.Join(want, "|") {
		t.Fatalf("splitShellWords = %v, want %v", words, want)
	}
	if _, err := splitShellWords(`trail create --title "unterminated`); err == nil {
		t.Fatal("expected error for unterminated quote")
	}

	// hookRootFromFlag("") works even with empty PATH (no git subprocess)
	root := t.TempDir()
	if out, err := exec.Command("git", "-C", root, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("git init: %s: %v", out, err)
	}
	sub := filepath.Join(root, "a", "b")
	if err := os.MkdirAll(sub, 0700); err != nil {
		t.Fatal(err)
	}
	t.Chdir(sub)
	t.Setenv("PATH", "")
	got, err := hookRootFromFlag("")
	if err != nil {
		t.Fatalf("hookRootFromFlag failed without git on PATH: %v", err)
	}
	wantRoot, _ := filepath.EvalSymlinks(root)
	gotRoot, _ := filepath.EvalSymlinks(got)
	if gotRoot != wantRoot {
		t.Fatalf("hookRootFromFlag = %q, want %q", gotRoot, wantRoot)
	}
}
