package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/UseTrace-SI/trace-cli/internal/engine"
	"github.com/UseTrace-SI/trace-cli/internal/platform"
	"github.com/UseTrace-SI/trace-cli/internal/testpath"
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
	// The session list dates the session; it is not a session itself.
	if err := os.WriteFile(filepath.Join(dir, "sessions.json"), []byte(`[{"sessionId":"c1","dateCreated":"1767323045000"}]`), 0600); err != nil {
		t.Fatal(err)
	}
	out, err := runImport(t, root, "--from", "continue")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "imported 1 sessions, 1 turns and 2 messages") || strings.Contains(out, "sessions.json") {
		t.Fatalf("output = %q", out)
	}
	if at := queryInt(t, root, "SELECT started_at FROM turns"); at != 1767323045000 {
		t.Fatalf("turn time = %d", at)
	}
}

// Continue's global store holds every workspace's sessions: only this
// repository's are imported, dated from the session list, with the files
// they read relative to the repository.
func TestImportContinueGlobalStoreKeepsThisWorkspace(t *testing.T) {
	root := competitiveRepo(t)
	if real, err := filepath.EvalSymlinks(root); err == nil {
		root = real
	}
	home := t.TempDir()
	testpath.SetHome(t, home)
	dir := filepath.Join(home, ".continue", "sessions")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	here := platform.FileURI(root, "")
	write := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("mine.json", `{"sessionId":"mine","title":"t","workspaceDirectory":"`+here+`","history":[
		{"message":{"role":"user","content":"fix the client"},"contextItems":[
			{"name":"client.go","description":"","content":"","id":{"providerTitle":"file","itemId":"1"},"uri":{"type":"file","value":"`+here+`/client.go"}},
			{"name":"notes","description":"","content":"","id":{"providerTitle":"file","itemId":"2"},"uri":{"type":"file","value":"file:///elsewhere/notes.md"}}]},
		{"message":{"role":"assistant","content":"fixed"},"contextItems":[]}]}`)
	write("other.json", `{"sessionId":"other","title":"t","workspaceDirectory":"file:///elsewhere/project","history":[
		{"message":{"role":"user","content":"OTHER-PROJECT-SECRET plan"},"contextItems":[]}]}`)
	write("remote.json", `{"sessionId":"remote","title":"t","workspaceDirectory":"vscode-remote://ssh-remote+host/home/u/repo","history":[
		{"message":{"role":"user","content":"REMOTE-WORKSPACE plan"},"contextItems":[]}]}`)
	write("none.json", `{"sessionId":"none","title":"t","workspaceDirectory":"","history":[
		{"message":{"role":"user","content":"no workspace"},"contextItems":[]}]}`)
	write("sessions.json", `[{"sessionId":"mine","dateCreated":"1767323045000"},{"sessionId":"other","dateCreated":"1767323046000"}]`)

	out, err := runImport(t, root, "--from", "continue")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"imported 1 sessions, 1 turns and 2 messages", "2 Continue sessions of other workspaces",
		"1 Continue sessions that name no workspace"} {
		if !strings.Contains(out, want) {
			t.Fatalf("output lacks %q:\n%s", want, out)
		}
	}
	if n := queryInt(t, root, "SELECT COUNT(*) FROM turns WHERE prompt LIKE '%OTHER-PROJECT%' OR prompt LIKE '%REMOTE-WORKSPACE%' OR prompt='no workspace'"); n != 0 {
		t.Fatalf("other workspaces imported: %d", n)
	}
	if at := queryInt(t, root, "SELECT started_at FROM turns"); at != 1767323045000 {
		t.Fatalf("turn time = %d", at)
	}
	e, err := engine.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	var files string
	if err := e.DB.QueryRow("SELECT files_read FROM turns").Scan(&files); err != nil {
		t.Fatal(err)
	}
	if files != `["client.go"]` {
		t.Fatalf("files read = %s", files)
	}
	if _, err := runImport(t, root, "--from", "continue", "--path", filepath.Join(dir, "remote.json")); err == nil ||
		!strings.Contains(err.Error(), "other workspaces") {
		t.Fatalf("explicit remote session: %v", err)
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

// Imported turns have no step, so search names their session, which
// trace messages --session opens.
func TestSearchFindsImportedTurns(t *testing.T) {
	root := competitiveRepo(t)
	dir := filepath.Join(root, ".continue", "sessions")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	session := `{"sessionId":"c1","title":"t","history":[
		{"message":{"role":"user","content":"backfilled zebrafish question"}},
		{"message":{"role":"assistant","content":"backfilled answer"}}]}`
	if err := os.WriteFile(filepath.Join(dir, "c1.json"), []byte(session), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := runImport(t, root, "--from", "continue"); err != nil {
		t.Fatal(err)
	}
	var id string
	if err := func() error {
		e, err := engine.Open(root)
		if err != nil {
			return err
		}
		defer e.Close()
		return e.DB.QueryRow("SELECT id FROM sessions WHERE source='continue'").Scan(&id)
	}(); err != nil {
		t.Fatal(err)
	}
	jsonOut := false
	out, err := runTestCommand(t, searchCommand(&root, &jsonOut), "zebrafish", "--source", "history")
	if err != nil || !strings.Contains(out, "session "+id+"  continue (imported)  backfilled zebrafish question") {
		t.Fatalf("text search: %v\n%s", err, out)
	}
	out, err = runTestCommand(t, searchCommand(&root, &jsonOut), "zebrafish", "--source", "history", "--compact")
	if err != nil || !strings.Contains(out, "history  "+id+"  imported_turn  backfilled zebrafish question") {
		t.Fatalf("compact search: %v\n%s", err, out)
	}
	jsonOut = true
	out, err = runTestCommand(t, searchCommand(&root, &jsonOut), "zebrafish", "--source", "history")
	if err != nil || !strings.Contains(out, `"kind":"imported_turn","id":"`+id+`"`) || strings.Contains(out, `"step"`) {
		t.Fatalf("json search: %v\n%s", err, out)
	}
	jsonOut = false
	out, err = runTestCommand(t, messagesCommand(&root, &jsonOut), "--session", id)
	if err != nil || !strings.Contains(out, "backfilled answer") {
		t.Fatalf("messages --session: %v\n%s", err, out)
	}
}
