package cursor

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/UseTrace-SI/trace-cli/internal/event"
	"github.com/UseTrace-SI/trace-cli/internal/textutil"
)

type usagePayload struct {
	InputTokens         int64   `json:"input_tokens"`
	PromptTokens        int64   `json:"prompt_tokens"`
	OutputTokens        int64   `json:"output_tokens"`
	CompletionTokens    int64   `json:"completion_tokens"`
	CacheReadTokens     int64   `json:"cache_read_input_tokens"`
	CachedTokens        int64   `json:"cached_tokens"`
	CacheCreationTokens int64   `json:"cache_creation_input_tokens"`
	ReasoningTokens     int64   `json:"reasoning_tokens"`
	CostUSD             float64 `json:"cost_usd"`
}

type payload struct {
	ConversationID       string        `json:"conversation_id"`
	GenerationID         string        `json:"generation_id"` // changes with every message of the user
	SessionID            string        `json:"session_id"`
	ParentSessionID      string        `json:"parent_session_id"`
	ParentConversationID string        `json:"parent_conversation_id"`
	HookEventName        string        `json:"hook_event_name"`
	Model                string        `json:"model"`
	Usage                *usagePayload `json:"usage"`
	Prompt               string        `json:"prompt"`
	Text                 string        `json:"text"`
	Summary              string        `json:"summary"`
	Status               string        `json:"status"`
	FilePath             string        `json:"file_path"`
	TranscriptPath       string        `json:"transcript_path"`
	// Duration is how long a shell command or MCP tool ran, and DurationMS how
	// long a subagent did, in milliseconds.
	Duration   float64 `json:"duration"`
	DurationMS float64 `json:"duration_ms"`
}

func applyUsage(ev *event.Event, model string, u *usagePayload) {
	if ev.Model == "" && model != "" {
		ev.Model = event.CleanModel(model)
	}
	if u == nil {
		return
	}
	if u.InputTokens > 0 {
		ev.TokensIn = u.InputTokens
	} else if u.PromptTokens > 0 {
		ev.TokensIn = u.PromptTokens
	}
	if u.OutputTokens > 0 {
		ev.TokensOut = u.OutputTokens
	} else if u.CompletionTokens > 0 {
		ev.TokensOut = u.CompletionTokens
	}
	if u.CacheReadTokens > 0 {
		ev.CacheReadTokens = u.CacheReadTokens
	} else if u.CachedTokens > 0 {
		ev.CacheReadTokens = u.CachedTokens
	}
	if u.CacheCreationTokens > 0 {
		ev.CacheWriteTokens = u.CacheCreationTokens
	}
	if u.ReasoningTokens > 0 {
		ev.ReasoningTokens = u.ReasoningTokens
	}
	if u.CostUSD > 0 {
		ev.CostUSD = u.CostUSD
	}
}

func Parse(name string, body []byte, root string) ([]event.Event, error) {
	var p payload
	if err := json.Unmarshal(body, &p); err != nil {
		return nil, fmt.Errorf("parsing Cursor hook: %w", err)
	}
	if p.HookEventName != "" && p.HookEventName != name {
		return nil, fmt.Errorf("cursor event name mismatch")
	}
	sid := p.ConversationID
	if sid == "" {
		sid = p.SessionID
	}
	if sid == "" {
		return nil, nil
	}
	parentSID := p.ParentConversationID
	if parentSID == "" {
		parentSID = p.ParentSessionID
	}
	ev := event.Event{Agent: "cursor", AgentSessionID: sid, ParentSessionID: parentSID, Worktree: root, At: time.Now().UnixMilli(), TranscriptPath: p.TranscriptPath, AgentTurnID: p.GenerationID}
	applyUsage(&ev, p.Model, p.Usage)
	switch name {
	case "sessionStart":
		ev.Kind = event.SessionStart
	case "beforeSubmitPrompt":
		ev.Kind = event.TurnStart
		ev.Prompt = p.Prompt
	case "afterFileEdit":
		ev.Kind = event.ToolEdit
		ev.ToolName = "Write"
		if p.FilePath != "" {
			ev.Paths = []string{p.FilePath}
		}
	case "afterShellExecution":
		ev.Kind = event.ToolEdit
		ev.ToolName = "Shell"
		ev.DurationMS = int64(p.Duration)
	case "afterMCPExecution":
		ev.Kind = event.ToolEdit
		ev.ToolName = "MCP"
		ev.DurationMS = int64(p.Duration)
	case "subagentStop":
		// Parallel subagents can operate on another branch or worktree, so
		// request a full scan at turn end instead of trusting their paths.
		ev.Kind = event.ToolEdit
		ev.ToolName = "Subagent"
		ev.DurationMS = int64(p.DurationMS)
		if p.Summary != "" {
			context := ev
			context.Kind, context.ContextType, context.ToolName = event.TurnContext, "output", ""
			context.Text = textutil.TruncateBytes(p.Summary, 64<<10)
			return []event.Event{ev.Sanitized(), context.Sanitized()}, nil
		}
	case "beforeReadFile":
		ev.Kind = event.FileRead
		if p.FilePath != "" {
			ev.Paths = []string{p.FilePath}
		}
	case "afterAgentThought", "afterAgentResponse":
		ev.Kind = event.TurnContext
		ev.Text = p.Text
		if len(ev.Text) > 64<<10 {
			ev.Text = textutil.TruncateBytes(ev.Text, 64<<10)
		}
		if name == "afterAgentThought" {
			ev.ContextType = "thinking"
		} else {
			ev.ContextType = "response"
		}
	case "stop":
		scan := ev
		scan.Kind = event.ToolEdit
		ev.Kind = event.TurnEnd
		ev.Interrupted = p.Status == "aborted" || p.Status == "error"
		return []event.Event{scan.Sanitized(), ev.Sanitized()}, nil
	case "sessionEnd":
		scan := ev
		scan.Kind = event.ToolEdit
		end := ev
		end.Kind = event.TurnEnd
		ev.Kind = event.SessionEnd
		return []event.Event{scan.Sanitized(), end.Sanitized(), ev.Sanitized()}, nil
	default:
		return nil, nil
	}
	return []event.Event{ev.Sanitized()}, nil
}
