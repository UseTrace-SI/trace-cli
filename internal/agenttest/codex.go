// Package agenttest imitates coding agents in tests: it writes the session
// files and hook payloads that they write. The records have the fields of the
// versions named at each type, with made-up content.
package agenttest

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"testing"
	"time"
)

// Codex is a thread of Codex 0.178.
type Codex struct {
	T    testing.TB
	Path string // of the session file, "" to write none
	CWD  string
	ID   string
	Now  func() time.Time
	// Parent is the thread that started this one as a subagent, and Copy tells
	// it to begin with a copy of the parent's history.
	Parent *Codex
	Copy   bool

	turn         string
	turns, calls int
	ordinal      int
	used         codexUsage
	lines        []map[string]any
	started      time.Time
}

type codexUsage struct{ in, cached, out int }

func (u codexUsage) record() map[string]any {
	return map[string]any{"input_tokens": u.in, "cached_input_tokens": u.cached, "cache_write_input_tokens": 0,
		"output_tokens": u.out, "reasoning_output_tokens": 0, "total_tokens": u.in + u.out}
}

// session is the thread the user talks to.
func (c *Codex) session() string {
	if c.Parent != nil {
		return c.Parent.session()
	}
	return c.ID
}

func (c *Codex) write(kind string, payload map[string]any) {
	c.T.Helper()
	c.ordinal++
	c.append(map[string]any{"timestamp": c.Now().UTC().Format("2006-01-02T15:04:05.000Z"), "ordinal": c.ordinal, "type": kind, "payload": payload})
}

func (c *Codex) append(line map[string]any) {
	c.T.Helper()
	c.lines = append(c.lines, line)
	if c.Path != "" {
		appendLine(c.T, c.Path, line)
	}
}

