package agenttest

import (
	"encoding/json"
	"fmt"
	"maps"
	"testing"
)

// Cursor is a conversation with Cursor's agent. It tells Trace everything
// through hooks, whose payloads have the fields of
// docs.grok.com/build/agents-window/hooks as of December 2026.
type Cursor struct {
	T   testing.TB
	CWD string
	ID  string

	generation int
}

// Begin starts a generation, as each message of the user does.
func (c *Cursor) Begin() { c.generation++ }

// Hook is the input of the conversation's hook of that name.
func (c *Cursor) Hook(name string, fields map[string]any) []byte {
	c.T.Helper()
	payload := map[string]any{"conversation_id": c.ID, "generation_id": fmt.Sprintf("%s-generation-%d", c.ID, c.generation), "model": "composer-2",
		"hook_event_name": name, "cursor_version": "2.4.0", "workspace_roots": []string{c.CWD}, "user_email": nil, "transcript_path": nil}
	if name == "sessionStart" || name == "sessionEnd" {
		payload["session_id"] = c.ID
	}
	maps.Copy(payload, fields)
	b, err := json.Marshal(payload)
	if err != nil {
		c.T.Fatal(err)
	}
	return b
}
