package interop

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/UseTrace-SI/trace-cli/internal/store"
)

func TestImportConversations(t *testing.T) {
	root := t.TempDir()
	db, err := store.Open(filepath.Join(root, ".trace", "trace.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	convs := []ImportedConversation{{
		Source: "aider", Ref: "chat#0", AgentSID: "aider-1", StartedAt: 1000,
		Turns: []ImportedTurn{
			{Prompt: "fix AKIAIOSFODNN7EXAMPLE", Response: "done", ToolCalls: []string{"edit"}, FilesRead: []string{"a.go"}, At: 1000},
			{Prompt: "second", At: 1001},
		},
	}}
	report, err := ImportConversations(context.Background(), db.DB, root, convs)
	if err != nil {
		t.Fatal(err)
	}
	if report.Sessions != 1 || report.Turns != 2 || report.Messages != 3 {
		t.Fatalf("report = %+v", report)
	}
	var source string
	var started, ended int64
	var sessionID string
	var agentName string
	if err := db.QueryRow("SELECT id,agent,source,started_at,ended_at FROM sessions").Scan(&sessionID, &agentName, &source, &started, &ended); err != nil {
		t.Fatal(err)
	}
	if agentName != "aider" || source != "aider" || started != 1000 || ended != 1001 {
		t.Errorf("session = %s %s %d %d", agentName, source, started, ended)
	}
	var prompt string
	if err := db.QueryRow("SELECT prompt FROM turns ORDER BY seq LIMIT 1").Scan(&prompt); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(prompt, "AKIAIOSFODNN7EXAMPLE") || !strings.Contains(prompt, "fix") {
		t.Errorf("prompt was not redacted: %q", prompt)
	}
	var messages int
	if err := db.QueryRow("SELECT COUNT(*) FROM messages WHERE session_id=?", sessionID).Scan(&messages); err != nil {
		t.Fatal(err)
	}
	if messages != 3 {
		t.Errorf("messages = %d, want 3", messages)
	}

	again, err := ImportConversations(context.Background(), db.DB, root, convs)
	if err != nil {
		t.Fatal(err)
	}
	if again.Sessions != 0 || again.Turns != 0 || again.Skipped != 1 {
		t.Fatalf("second import = %+v", again)
	}
	var sessions, turns int
	if err := db.QueryRow("SELECT (SELECT COUNT(*) FROM sessions),(SELECT COUNT(*) FROM turns)").Scan(&sessions, &turns); err != nil {
		t.Fatal(err)
	}
	if sessions != 1 || turns != 2 {
		t.Errorf("after re-import sessions=%d turns=%d", sessions, turns)
	}
}
