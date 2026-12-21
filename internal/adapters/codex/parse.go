package codex

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/UseTrace-SI/trace-cli/internal/event"
	"github.com/UseTrace-SI/trace-cli/internal/repo"
)

type Parser struct {
	Root, SessionID string
	Active          bool
	// Model is the model named by the latest turn_context record; Codex
	// writes one before each turn.
	Model string

	turnTokensIn        int64
	turnTokensOut       int64
	turnCacheReadTokens int64
	turnReasoningTokens int64
}
type record struct {
	Timestamp string          `json:"timestamp"`
	Type      string          `json:"type"`
	Payload   json.RawMessage `json:"payload"`
}

func (p *Parser) Feed(line []byte) ([]event.Event, error) {
	var r record
	if err := json.Unmarshal(line, &r); err != nil {
		return nil, fmt.Errorf("parsing Codex rollout: %w", err)
	}
	at := time.Now().UnixMilli()
	if t, err := time.Parse(time.RFC3339Nano, r.Timestamp); err == nil {
		at = t.UnixMilli()
	}
	var x struct {
		Type            string `json:"type"`
		ID              string `json:"id"`
		SessionID       string `json:"session_id"`
		ParentSessionID string `json:"parent_session_id"`
		// Codex writes source as a plain string ("exec", "cli") for
		// top-level sessions and as an object {"subagent": ...} for
		// spawned threads. Keep both shapes so a string source never
		// rejects the whole rollout line.
		Source  json.RawMessage `json:"source"`
		CWD     string          `json:"cwd"`
		Role    string          `json:"role"`
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
		Summary []struct {
			Text string `json:"text"`
		} `json:"summary"`
		Name  string `json:"name"`
		Model string `json:"model"`
		Info  *struct {
			LastTokenUsage *struct {
				InputTokens           int64 `json:"input_tokens"`
				CachedInputTokens     int64 `json:"cached_input_tokens"`
				OutputTokens          int64 `json:"output_tokens"`
				ReasoningOutputTokens int64 `json:"reasoning_output_tokens"`
			} `json:"last_token_usage"`
		} `json:"info"`
	}
	if err := json.Unmarshal(r.Payload, &x); err != nil {
		return nil, fmt.Errorf("parsing Codex payload: %w", err)
	}
	if r.Type == "session_meta" {
		p.SessionID = x.SessionID
		if p.SessionID == "" {
			p.SessionID = x.ID
		}
		parentSID := x.ParentSessionID
		if parentSID == "" && len(x.Source) > 0 {
			var src struct {
				Subagent *struct {
					ThreadSpawn *struct {
						ParentThreadID string `json:"parent_thread_id"`
					} `json:"thread_spawn"`
				} `json:"subagent"`
			}
			if err := json.Unmarshal(x.Source, &src); err == nil && src.Subagent != nil && src.Subagent.ThreadSpawn != nil {
				parentSID = src.Subagent.ThreadSpawn.ParentThreadID
			}
		}
		p.Active = filepath.Clean(x.CWD) == filepath.Clean(p.Root)
		if !p.Active && filepath.IsAbs(x.CWD) {
			worktree, err := repo.FindWorktreeRoot(x.CWD)
			root, rootErr := filepath.EvalSymlinks(p.Root)
			p.Active = err == nil && rootErr == nil && worktree == root
		}
		if p.Active {
			return []event.Event{{Kind: event.SessionStart, Agent: "codex", AgentSessionID: p.SessionID, ParentSessionID: parentSID, Worktree: p.Root, At: at}}, nil
		}
		return nil, nil
	}
	if !p.Active || p.SessionID == "" {
		return nil, nil
	}
	if r.Type == "turn_context" {
		if model := event.CleanModel(x.Model); model != "" {
			p.Model = model
		}
		return nil, nil
	}
	ev := event.Event{Agent: "codex", AgentSessionID: p.SessionID, Worktree: p.Root, At: at}
	switch {
	case r.Type == "event_msg" && x.Type == "token_count" && x.Info != nil && x.Info.LastTokenUsage != nil:
		u := x.Info.LastTokenUsage
		cached := max(0, u.CachedInputTokens)
		uncached := max(0, u.InputTokens-cached)
		p.turnTokensIn += uncached
		p.turnCacheReadTokens += cached
		p.turnTokensOut += max(0, u.OutputTokens)
		p.turnReasoningTokens += max(0, u.ReasoningOutputTokens)
		return nil, nil
	case r.Type == "response_item" && x.Type == "message" && x.Role == "user":
		ev.Kind = event.TurnStart
		p.turnTokensIn, p.turnTokensOut, p.turnCacheReadTokens, p.turnReasoningTokens = 0, 0, 0, 0
		var parts []string
		for _, c := range x.Content {
			if c.Type == "input_text" {
				parts = append(parts, c.Text)
			}
		}
		ev.Prompt = strings.Join(parts, "\n")
		if bootstrapContext(ev.Prompt) {
			return nil, nil
		}
	case r.Type == "response_item" && (x.Type == "function_call" || x.Type == "custom_tool_call"):
		ev.Kind = event.ToolEdit
		ev.ToolName = x.Name
	case r.Type == "response_item" && x.Type == "message" && x.Role == "assistant":
		ev.Kind = event.TurnContext
		ev.ContextType = "response"
		var parts []string
		for _, c := range x.Content {
			if c.Type == "output_text" {
				parts = append(parts, c.Text)
			}
		}
		ev.Text = strings.Join(parts, "\n")
		if ev.Text == "" {
			return nil, nil
		}
	case r.Type == "response_item" && x.Type == "reasoning":
		ev.Kind = event.TurnContext
		ev.ContextType = "thinking"
		var parts []string
		for _, item := range x.Summary {
			parts = append(parts, item.Text)
		}
		ev.Text = strings.Join(parts, "\n")
		if ev.Text == "" {
			return nil, nil
		}
	case r.Type == "event_msg" && (x.Type == "task_complete" || x.Type == "turn_aborted"):
		ev.Kind = event.TurnEnd
		ev.Model = p.Model
		ev.TokensIn = p.turnTokensIn
		ev.TokensOut = p.turnTokensOut
		ev.CacheReadTokens = p.turnCacheReadTokens
		ev.ReasoningTokens = p.turnReasoningTokens
		p.turnTokensIn, p.turnTokensOut, p.turnCacheReadTokens, p.turnReasoningTokens = 0, 0, 0, 0
	default:
		return nil, nil
	}
	return []event.Event{ev.Sanitized()}, nil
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
