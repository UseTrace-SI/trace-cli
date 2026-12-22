package adapters

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"

	"github.com/UseTrace-SI/trace-cli/internal/adapters/codex"
	"github.com/UseTrace-SI/trace-cli/internal/adapters/codexhook"
	"github.com/UseTrace-SI/trace-cli/internal/event"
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
		Limits:      "In one repository Trace reads Codex's session file, which names tools but not files, so each turn's files come from a scan. User-level hooks report files. Sessions started with --ephemeral are not recorded.",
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
