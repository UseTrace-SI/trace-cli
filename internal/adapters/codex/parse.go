package codex

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/UseTrace-SI/trace-cli/internal/event"
	"github.com/UseTrace-SI/trace-cli/internal/repo"
)

// Parser turns the lines of a Codex session file into events.
type Parser struct {
	Root string
	State
}

// State is what later lines need from the earlier ones. The reader saves it,
// because the lines of one turn arrive over minutes.
type State struct {
	// SessionID is the session events are recorded in, and Thread Codex's ID
	// of the thread the file belongs to.
	SessionID string `json:"session_id"`
	Thread    string `json:"thread,omitempty"`
	Active    bool   `json:"active"`
	// Parent is the session a subagent works for.
	Parent string `json:"parent,omitempty"`
	// Copied is set while the file repeats the history of the thread that this
	// one was forked from. OwnFrom is where its own begins, if the file says.
	Copied  bool  `json:"copied,omitempty"`
	OwnFrom int64 `json:"own_from,omitempty"`
	Began   int64 `json:"began,omitempty"`
	// TurnID is Codex's ID of the turn, and Ended that of the last finished
	// one. Last is when the turn's latest line was written.
	TurnID string `json:"turn_id,omitempty"`
	Ended  string `json:"ended,omitempty"`
	Last   int64  `json:"last,omitempty"`
	// Model is the model named by the latest turn_context record; Codex
	// writes one before each turn.
	Model string `json:"model,omitempty"`
	// Items is set when the file lists finished commands and file changes with
	// their times. Older versions of Codex only name the calls.
	Items bool `json:"items,omitempty"`
	// Subagents is set once the thread has started one. Its own calls are in
	// another file.
	Subagents bool `json:"subagents,omitempty"`
	// Running are the calls that have not returned yet.
	Running []runningCall `json:"running,omitempty"`
	// Usage adds up the turn's model requests. Counted is the session's total
	// after the last one: Codex can report a request twice.
	Usage   usage `json:"usage"`
	Counted usage `json:"counted"`
}

type runningCall struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Since int64  `json:"since"`
}

type usage struct {
	Input      int64 `json:"input_tokens,omitempty"`
	Cached     int64 `json:"cached_input_tokens,omitempty"`
	CacheWrite int64 `json:"cache_write_input_tokens,omitempty"`
	Output     int64 `json:"output_tokens,omitempty"`
	Reasoning  int64 `json:"reasoning_output_tokens,omitempty"`
}

func (u *usage) add(n usage) {
	u.Input += max(0, n.Input)
	u.Cached += max(0, n.Cached)
	u.CacheWrite += max(0, n.CacheWrite)
	u.Output += max(0, n.Output)
	u.Reasoning += max(0, n.Reasoning)
}

type record struct {
	Timestamp string          `json:"timestamp"`
	Ordinal   int64           `json:"ordinal"`
	Type      string          `json:"type"`
	Payload   json.RawMessage `json:"payload"`
}

// payload has a RawMessage where the type of a field depends on the record.
type payload struct {
	Type         string          `json:"type"`
	ID           string          `json:"id"`
	SessionID    string          `json:"session_id"`
	Parent       string          `json:"parent_session_id"`
	ForkedFrom   string          `json:"forked_from_id"`
	HistoryStart int64           `json:"subagent_history_start_ordinal"`
	CWD          string          `json:"cwd"`
	Source       json.RawMessage `json:"source"`

	Role     string          `json:"role"`
	Content  json.RawMessage `json:"content"`
	Summary  json.RawMessage `json:"summary"`
	Name     string          `json:"name"`
	CallID   string          `json:"call_id"`
	Model    string          `json:"model"`
	TurnID   string          `json:"turn_id"`
	Metadata struct {
		TurnID string `json:"turn_id"`
	} `json:"internal_chat_message_metadata_passthrough"`
	Item        item  `json:"item"`
	StartedAt   int64 `json:"started_at_ms"`
	CompletedAt int64 `json:"completed_at_ms"`
	Info        *struct {
		Last  *usage `json:"last_token_usage"`
		Total *usage `json:"total_token_usage"`
	} `json:"info"`
}

