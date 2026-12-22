package event

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/UseTrace-SI/trace-cli/internal/manifest"
	"github.com/UseTrace-SI/trace-cli/internal/redact"
)

type Kind string

const (
	SessionStart Kind = "session_start"
	TurnStart    Kind = "turn_start"
	ToolEdit     Kind = "tool_edit"
	FileRead     Kind = "file_read"
	TurnContext  Kind = "turn_context"
	TurnEnd      Kind = "turn_end"
	SessionEnd   Kind = "session_end"
	GitCommit    Kind = "git_commit"
	GitRewrite   Kind = "git_rewrite"
)

// Rewrite is one "old new" pair reported by Git's post-rewrite hook.
type Rewrite struct {
	Old string `json:"old"`
	New string `json:"new"`
}

type LineRange struct {
	Start int `json:"start"`
	End   int `json:"end"`
}
type Event struct {
	Kind            Kind   `json:"kind"`
	Agent           string `json:"agent"`
	AgentSessionID  string `json:"agent_session_id,omitempty"`
	ParentSessionID string `json:"parent_session_id,omitempty"`
	SubagentID      string `json:"subagent_id,omitempty"`
	Traceparent     string `json:"traceparent,omitempty"`
	Worktree        string `json:"worktree"`
	At              int64  `json:"at"`
	Prompt          string `json:"prompt,omitempty"`
	InitialTurnOnly bool   `json:"initial_turn_only,omitempty"`
	// AgentTurnID is the agent's own ID of the turn. Two prompts with the same
	// one belong to one turn: the second was sent while the agent worked.
	AgentTurnID string `json:"agent_turn_id,omitempty"`
	ToolName    string `json:"tool_name,omitempty"`
	// DurationMS is how long the tool call that ended at At took, when the
	// agent reports it.
	DurationMS  int64      `json:"duration_ms,omitempty"`
	ContextType string     `json:"context_type,omitempty"`
	Text        string     `json:"text,omitempty"`
	Paths       []string   `json:"paths,omitempty"`
	Lines       *LineRange `json:"lines,omitempty"`
	// Interrupted marks a TurnEnd the agent did not reach by finishing: the
	// user cancelled the turn, it failed, or the session ended first.
	Interrupted bool `json:"interrupted,omitempty"`
	// AllCalls marks a TurnEnd whose agent has reported every tool call of the
	// turn that could change files, with the time it took.
	AllCalls       bool   `json:"all_calls,omitempty"`
	TranscriptPath string `json:"transcript_path,omitempty"`
	// Model is the model the agent reported for the turn, when it reports
	// one. It is never inferred.
	Model string `json:"model,omitempty"`
	// Normalized token usage and optional provider-reported cost for TurnEnd.
	TokensIn         int64   `json:"tokens_in,omitempty"`
	TokensOut        int64   `json:"tokens_out,omitempty"`
	CacheReadTokens  int64   `json:"cache_read_tokens,omitempty"`
	CacheWriteTokens int64   `json:"cache_write_tokens,omitempty"`
	ReasoningTokens  int64   `json:"reasoning_tokens,omitempty"`
	CostUSD          float64 `json:"cost_usd,omitempty"`
	GitSHA           string  `json:"git_sha,omitempty"`
	// GitPrevious and GitAction come from the reflog entry for GitSHA (for
	// example "commit (amend)" or "rebase (pick)"); GitSources names the
	// commits a sequencer was copying. For git_rewrite, GitAction is the
	// rewrite type ("amend" or "rebase") and GitRewrites its pairs.
	GitPrevious string          `json:"git_previous,omitempty"`
	GitAction   string          `json:"git_action,omitempty"`
	GitSources  []string        `json:"git_sources,omitempty"`
	GitRewrites []Rewrite       `json:"git_rewrites,omitempty"`
	Raw         json.RawMessage `json:"raw,omitempty"`

	// ToolUseID is the agent's identifier of one tool call. The daemon uses
	// it only to drop a repeated delivery of the same call, for example when
	// both project and user-level hooks report it; it is not stored.
	ToolUseID string `json:"tool_use_id,omitempty"`
}

// gitActions are the reflog actions and rewrite types Trace understands.
var gitActions = map[string]bool{
	"commit": true, "commit (amend)": true, "commit (merge)": true, "commit (initial)": true,
	"cherry-pick": true, "amend": true, "rebase": true,
	"rebase (pick)": true, "rebase (reword)": true, "rebase (edit)": true, "rebase (squash)": true, "rebase (fixup)": true,
	"rebase -i (pick)": true, "rebase -i (reword)": true, "rebase -i (edit)": true, "rebase -i (squash)": true, "rebase -i (fixup)": true,
}

