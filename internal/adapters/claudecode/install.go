package claudecode

import (
	"context"
	"fmt"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"time"

	"github.com/UseTrace-SI/trace-cli/internal/adapters/hookconfig"
)

// Events are the hooks Trace installs for every version of Claude Code.
var events = []string{"SessionStart", "UserPromptSubmit", "PostToolUse", "PostToolUseFailure",
	"SubagentStart", "SubagentStop", "Stop", "StopFailure", "SessionEnd"}

// matchers limit the tool hooks to tools that can change files.
var matchers = map[string]string{
	"PostToolUse":        "^(Edit|Write|MultiEdit|NotebookEdit|Bash|PowerShell|REPL|mcp__.*)$",
	"PostToolUseFailure": "^(Bash|PowerShell|REPL|mcp__.*)$",
}

// supersededMatchers were installed by earlier releases. Any other matcher on
// a Trace hook is the user's and is kept.
var supersededMatchers = []string{"", "Edit|Write|MultiEdit|NotebookEdit|Bash"}

func settingsPath(root string) string { return filepath.Join(root, ".claude", "settings.local.json") }

// Install merges into the original JSON object, including fields added by
// Claude or by other hook providers that Trace does not itself understand.
func Install(root string) error {
	return InstallInto(root, ".claude/settings.local.json")
}

// InstallInto merges Trace's hooks into the settings file relative to root.
func InstallInto(root, relative string) error {
	if err := hookconfig.InstallWithMatchers(root, "claude-code", relative, hookEvents(installedVersion()), matchers, supersededMatchers); err != nil {
		return fmt.Errorf("installing Claude hooks: %w", err)
	}
	return nil
}

// Uninstall removes only Trace commands from the current settings. Restoring
// an old backup could discard settings changed since a previous installation.
func Uninstall(root string) error {
	if err := hookconfig.Uninstall(root, "claude-code", ".claude/settings.local.json", true); err != nil {
		return fmt.Errorf("removing Claude hooks: %w", err)
	}
	return nil
}

// interruptVersion is the first release with the Interrupt hook. Earlier ones
// can reject a settings file that names an event they do not know.
var interruptVersion = [3]int{2, 1, 335}

func hookEvents(version string) []string {
	if v, ok := parseVersion(version); ok && !less(v, interruptVersion) {
		return append(events[:len(events):len(events)], "Interrupt")
	}
	return events
}

var versionPattern = regexp.MustCompile(`^v?(\d{1,6})\.(\d{1,6})\.(\d{1,6})(?:[\s+-]|$)`)

func parseVersion(text string) (v [3]int, ok bool) {
	match := versionPattern.FindStringSubmatch(text)
	if match == nil {
		return v, false
	}
	for i := range v {
		v[i], _ = strconv.Atoi(match[i+1])
	}
	return v, true
}

func less(a, b [3]int) bool {
	for i := range a {
		if a[i] != b[i] {
			return a[i] < b[i]
		}
	}
	return false
}

// installedVersion asks the claude command on PATH; "" when there is none.
var installedVersion = func() string {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "claude", "--version")
	cmd.WaitDelay = 250 * time.Millisecond
	output, err := cmd.Output()
	if err != nil {
		return ""
	}
	return string(output)
}
