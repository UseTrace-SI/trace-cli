package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/UseTrace-SI/trace-cli/internal/engine"
)

func runImport(t *testing.T, root string, args ...string) (string, error) {
	t.Helper()
	jsonOutput := false
	cmd := importCommand(&root, &jsonOutput)
	cmd.SetArgs(args)
	var out bytes.Buffer
	cmd.SetOut(&out)
	err := cmd.Execute()
	return out.String(), err
}

func TestImportAiderHistoryCLI(t *testing.T) {
	root := competitiveRepo(t)
	history := "\n# aider chat started at 2026-01-02 03:04:05\n\n> Aider v0.86.1  \n\n#### add retry  \n\nI added retry.\n\n> Applied edit to client.go  \n"
	if err := os.WriteFile(filepath.Join(root, ".aider.chat.history.md"), []byte(history), 0600); err != nil {
		t.Fatal(err)
	}
	out, err := runImport(t, root, "--from", "aider")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "imported 1 sessions, 1 turns and 2 messages") {
		t.Fatalf("output = %q", out)
	}
	e, err := engine.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	var agent, source string
	if err := e.DB.QueryRow("SELECT agent,source FROM sessions").Scan(&agent, &source); err != nil {
		t.Fatal(err)
	}
	if agent != "aider" || source != "aider" {
		t.Errorf("session = %s/%s", agent, source)
	}
	var prompt string
	if err := e.DB.QueryRow("SELECT prompt FROM turns").Scan(&prompt); err != nil {
		t.Fatal(err)
	}
	if prompt != "add retry" {
		t.Errorf("prompt = %q", prompt)
	}
	var reply string
	if err := e.DB.QueryRow("SELECT content FROM messages WHERE role='assistant'").Scan(&reply); err != nil {
		t.Fatal(err)
	}
	if reply != "I added retry." {
		t.Errorf("reply = %q", reply)
	}

	out, err = runImport(t, root, "--from", "aider")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "imported 0 sessions") || !strings.Contains(out, "1 skipped") {
		t.Fatalf("second import output = %q", out)
	}
}

func TestImportContinueHistoryCLI(t *testing.T) {
	root := competitiveRepo(t)
	dir := filepath.Join(root, ".continue", "sessions")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	session := `{"sessionId":"c1","title":"t","history":[
		{"message":{"role":"user","content":"hello"}},
		{"message":{"role":"assistant","content":"hi there"}}]}`
	if err := os.WriteFile(filepath.Join(dir, "c1.json"), []byte(session), 0600); err != nil {
		t.Fatal(err)
	}
	// The index file has no history and is reported, not fatal.
	if err := os.WriteFile(filepath.Join(dir, "sessions.json"), []byte(`[{"sessionId":"c1"}]`), 0600); err != nil {
		t.Fatal(err)
	}
	out, err := runImport(t, root, "--from", "continue")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "imported 1 sessions, 1 turns and 2 messages") || !strings.Contains(out, "sessions.json") {
		t.Fatalf("output = %q", out)
	}
}

func TestImportAgentHistoryErrors(t *testing.T) {
	root := competitiveRepo(t)
	if _, err := runImport(t, root, "--from", "aider"); err == nil || !strings.Contains(err.Error(), "no aider chat history") {
		t.Fatalf("missing history error = %v", err)
	}
	bad := filepath.Join(t.TempDir(), "bad.json")
	if err := os.WriteFile(bad, []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := runImport(t, root, "--from", "continue", "--path", bad); err == nil || !strings.Contains(err.Error(), "invalid Continue session JSON") {
		t.Fatalf("malformed history error = %v", err)
	}
	if _, err := runImport(t, root, "--from", "git-ai", "--path", bad); err == nil || !strings.Contains(err.Error(), "--path applies only") {
		t.Fatalf("path with other source error = %v", err)
	}
}