// item is something Codex finished: a message, a command or a file change.
type item struct {
	Type   string `json:"type"`
	Status string `json:"status"`
	// Changes are the files of a FileChange.
	Changes map[string]struct {
		MovePath string `json:"move_path"`
	} `json:"changes"`
	// ParsedCmd says what a CommandExecution does, as far as Codex knows.
	CWD       string `json:"cwd"`
	ParsedCmd []struct {
		Type string `json:"type"`
		Path string `json:"path"`
	} `json:"parsed_cmd"`
	// Path is the file of an ImageView.
	Path         string `json:"path"`
	Server       string `json:"server"`
	Tool         string `json:"tool"`
	ReadOnlyHint bool   `json:"readOnlyHint"`
}

// Feed reads one line.
func (p *Parser) Feed(line []byte) ([]event.Event, error) {
	if !p.Active && p.SessionID != "" && !bytes.Contains(line, []byte("session_meta")) {
		return nil, nil // a session of another repository
	}
	var r record
	if err := json.Unmarshal(line, &r); err != nil {
		return nil, fmt.Errorf("parsing Codex rollout: %w", err)
	}
	at := time.Now().UnixMilli()
	if written, err := time.Parse(time.RFC3339Nano, r.Timestamp); err == nil {
		at = written.UnixMilli()
	}
	var x payload
	if err := json.Unmarshal(r.Payload, &x); err != nil {
		return nil, fmt.Errorf("parsing Codex payload: %w", err)
	}
	if r.Type == "session_meta" {
		return p.identified(p.sessionMeta(x, at), at), nil
	}
	if !p.Active || p.SessionID == "" {
		return nil, nil
	}
	if p.Copied {
		if p.OwnFrom > 0 {
			p.Copied = r.Ordinal < p.OwnFrom
		} else {
			// The copy is written at once, when the thread is made.
			p.Copied = x.Type != "thread_settings_applied" && at-p.Began < copyTime
		}
		if p.Copied {
			return nil, nil
		}
	}
	return p.identified(p.events(r.Type, x, at), at), nil
}

// copyTime is how long Codex can take to copy the history of a thread.
const copyTime = 2000 // milliseconds

// identified completes events with what all of a thread have in common.
func (p *Parser) identified(events []event.Event, at int64) []event.Event {
	for i := range events {
		ev := &events[i]
		ev.Agent, ev.AgentSessionID, ev.Worktree = "codex", p.SessionID, p.Root
		if p.Parent != "" {
			ev.ParentSessionID, ev.SubagentID = p.Parent, p.Thread
		}
		if ev.At == 0 {
			ev.At = at
		}
		*ev = ev.Sanitized()
	}
	return events
}

func (p *Parser) sessionMeta(x payload, at int64) []event.Event {
	if thread := cmp.Or(x.ID, x.SessionID); p.Thread == "" {
		p.Thread = thread
	} else if p.Thread != thread {
		return nil // the thread that this one was forked from
	}
	p.Copied, p.OwnFrom, p.Began = x.ForkedFrom != "", x.HistoryStart, at
	p.SessionID = cmp.Or(x.SessionID, x.ID)
	parent := x.Parent
	if parent == "" && len(x.Source) > 0 {
		var src struct {
			Subagent *struct {
				ThreadSpawn *struct {
					ParentThreadID string `json:"parent_thread_id"`
				} `json:"thread_spawn"`
			} `json:"subagent"`
		}
		if err := json.Unmarshal(x.Source, &src); err == nil && src.Subagent != nil && src.Subagent.ThreadSpawn != nil {
			parent = src.Subagent.ThreadSpawn.ParentThreadID
		}
	}
	if parent != "" {
		// A subagent can start others. They all work for the main session,
		// which is the one its session_id names.
		if p.Parent = p.SessionID; p.Parent == p.Thread {
			p.Parent = parent
		}
		p.SessionID = p.Parent + ":" + p.Thread
	}
	p.Active = filepath.Clean(x.CWD) == filepath.Clean(p.Root)
	if !p.Active && filepath.IsAbs(x.CWD) {
		worktree, err := repo.FindWorktreeRoot(x.CWD)
		root, rootErr := filepath.EvalSymlinks(p.Root)
		p.Active = err == nil && rootErr == nil && worktree == root
	}
	if !p.Active {
		return nil
	}
	return []event.Event{{Kind: event.SessionStart}}
}

