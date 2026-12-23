package agenttest

import (
	"encoding/json"
	"fmt"
	"maps"
	"testing"
	"time"
)

// Claude is a session of Claude Code 2.1.
type Claude struct {
	T    testing.TB
	Path string // of the transcript, "" to write none
	CWD  string
	ID   string
	Now  func() time.Time
	// Agent is set for a subagent, which has a transcript of its own.
	Agent string

	records, replies int
	input, output    int // of the next reply
}

func (c *Claude) write(kind string, message map[string]any) {
	c.T.Helper()
	if c.Path == "" {
		return
	}
	c.records++
	appendLine(c.T, c.Path, map[string]any{"type": kind, "uuid": fmt.Sprintf("%s-%s-%d", c.ID, c.Agent, c.records),
		"timestamp": c.Now().UTC().Format("2006-01-02T15:04:05.000Z"), "sessionId": c.ID, "cwd": c.CWD, "isSidechain": c.Agent != "", "message": message})
}

// User writes what the user asked for.
func (c *Claude) User(text string) {
	c.T.Helper()
	c.write("user", map[string]any{"role": "user", "content": text})
}

// Uses sets the tokens of the next reply.
func (c *Claude) Uses(input, output int) { c.input, c.output = input, output }

// reply writes one reply. Each part is a record, and all repeat its tokens
// and why it stopped.
func (c *Claude) reply(stop string, parts ...map[string]any) {
	c.T.Helper()
	c.replies++
	for _, part := range parts {
		c.write("assistant", map[string]any{"id": fmt.Sprintf("msg-%s-%s-%d", c.ID, c.Agent, c.replies), "role": "assistant", "model": "claude-sonnet-4-5",
			"stop_reason": stop, "content": []any{part}, "usage": map[string]any{"input_tokens": c.input, "output_tokens": c.output,
				"cache_read_input_tokens": 0, "cache_creation_input_tokens": 0}})
	}
	c.input, c.output = 0, 0
}

// Say writes the agent's last message of a turn.
func (c *Claude) Say(text string) {
	c.T.Helper()
	c.reply("end_turn", map[string]any{"type": "thinking", "thinking": ""}, map[string]any{"type": "text", "text": text})
}

// Call writes a tool call. returned writes its result.
func (c *Claude) Call(id, tool string, input map[string]any) (returned func(failed bool)) {
	c.T.Helper()
	c.reply("tool_use", map[string]any{"type": "text", "text": "Now " + tool + "."}, map[string]any{"type": "tool_use", "id": id, "name": tool, "input": input})
	return func(failed bool) {
		c.write("user", map[string]any{"role": "user", "content": []any{map[string]any{"type": "tool_result", "tool_use_id": id, "content": "ok", "is_error": failed}}})
	}
}

// Hook is the input of the session's hook of that name.
func (c *Claude) Hook(name string, fields map[string]any) []byte {
	c.T.Helper()
	payload := map[string]any{"session_id": c.ID, "transcript_path": c.Path, "cwd": c.CWD, "hook_event_name": name}
	maps.Copy(payload, fields)
	b, err := json.Marshal(payload)
	if err != nil {
		c.T.Fatal(err)
	}
	return b
}
