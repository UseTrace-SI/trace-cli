package claudecode

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/UseTrace-SI/trace-cli/internal/event"
)

type payload struct {
	SessionID            string `json:"session_id"`
	ParentSessionID      string `json:"parent_session_id"`
	ParentSessionCamel   string `json:"parentSessionId"`
	AgentID              string `json:"agent_id"`
	TranscriptPath       string `json:"transcript_path"`
	AgentTranscriptPath  string `json:"agent_transcript_path"`
	CWD                  string `json:"cwd"`
	HookEventName        string `json:"hook_event_name"`
	Prompt               string `json:"prompt"`
	ToolName             string `json:"tool_name"`
	LastAssistantMessage string `json:"last_assistant_message"`
	ToolUseID            string `json:"tool_use_id"`
	DurationMS           int64  `json:"duration_ms"`
	ToolInput            struct {
		FilePath     string `json:"file_path"`
		NotebookPath string `json:"notebook_path"`
	} `json:"tool_input"`
}

func Parse(name string, body []byte, root string) ([]event.Event, error) {
	var p payload
	if err := json.Unmarshal(body, &p); err != nil {
		return nil, fmt.Errorf("parsing Claude hook: %w", err)
	}
	if p.HookEventName != "" && p.HookEventName != name {
		return nil, fmt.Errorf("claude event name mismatch: %s != %s", p.HookEventName, name)
	}
	if p.SessionID == "" {
		return nil, nil
	}
	if p.AgentID != "" {
		switch name {
		case "PostToolUse", "PostToolUseFailure", "SubagentStart", "SubagentStop":
		default:
			return nil, nil
		}
	}
	parentSID := p.ParentSessionID
	if parentSID == "" {
		parentSID = p.ParentSessionCamel
	}
	ev := event.Event{
		Agent:           "claude-code",
		AgentSessionID:  p.SessionID,
		ParentSessionID: parentSID,
		Worktree:        root,
		At:              time.Now().UnixMilli(),
		TranscriptPath:  p.TranscriptPath,
	}
	switch name {
	case "SessionStart":
		ev.Kind = event.SessionStart
	case "SubagentStart":
		if p.AgentID == "" {
			return nil, nil
		}
		ev.Kind = event.SessionStart
		ev.ParentSessionID = p.SessionID
		ev.AgentSessionID = p.SessionID + ":" + p.AgentID
		ev.SubagentID = p.AgentID
	case "SubagentStop":
		if p.AgentID == "" {
			return nil, nil
		}
		ev.Kind = event.SessionEnd
		ev.ParentSessionID = p.SessionID
		ev.AgentSessionID = p.SessionID + ":" + p.AgentID
		ev.SubagentID = p.AgentID
		// transcript_path is the main conversation's.
		ev.TranscriptPath = p.AgentTranscriptPath
		ev.Text = p.LastAssistantMessage
	case "UserPromptSubmit":
		ev.Kind = event.TurnStart
		ev.Prompt = p.Prompt
	case "PostToolUse", "PostToolUseFailure":
		// A failed edit changed nothing; a failed command may have.
		if !isCommand(p.ToolName) && (name == "PostToolUseFailure" || !isEdit(p.ToolName)) {
			return nil, nil
		}
		ev.Kind = event.ToolEdit
		ev.ToolName = p.ToolName
		ev.ToolUseID = p.ToolUseID
		ev.DurationMS = p.DurationMS
		ev.SubagentID = p.AgentID
		if p.ToolInput.FilePath != "" {
			ev.Paths = []string{p.ToolInput.FilePath}
		}
		if p.ToolInput.NotebookPath != "" {
			ev.Paths = []string{p.ToolInput.NotebookPath}
		}
		if filepath.IsAbs(p.CWD) {
			for i, path := range ev.Paths {
				if !filepath.IsAbs(path) {
					ev.Paths[i] = filepath.Join(p.CWD, path)
				}
			}
		}
	case "Stop", "StopFailure", "Interrupt":
		ev.Kind = event.TurnEnd
		ev.Interrupted = name != "Stop"
		ev.Text = p.LastAssistantMessage
	case "SessionEnd":
		ev.Kind = event.SessionEnd
	default:
		return nil, nil
	}
	return []event.Event{ev.Sanitized()}, nil
}

// isEdit reports a tool whose input names the file it writes.
func isEdit(tool string) bool {
	switch tool {
	case "Edit", "Write", "MultiEdit", "NotebookEdit":
		return true
	}
	return false
}

// isCommand reports a tool that can change files its input does not name.
func isCommand(tool string) bool {
	switch tool {
	case "Bash", "PowerShell", "REPL":
		return true
	}
	return strings.HasPrefix(tool, "mcp__")
}

// ParseEvents closes unfinished turns on failure or session shutdown and
// requests a final scan for changes not reported by a tool hook.
func ParseEvents(name string, body []byte, root string) ([]event.Event, error) {
	events, err := Parse(name, body, root)
	if err != nil {
		return nil, err
	}
	var result []event.Event
	for _, ev := range events {
		if ev.Kind == event.TurnEnd || ev.Kind == event.SessionEnd {
			end := ev
			end.Kind = event.TurnEnd
			// A subagent's session ends when it is done; the main one can
			// end during a turn that sent no Stop.
			end.Interrupted = ev.Interrupted || ev.Kind == event.SessionEnd && ev.SubagentID == ""
			scan := ev
			scan.Kind, scan.Text, scan.Paths = event.ToolEdit, "", nil
			result = append(result, scan)
			if ev.Kind == event.SessionEnd {
				result = append(result, end)
			}
		}
		result = append(result, ev)
	}
	return result, nil
}