func (p *Parser) events(kind string, x payload, at int64) []event.Event {
	if x.Type == "task_started" {
		return p.begin(x.TurnID, at)
	}
	if turn := cmp.Or(x.Metadata.TurnID, x.TurnID); p.TurnID == "" && turn != p.Ended && (x.Type != "item_completed" || p.Ended == "") {
		p.TurnID = turn // reading began in the middle of a turn
	}
	if x.Type != "thread_settings_applied" {
		p.Last = at
	}
	switch kind {
	case "turn_context":
		if model := event.CleanModel(x.Model); model != "" {
			p.Model = model
		}
	case "event_msg":
		switch x.Type {
		case "token_count":
			if x.Info == nil || x.Info.Last == nil || x.Info.Total != nil && *x.Info.Total == p.Counted {
				return nil
			}
			if x.Info.Total != nil {
				p.Counted = *x.Info.Total
			}
			p.Usage.add(*x.Info.Last)
		case "item_completed":
			return p.finished(x)
		case "task_complete", "turn_aborted":
			return p.end(x.Type == "turn_aborted", at)
		}
	case "response_item":
		return p.response(x, at)
	}
	return nil
}

// begin starts a turn. One that is still open then was cut off: Codex was
// killed.
func (p *Parser) begin(turn string, at int64) []event.Event {
	var events []event.Event
	if p.TurnID != "" && p.Last > 0 {
		cut := p.Last
		if len(p.Running) > 0 {
			cut = at // a command can have gone on after that
		}
		events = p.end(true, p.Last)
		events[len(events)-1].At = cut
	}
	p.TurnID, p.Usage, p.Running, p.Last = turn, usage{}, nil, at
	if p.Parent != "" {
		// It works for the turn that is running now, which can be a later one
		// than the turn that started it.
		events = append(events, event.Event{Kind: event.SessionStart})
	}
	return events
}

// response reads what the model received or produced.
func (p *Parser) response(x payload, at int64) []event.Event {
	switch x.Type {
	case "message":
		message := joined(x.Content, map[string]string{"user": "input_text", "assistant": "output_text"}[x.Role])
		switch {
		case x.Role == "user" && !bootstrapContext(message):
			if p.TurnID == "" { // older versions do not mark the start of a turn
				p.Usage = usage{}
			}
			return []event.Event{{Kind: event.TurnStart, Prompt: message, AgentTurnID: p.TurnID}}
		case x.Role == "assistant" && message != "":
			return []event.Event{{Kind: event.TurnContext, ContextType: "response", Text: message}}
		}
	case "reasoning":
		if thinking := joined(x.Summary, ""); thinking != "" {
			return []event.Event{{Kind: event.TurnContext, ContextType: "thinking", Text: thinking}}
		}
	case "function_call", "custom_tool_call":
		p.Subagents = p.Subagents || x.Name == "spawn_agent"
		if !p.Items {
			return []event.Event{{Kind: event.ToolEdit, ToolName: x.Name}}
		}
		// What the call does is listed when it is finished. Only a script can
		// be cut off in the middle of its commands.
		if x.Type == "custom_tool_call" {
			p.Running = append(slices.Clip(p.Running), runningCall{x.CallID, x.Name, at})
		}
	case "custom_tool_call_output":
		var running []runningCall
		for _, call := range p.Running {
			if call.ID != x.CallID {
				running = append(running, call)
			}
		}
		p.Running = running
	}
	return nil
}

// joined returns the text of a message's parts, or only of those of one kind.
func joined(raw json.RawMessage, kind string) string {
	var parts []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	_ = json.Unmarshal(raw, &parts) // null or an unknown form has no text
	var text []string
	for _, part := range parts {
		if kind == "" || part.Type == kind {
			text = append(text, part.Text)
		}
	}
	return strings.Join(text, "\n")
}

