package adapters

import (
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"slices"

	"github.com/UseTrace-SI/trace-cli/internal/adapters/transcriptio"

	"github.com/UseTrace-SI/trace-cli/internal/adapters/codex"
	"github.com/UseTrace-SI/trace-cli/internal/adapters/codexhook"
	"github.com/UseTrace-SI/trace-cli/internal/event"
	"github.com/UseTrace-SI/trace-cli/internal/manifest"
	"github.com/UseTrace-SI/trace-cli/internal/repo"
)

// codexAdapter receives Codex hooks; per repository, the daemon reads
// Codex rollouts when the codex.enabled marker exists.
type codexAdapter struct {
	Hooks
	Global
}

func (codexAdapter) Name() string { return "codex" }

func (codexAdapter) Capabilities() Capabilities {
	return Capabilities{
		DisplayName: "Codex",
		Type:        Native,
		Prompt:      Yes,
		Tools:       Partial,
		Reads:       Partial,
		Response:    Yes,
		Subagents:   Yes,
		Usage:       Yes,
		Snapshots:   Yes,
		Limits:      "Codex names the files of its patches, but not those its shell commands write: these are credited by the time the command ran. Sessions started with --ephemeral are not recorded.",
	}
}

// HookResponse: Codex waits for a JSON reply to Stop.
func (codexAdapter) HookResponse(hookEvent string) (string, bool) {
	if hookEvent == "Stop" {
		return "{}", true
	}
	return "", false
}

func (codexAdapter) ResolveHookRoot(c *HookCall) (string, error) {
	_, root, err := payloadCWD(c)
	return root, err
}

func (codexAdapter) DecodeHook(c *HookCall, body []byte, root string) ([]event.Event, error) {
	return codexhook.Parse(c.Event, body, root)
}

func (codexAdapter) EnableMarker() Marker {
	return Marker{File: "codex.enabled", Label: "Codex", RemovedByUninstall: true}
}

// TranscriptStart: the turn's part of the session file is what was written
// after the turn started.
func (codexAdapter) TranscriptStart(path string, from, at int64) (string, int64) {
	return "", transcriptio.OffsetAt(path, from, at)
}

func (codexAdapter) ReadTranscript(path string, offset, until int64, root string) (TranscriptTurn, int64) {
	turn, next, _ := codexAdapter{}.ReadTranscriptCursor(path, offset, until, "", root)
	return turn, next
}

// ReadTranscriptCursor: hooks report neither the time a command took nor the
// tokens used. The session file has both, and it says where each turn ends.
func (codexAdapter) ReadTranscriptCursor(path string, offset, _ int64, state, root string) (TranscriptTurn, int64, string) {
	recorded, next, state, err := codex.ReadTurn(path, offset, state, root)
	if err != nil || len(recorded.Events) == 0 {
		return TranscriptTurn{}, next, state
	}
	turn := TranscriptTurn{Reasoning: codex.Notes(recorded.Events), Running: recorded.Running}
	type tool struct {
		Name string `json:"name"`
		Path string `json:"path,omitempty"`
	}
	var tools []tool
	var read []string
	for _, ev := range recorded.Events {
		var paths []string
		for _, path := range ev.Paths {
			if rel, err := repo.RelativePath(root, path); err == nil && !manifest.Excluded(rel) {
				paths = append(paths, rel)
			}
		}
		switch ev.Kind {
		case event.TurnStart:
			if turn.Prompt == "" {
				turn.Prompt, turn.PromptAt = ev.Prompt, ev.At
			} else {
				turn.Prompt += "\n\n" + ev.Prompt
			}
		case event.ToolEdit:
			call := ToolCall{From: ev.At - ev.DurationMS, To: ev.At}
			if len(ev.Paths) == 0 {
				turn.HasCommand = true
				turn.Calls = append(turn.Calls, call)
				tools = append(tools, tool{Name: ev.ToolName})
			}
			for _, path := range paths {
				call.Path = path
				turn.Calls = append(turn.Calls, call)
				tools = append(tools, tool{ev.ToolName, path})
				turn.WrittenPaths = append(turn.WrittenPaths, path)
			}
		case event.FileRead:
			read = append(read, paths...)
		case event.TurnEnd:
			turn.Model, turn.AllCalls = ev.Model, ev.AllCalls
			turn.TokensIn, turn.TokensOut = ev.TokensIn, ev.TokensOut
			turn.CacheReadTokens, turn.CacheWriteTokens, turn.ReasoningTokens = ev.CacheReadTokens, ev.CacheWriteTokens, ev.ReasoningTokens
			turn.Finished, turn.LastAt = recorded.Over && !ev.Interrupted, ev.At
		}
	}
	slices.Sort(turn.WrittenPaths)
	turn.WrittenPaths = slices.Compact(turn.WrittenPaths)
	slices.Sort(read)
	turn.ToolCalls, turn.FilesRead = encodeList(tools), encodeList(slices.Compact(read))
	return turn, next, state
}

func encodeList[T any](list []T) string {
	if len(list) == 0 {
		return ""
	}
	b, _ := json.Marshal(list) // strings always encode
	return string(b)
}

// ResponseInReasoning: the Stop hook sends the response as an event.
func (codexAdapter) ResponseInReasoning() bool { return false }

// StartSessionReader tails the rollouts in the Codex home's sessions
// directory.
func (codexAdapter) StartSessionReader(ctx context.Context, root string, logger *slog.Logger, process func(event.Event) error) <-chan struct{} {
	done := make(chan struct{})
	home, err := os.UserHomeDir()
	if err != nil {
		close(done)
		return done
	}
	config, err := codex.ConfigHome(home)
	if err != nil {
		logger.Error("resolving Codex home", "error", err)
		close(done)
		return done
	}
	go func() {
		defer close(done)
		if err := codex.RunWithLogger(ctx, root, filepath.Join(config, "sessions"), logger, process); err != nil {
			logger.Error("Codex adapter stopped", "error", err)
		}
	}()
	return done
}

// HooksSupersedeSessions: the rollout reader is the fallback for hooks the
// user has not trusted; Codex lets users trust hooks individually, so the
// fallback applies per event kind.
func (codexAdapter) HooksSupersedeSessions() bool { return true }

func (codexAdapter) Integration() Integration {
	return Integration{Kind: "CLI/Desktop", Commands: []string{"codex"}, Profiles: []string{".codex"}, Apps: []string{"Codex.app"}}
}

func (codexAdapter) SetupNeedsStateDir() bool { return true }

func (codexAdapter) SetupGlobal(home string, remove bool) error {
	if remove {
		return codexhook.Uninstall(home)
	}
	return codexhook.Install(home)
}

func (codexAdapter) SetupJSONNotice(_ string, remove bool) (string, map[string]any) {
	if remove {
		return "", nil
	}
	return "Review and trust the Codex hooks with /hooks; ensure hooks are enabled.", nil
}

func (codexAdapter) SetupHeadline() (string, bool) { return "", true }

func (codexAdapter) SetupNotice(string) string {
	return "In Codex, review and trust the new hooks with /hooks."
}

func (codexAdapter) LaunchCommand(context string) (string, []string) {
	return "codex", []string{context}
}

func (codexAdapter) ReviewCommand() (string, []string) {
	return "codex", []string{"exec", "--sandbox", "read-only", "--ephemeral", "--color", "never", "-"}
}

// SessionContext: Codex adds a SessionStart hook's additionalContext to the
// session as developer context.
func (codexAdapter) SessionContext(c *HookCall, text string) (string, bool) {
	if c.Event != "SessionStart" {
		return "", false
	}
	return sessionStartContext(text)
}