func appendLine(t testing.TB, path string, line map[string]any) {
	t.Helper()
	b, err := json.Marshal(line)
	if err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Write(append(b, '\n')); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

// Start writes the first line of the session file. A subagent's file goes on
// with the first line of its parent's and, for a copy, everything after it.
func (c *Codex) Start() {
	c.T.Helper()
	meta := map[string]any{"id": c.ID, "session_id": c.session(), "timestamp": c.Now().UTC().Format(time.RFC3339Nano),
		"cwd": c.CWD, "originator": "codex_cli_rs", "cli_version": "0.178.0", "source": "cli"}
	if c.Parent == nil {
		c.write("session_meta", meta)
		return
	}
	history := c.Parent.lines
	if !c.Copy {
		history = history[:1]
	}
	c.Parent.item(c.Now(), map[string]any{"type": "SubAgentActivity", "kind": "started", "agent_thread_id": c.ID})
	meta["source"] = map[string]any{"subagent": map[string]any{"thread_spawn": map[string]any{"parent_thread_id": c.Parent.ID, "depth": 1}}}
	meta["forked_from_id"] = c.Parent.ID
	meta["subagent_history_start_ordinal"] = len(history) + 2
	c.write("session_meta", meta)
	for _, line := range history {
		line = maps.Clone(line)
		c.ordinal++
		line["ordinal"], line["timestamp"] = c.ordinal, c.Now().UTC().Format("2006-01-02T15:04:05.000Z")
		c.append(line)
	}
	c.write("event_msg", map[string]any{"type": "thread_settings_applied"})
}

// Begin starts a turn. A subagent gets its request in another way than a
// message of the user.
func (c *Codex) Begin(prompt string) {
	c.T.Helper()
	c.turns++
	c.turn = fmt.Sprintf("%s-turn-%d", c.ID, c.turns)
	c.started = c.Now()
	c.write("event_msg", map[string]any{"type": "task_started", "turn_id": c.turn, "started_at": c.started.Unix()})
	c.message("user", "input_text", "<environment_context>\n  <cwd>"+c.CWD+"</cwd>\n</environment_context>")
	c.write("turn_context", map[string]any{"turn_id": c.turn, "cwd": c.CWD, "model": "gpt-5.2-codex", "summary": "auto",
		"sandbox_policy": map[string]any{"type": "workspace-write"}})
	if c.Parent != nil {
		c.write("response_item", map[string]any{"type": "agent_message", "content": []any{map[string]any{"type": "text", "text": prompt}}, "internal_chat_message_metadata_passthrough": c.inTurn()})
		return
	}
	c.User(prompt)
}

func (c *Codex) inTurn() map[string]any { return map[string]any{"turn_id": c.turn} }

func (c *Codex) message(role, kind, text string) {
	c.T.Helper()
	c.write("response_item", map[string]any{"type": "message", "role": role, "content": []any{map[string]any{"type": kind, "text": text}},
		"internal_chat_message_metadata_passthrough": c.inTurn()})
}

// User writes a message of the user: the request, or another one sent while
// the agent works on it.
func (c *Codex) User(text string) {
	c.T.Helper()
	c.message("user", "input_text", text)
	c.item(c.Now(), map[string]any{"type": "UserMessage", "content": []any{map[string]any{"type": "text", "text": text}}})
}

// Say writes a message of the agent.
func (c *Codex) Say(text string) {
	c.T.Helper()
	c.message("assistant", "output_text", text)
	c.item(c.Now(), map[string]any{"type": "AgentMessage", "content": []any{map[string]any{"type": "Text", "text": text}}})
}

func (c *Codex) item(from time.Time, item map[string]any) {
	c.T.Helper()
	c.calls++
	item["id"] = fmt.Sprintf("item-%d", c.calls)
	c.write("event_msg", map[string]any{"type": "item_completed", "thread_id": c.ID, "turn_id": c.turn, "item": item,
		"started_at_ms": from.UnixMilli(), "completed_at_ms": c.Now().UnixMilli()})
}

// Call is a script that Codex runs. What it does is written while it runs.
func (c *Codex) Call(input string, work func()) {
	c.T.Helper()
	returned := c.Open(input)
	work()
	returned()
}

// Open begins a call that returns when the function it returns is called.
func (c *Codex) Open(input string) (returned func()) {
	c.T.Helper()
	c.calls++
	id := fmt.Sprintf("call-%d", c.calls)
	c.write("response_item", map[string]any{"type": "custom_tool_call", "status": "completed", "call_id": id, "name": "exec", "input": input,
		"internal_chat_message_metadata_passthrough": c.inTurn()})
	return func() {
		c.write("response_item", map[string]any{"type": "custom_tool_call_output", "call_id": id,
			"output": []any{map[string]any{"type": "input_text", "text": "Script completed"}}, "internal_chat_message_metadata_passthrough": c.inTurn()})
	}
}

// Ran reports a command that began at from and has just finished. reads are
// the files it only read; without any, Codex does not know what it did.
func (c *Codex) Ran(from time.Time, command string, reads ...string) {
	c.T.Helper()
	parsed := []any{map[string]any{"type": "unknown", "cmd": command}}
	for i, path := range reads {
		if i == 0 {
			parsed = nil
		}
		parsed = append(parsed, map[string]any{"type": "read", "cmd": command, "name": path, "path": path})
	}
	c.item(from, map[string]any{"type": "CommandExecution", "command": []any{"bash", "-lc", command}, "cwd": c.CWD, "parsed_cmd": parsed,
		"status": "completed", "exit_code": 0, "aggregated_output": "", "duration": map[string]any{"secs": 0, "nanos": 0}})
}

// Patched reports a patch of the given files that has just been applied.
func (c *Codex) Patched(from time.Time, paths ...string) {
	c.T.Helper()
	changes := map[string]any{}
	for _, path := range paths {
		changes[path] = map[string]any{"type": "update", "unified_diff": "", "move_path": nil}
	}
	c.item(from, map[string]any{"type": "FileChange", "changes": changes, "status": "completed", "stdout": "", "stderr": ""})
}

// Used reports what a model request used, twice as Codex sometimes does.
func (c *Codex) Used(in, cached, out int) {
	c.T.Helper()
	c.used = codexUsage{c.used.in + in, c.used.cached + cached, c.used.out + out}
	for range 2 {
		c.write("event_msg", map[string]any{"type": "token_count", "info": map[string]any{
			"last_token_usage": codexUsage{in, cached, out}.record(), "total_token_usage": c.used.record(), "model_context_window": 272000}})
	}
}

// End finishes the turn.
func (c *Codex) End() {
	c.T.Helper()
	c.write("event_msg", map[string]any{"type": "task_complete", "turn_id": c.turn, "last_agent_message": "",
		"started_at": c.started.Unix(), "completed_at": c.Now().Unix()})
}

// Abort ends the turn as the user pressing Escape does.
func (c *Codex) Abort() {
	c.T.Helper()
	c.write("event_msg", map[string]any{"type": "turn_aborted", "turn_id": c.turn, "reason": "interrupted", "started_at": c.started.Unix()})
}

// Resume writes what Codex writes when it opens the session file again.
func (c *Codex) Resume() {
	c.T.Helper()
	c.write("event_msg", map[string]any{"type": "thread_settings_applied"})
}

// Hook is the input of the thread's hook of that name. A subagent's hooks name
// the main session.
func (c *Codex) Hook(name string, fields map[string]any) []byte {
	c.T.Helper()
	payload := map[string]any{"session_id": c.session(), "transcript_path": nil, "cwd": c.CWD, "hook_event_name": name, "model": "gpt-5.2-codex"}
	if c.Path != "" {
		payload["transcript_path"] = c.Path
	}
	if name != "SessionStart" && name != "SessionEnd" {
		payload["turn_id"] = c.turn
	}
	maps.Copy(payload, fields)
	b, err := json.Marshal(payload)
	if err != nil {
		c.T.Fatal(err)
	}
	return b
}