// finished reads an item the agent is done with.
func (p *Parser) finished(x payload) []event.Event {
	p.Items = true
	p.Subagents = p.Subagents || x.Item.Type == "SubAgentActivity"
	if x.TurnID != p.TurnID {
		return nil // a command left running by an earlier turn
	}
	ev := event.Event{Kind: event.ToolEdit, At: x.CompletedAt}
	if x.StartedAt > 0 {
		ev.DurationMS = max(1, x.CompletedAt-x.StartedAt)
	}
	switch x.Item.Type {
	case "FileChange":
		if x.Item.Status != "completed" {
			return nil
		}
		ev.ToolName = "apply_patch"
		for path, change := range x.Item.Changes {
			ev.Paths = append(ev.Paths, path)
			if change.MovePath != "" {
				ev.Paths = append(ev.Paths, change.MovePath)
			}
		}
		if len(ev.Paths) == 0 {
			return nil
		}
		slices.Sort(ev.Paths)
	case "CommandExecution":
		if x.Item.Status == "declined" {
			return nil
		}
		ev.ToolName = "exec_command"
		reads := len(x.Item.ParsedCmd) > 0
		for _, part := range x.Item.ParsedCmd {
			switch part.Type {
			case "read":
				if !filepath.IsAbs(part.Path) {
					part.Path = filepath.Join(cmp.Or(x.Item.CWD, p.Root), part.Path)
				}
				ev.Paths = append(ev.Paths, part.Path)
			case "search", "list_files":
			default:
				reads = false
			}
		}
		if reads {
			ev.Kind = event.FileRead
		} else {
			ev.Paths = nil // it did more than read them
		}
	case "McpToolCall":
		if x.Item.ReadOnlyHint {
			return nil
		}
		ev.ToolName = "mcp__" + x.Item.Server + "__" + x.Item.Tool
	case "ImageView":
		ev.Kind, ev.ToolName, ev.Paths = event.FileRead, "view_image", []string{x.Item.Path}
	default:
		return nil
	}
	return []event.Event{ev}
}

// end closes the turn. A call that has not returned was cut off.
func (p *Parser) end(aborted bool, at int64) []event.Event {
	var events []event.Event
	for _, call := range p.Running {
		events = append(events, event.Event{Kind: event.ToolEdit, ToolName: call.Name, At: at, DurationMS: max(1, at-call.Since)})
	}
	used := p.Usage
	events = append(events, event.Event{
		Kind: event.TurnEnd, At: at, Interrupted: aborted, AllCalls: p.Items && !p.Subagents, AgentTurnID: p.TurnID,
		Model:           p.Model,
		TokensIn:        max(0, used.Input-used.Cached-used.CacheWrite),
		CacheReadTokens: used.Cached, CacheWriteTokens: used.CacheWrite,
		TokensOut: used.Output, ReasoningTokens: used.Reasoning,
	})
	p.Ended = cmp.Or(p.TurnID, p.Ended)
	p.TurnID, p.Usage, p.Running = "", usage{}, nil
	return events
}

// PatchPaths lists the files an apply_patch call adds, changes, deletes or
// moves. Every other line of a patch starts with "+", "-", " " or "@@".
func PatchPaths(patch string) []string {
	var paths []string
	for line := range strings.Lines(patch) {
		for _, header := range []string{"*** Add File: ", "*** Update File: ", "*** Delete File: ", "*** Move to: "} {
			name, ok := strings.CutPrefix(line, header)
			if name = strings.TrimSpace(name); ok && name != "" && !slices.Contains(paths, name) {
				paths = append(paths, name)
			}
		}
	}
	return paths
}

// Codex persists setup instructions and environment/abort notices as user-role
// messages too. They must not open a turn before the actual user request. Only
// complete known context envelopes are skipped; appended user text is retained.
func bootstrapContext(text string) bool {
	text = strings.TrimSpace(text)
	if header, rest, ok := strings.Cut(text, "\n"); ok && (header == "# AGENTS.md instructions" || strings.HasPrefix(header, "# AGENTS.md instructions for ")) {
		rest = strings.TrimSpace(rest)
		end := strings.LastIndex(rest, "</INSTRUCTIONS>")
		if !strings.HasPrefix(rest, "<INSTRUCTIONS>") || end < len("<INSTRUCTIONS>") {
			return false
		}
		text = strings.TrimSpace(rest[end+len("</INSTRUCTIONS>"):])
		if text == "" {
			return true
		}
	}
	for _, tag := range []string{"environment_context", "user_instructions", "turn_aborted"} {
		if strings.HasPrefix(text, "<"+tag+">") && strings.HasSuffix(text, "</"+tag+">") {
			// A second close tag indicates additional text/blocks, not a single
			// context envelope. Do not silently discard a real request.
			return strings.Count(text, "</"+tag+">") == 1
		}
	}
	return false
}