// ValidSHA reports whether s is a full SHA-1 or SHA-256 object name.
func ValidSHA(s string) bool {
	if len(s) != 40 && len(s) != 64 {
		return false
	}
	for _, c := range s {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

func (e Event) Sanitized() Event {
	r := redact.Redactor{}
	if r.Text(e.AgentSessionID) != e.AgentSessionID {
		sum := sha256.Sum256([]byte(e.AgentSessionID))
		e.AgentSessionID = fmt.Sprintf("redacted-session-%x", sum)
	}
	if e.ParentSessionID != "" && r.Text(e.ParentSessionID) != e.ParentSessionID {
		sum := sha256.Sum256([]byte(e.ParentSessionID))
		e.ParentSessionID = fmt.Sprintf("redacted-session-%x", sum)
	}
	if e.SubagentID != "" && r.Text(e.SubagentID) != e.SubagentID {
		e.SubagentID = ""
	}
	if _, _, ok := ParseTraceparent(e.Traceparent); !ok {
		e.Traceparent = ""
	}
	e.Agent = r.Text(e.Agent)
	e.Worktree = r.Text(e.Worktree)
	e.ContextType = r.Text(e.ContextType)
	e.GitSHA = r.Text(e.GitSHA)
	if !ValidSHA(e.GitPrevious) {
		e.GitPrevious = ""
	}
	if !gitActions[e.GitAction] {
		e.GitAction = ""
	}
	sources := e.GitSources[:0:0]
	for _, sha := range e.GitSources {
		if ValidSHA(sha) {
			sources = append(sources, sha)
		}
	}
	e.GitSources = sources
	rewrites := e.GitRewrites[:0:0]
	for _, rewrite := range e.GitRewrites {
		if ValidSHA(rewrite.Old) && ValidSHA(rewrite.New) {
			rewrites = append(rewrites, rewrite)
		}
	}
	e.GitRewrites = rewrites
	e.Prompt = r.Text(e.Prompt)
	e.ToolName = r.Text(e.ToolName)
	if r.Text(e.ToolUseID) != e.ToolUseID {
		e.ToolUseID = ""
	}
	if r.Text(e.AgentTurnID) != e.AgentTurnID {
		e.AgentTurnID = ""
	}
	e.Text = r.Text(e.Text)
	e.Model = CleanModel(e.Model)
	if e.TokensIn < 0 {
		e.TokensIn = 0
	}
	if e.TokensOut < 0 {
		e.TokensOut = 0
	}
	if e.CacheReadTokens < 0 {
		e.CacheReadTokens = 0
	}
	if e.CacheWriteTokens < 0 {
		e.CacheWriteTokens = 0
	}
	if e.ReasoningTokens < 0 {
		e.ReasoningTokens = 0
	}
	if e.CostUSD < 0 {
		e.CostUSD = 0
	}
	e.Raw = nil
	paths := make([]string, 0, len(e.Paths))
	for _, path := range e.Paths {
		if !manifest.SecretPath(path) && r.Text(path) == path {
			paths = append(paths, path)
		}
	}
	e.Paths = paths
	if manifest.SecretPath(e.TranscriptPath) || r.Text(e.TranscriptPath) != e.TranscriptPath {
		e.TranscriptPath = ""
	}
	if e.At == 0 {
		e.At = time.Now().UnixMilli()
	}
	return e
}

// MaxModelLen bounds a recorded model name.
const MaxModelLen = 100

// CleanModel returns model when it looks like a model identifier, such as
// "claude-opus-5-5", "gpt-5.2-codex" or "openrouter/qwen/qwen3:8b", and ""
// otherwise. Agents' placeholder names in angle brackets are rejected, and a
// name the redactor would change is dropped rather than stored.
func CleanModel(model string) string {
	model = strings.TrimSpace(model)
	if model == "" || len(model) > MaxModelLen {
		return ""
	}
	for _, c := range model {
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9':
		case strings.ContainsRune("._:/@+-", c):
		default:
			return ""
		}
	}
	if (redact.Redactor{}).Text(model) != model {
		return ""
	}
	return model
}

// ParseTraceparent validates a W3C Trace Context traceparent header
// ("00-<32-hex-trace-id>-<16-hex-parent-id>-<2-hex-flags>") and returns its
// normalized lowercase trace ID and parent span ID.
func ParseTraceparent(s string) (traceID, parentSpanID string, ok bool) {
	s = strings.TrimSpace(strings.ToLower(s))
	parts := strings.Split(s, "-")
	if len(parts) != 4 {
		return "", "", false
	}
	ver, tid, pid, flags := parts[0], parts[1], parts[2], parts[3]
	if len(ver) != 2 || ver == "ff" || len(tid) != 32 || len(pid) != 16 || len(flags) != 2 {
		return "", "", false
	}
	if !isLowerHex(ver) || !isLowerHex(tid) || !isLowerHex(pid) || !isLowerHex(flags) {
		return "", "", false
	}
	if isAllZero(tid) || isAllZero(pid) {
		return "", "", false
	}
	return tid, pid, true
}

func isLowerHex(s string) bool {
	for _, c := range s {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return len(s) > 0
}

func isAllZero(s string) bool {
	for _, c := range s {
		if c != '0' {
			return false
		}
	}
	return true
}
