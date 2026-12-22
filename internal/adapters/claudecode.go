package adapters

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"github.com/UseTrace-SI/trace-cli/internal/adapters/transcriptio"

	"github.com/UseTrace-SI/trace-cli/internal/adapters/claudecode"
	"github.com/UseTrace-SI/trace-cli/internal/adapters/copilot"
	"github.com/UseTrace-SI/trace-cli/internal/adapters/hookconfig"
	"github.com/UseTrace-SI/trace-cli/internal/event"
	"github.com/UseTrace-SI/trace-cli/internal/userstate"
)

type claudeCode struct {
	Hooks
	Global
}

func (claudeCode) Name() string { return "claude-code" }

func (claudeCode) Capabilities() Capabilities {
	return Capabilities{
		DisplayName: "Claude Code",
		Type:        Native,
		Prompt:      Yes,
		Tools:       Yes,
		Reads:       Yes,
		Response:    Yes,
		Subagents:   Partial,
		Usage:       Yes,
		Snapshots:   Yes,
		Limits:      "Files that shell commands write are credited by the time the command ran. Edits made by subagents are credited to the parent's turn.",
	}
}

func (claudeCode) ResolveHookRoot(c *HookCall) (string, error) {
	_, root, err := payloadCWD(c)
	return root, err
}

// DecodeHook: Copilot CLI also runs a repository's .claude/settings*.json
// hooks. Its payloads (see copilot.IsClaudeHookPayload) are recorded as
// Copilot sessions; every Claude Code payload is parsed as before.
func (claudeCode) DecodeHook(c *HookCall, body []byte, root string) ([]event.Event, error) {
	if copilot.IsClaudeHookPayload(body) {
		return copilot.ParseClaudeHook(c.Event, body, root)
	}
	return claudecode.ParseEvents(c.Event, body, root)
}

// SkipHook drops a Copilot call through the Claude Code hooks when Copilot
// is disabled or Trace's own Copilot hook (project or user level) records
// the same event, so a session is never recorded twice.
func (claudeCode) SkipHook(c *HookCall, root string) bool {
	body, err := c.Body()
	if err != nil || !copilot.IsClaudeHookPayload(body) {
		return false
	}
	name, ok := copilot.ClaudeHookEvent(c.Event)
	if !ok || userstate.DisabledFor("copilot") || copilot.HasProjectHook(root, name) {
		return true
	}
	home, err := os.UserHomeDir()
	return err == nil && copilot.HasGlobalHook(home, name)
}

func (claudeCode) InvalidPayloadMessage() string { return "trace hook: invalid Claude payload" }

func (claudeCode) InstallProject(root string) error { return claudecode.Install(root) }
func (claudeCode) RemoveProject(root string) error  { return claudecode.Uninstall(root) }

func (claudeCode) Integration() Integration {
	return Integration{Kind: "CLI", Commands: []string{"claude"}, Profiles: []string{".claude"}}
}

func (claudeCode) SetupNeedsStateDir() bool { return true }

// SetupGlobal honors an absolute CLAUDE_CONFIG_DIR.
func (a claudeCode) SetupGlobal(home string, remove bool) error {
	root, relative := home, ".claude/settings.json"
	if config := os.Getenv("CLAUDE_CONFIG_DIR"); config != "" {
		if !filepath.IsAbs(config) {
			return fmt.Errorf("CLAUDE_CONFIG_DIR must be absolute")
		}
		root, relative = config, "settings.json"
	}
	if remove {
		return hookconfig.Uninstall(root, a.Name(), relative, true)
	}
	return claudecode.InstallInto(root, relative)
}

func (claudeCode) LaunchCommand(context string) (string, []string) {
	return "claude", []string{context}
}

func (claudeCode) ReviewCommand() (string, []string) {
	return "claude", []string{"--print", "--output-format", "text", "--tools", "", "--strict-mcp-config", "--no-session-persistence"}
}

// TranscriptStart: the turn's part of the transcript is what was written after
// the turn started.
func (claudeCode) TranscriptStart(path string, from, at int64) (string, int64) {
	return "", transcriptio.OffsetAt(path, from, at)
}

func (claudeCode) ReadTranscript(path string, offset, until int64, root string) (TranscriptTurn, int64) {
	turn, next, _ := (claudeCode{}).ReadTranscriptCursor(path, offset, until, "", root)
	return turn, next
}

func (claudeCode) ReadTranscriptCursor(path string, offset, until int64, lastEntryID, root string) (TranscriptTurn, int64, string) {
	context, next, entryID, err := claudecode.ReadTranscriptCursor(path, offset, until, lastEntryID, root)
	if err != nil {
		return TranscriptTurn{}, offset, lastEntryID
	}
	turn := TranscriptTurn{
		Prompt:           context.Prompt,
		PromptAt:         context.PromptAt,
		Reasoning:        context.Reasoning,
		ToolCalls:        context.ToolCalls,
		FilesRead:        context.FilesRead,
		TokensIn:         context.TokensIn,
		TokensOut:        context.TokensOut,
		CacheReadTokens:  context.CacheReadTokens,
		CacheWriteTokens: context.CacheWriteTokens,
		Model:            context.Model,
		Finished:         context.Finished,
		Running:          context.Running,
		LastAt:           context.LastAt,
	}
	for _, call := range context.Calls {
		turn.Calls = append(turn.Calls, ToolCall(call))
		if call.Path == "" {
			turn.HasCommand = true
		} else if !slices.Contains(turn.WrittenPaths, call.Path) {
			turn.WrittenPaths = append(turn.WrittenPaths, call.Path)
		}
	}
	return turn, next, entryID
}

// ReportsEveryChange: hooks report edits, commands and MCP tools, also failed
// ones, and the transcript shows any that a hook missed.
func (claudeCode) ReportsEveryChange() bool { return true }

// ResponseInReasoning: the Stop hook carries the final assistant message.
func (claudeCode) ResponseInReasoning() bool { return true }

func (claudeCode) InstallEvidence() []InstallEvidence {
	return []InstallEvidence{{Path: ".claude/settings.local.json", Contains: " hook claude-code Stop"}}
}

// SessionContext hands text to a starting Claude Code session as
// additional context. A Copilot call through the Claude Code hooks gets
// nothing: its hook output format differs.
func (claudeCode) SessionContext(c *HookCall, text string) (string, bool) {
	if c.Event != "SessionStart" {
		return "", false
	}
	if body, err := c.Body(); err != nil || copilot.IsClaudeHookPayload(body) {
		return "", false
	}
	return sessionStartContext(text)
}
