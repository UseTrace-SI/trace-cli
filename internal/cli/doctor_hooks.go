package cli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/UseTrace-SI/trace-cli/internal/adapters"
	"github.com/UseTrace-SI/trace-cli/internal/adapters/claudecode"
	"github.com/UseTrace-SI/trace-cli/internal/adapters/codex"
	"github.com/UseTrace-SI/trace-cli/internal/adapters/hookcmd"
	"github.com/UseTrace-SI/trace-cli/internal/gitx"
)

// hookSource is one installed file whose hooks run the Trace executable.
type hookSource struct {
	path  string
	label string
	// repair names the installer that rewrites the file with the current
	// executable path; sources sharing one installer are repaired once.
	repair string
	fix    func() error
}

// hookProblem is an installed hook whose executable cannot keep running.
type hookProblem struct {
	Label      string `json:"file"`
	Executable string `json:"executable"`
	Reason     string `json:"reason"`
	repair     string
	fix        func() error
}

// gitHookNames are the Git hooks Trace merges a block into.
var gitHookNames = []string{"post-commit", "post-rewrite", "prepare-commit-msg"}

// installedHookSources lists the files with Trace hooks for root: project
// agent integrations, Git hooks and Claude Code's user settings.
func installedHookSources(root string) []hookSource {
	var sources []hookSource
	for _, agent := range adapters.All() {
		evidencer, ok := agent.(adapters.ProjectEvidencer)
		if !ok {
			continue
		}
		installer, ok := agent.(adapters.ProjectInstaller)
		if !ok {
			continue
		}
		for _, evidence := range evidencer.InstallEvidence() {
			path := filepath.Join(root, filepath.FromSlash(evidence.Path))
			b, err := os.ReadFile(path)
			if err != nil || !strings.Contains(string(b), evidence.Contains) {
				continue
			}
			sources = append(sources, hookSource{path: path, label: evidence.Path, repair: agent.Name() + " project hooks", fix: func() error {
				if checker, ok := agent.(adapters.ProjectChecker); ok {
					if err := checker.CheckProject(root); err != nil {
						return err
					}
				}
				return installer.InstallProject(root)
			}})
		}
	}
	for _, name := range gitHookNames {
		path, err := gitx.GitPath(root, "hooks/"+name)
		if err != nil {
			continue
		}
		b, err := os.ReadFile(path)
		if err != nil || !strings.Contains(string(b), "# trace "+name+" begin") {
			continue
		}
		sources = append(sources, hookSource{path: path, label: "git " + name + " hook", repair: "Git hooks", fix: func() error {
			err := gitx.InstallHook(root)
			var manual *gitx.ManualHookError
			if errors.As(err, &manual) {
				return fmt.Errorf("git runs hooks from inside the repository; update the Trace blocks by hand: %w", err)
			}
			return err
		}})
	}
	sources = append(sources, userAgentHookSources()...)
	return sources
}

// userAgentHookSources returns user-level agent hook configs installed via
// `trace setup` / `trace enable`, shared between `agent integration installed`
// and `hook executable` checks so `trace doctor` stays self-consistent.
func userAgentHookSources() []hookSource {
	var sources []hookSource
	home, err := os.UserHomeDir()
	if err != nil {
		return nil
	}
	claudePath := claudecode.UserSettingsPath(home)
	if claudecode.HasSettingsHooks(claudePath) {
		sources = append(sources, hookSource{path: claudePath, label: claudePath, repair: "claude-code user hooks", fix: func() error {
			global, ok := adapters.ForGlobal("claude-code")
			if !ok {
				return fmt.Errorf("claude-code has no user-level installer")
			}
			return global.SetupGlobal(home, false)
		}})
	}
	if codexHome, err := codex.ConfigHome(home); err == nil {
		codexPath := filepath.Join(codexHome, "hooks.json")
		if b, err := os.ReadFile(codexPath); err == nil && strings.Contains(string(b), " hook codex ") {
			sources = append(sources, hookSource{path: codexPath, label: codexPath, repair: "codex user hooks", fix: func() error {
				global, ok := adapters.ForGlobal("codex")
				if !ok {
					return fmt.Errorf("codex has no user-level installer")
				}
				return global.SetupGlobal(home, false)
			}})
		}
	}
	return sources
}

// checkHookExecutables reports installed hooks whose executable is missing,
// not executable, or inside a versioned package directory that an upgrade
// removes.
func checkHookExecutables(sources []hookSource) (checked int, problems []hookProblem) {
	for _, source := range sources {
		b, err := os.ReadFile(source.path)
		if err != nil {
			continue
		}
		checked++
		for _, exe := range hookcmd.References(b) {
			reason := ""
			switch err := hookcmd.CheckExecutable(exe); {
			case os.IsNotExist(err):
				reason = "missing"
			case err != nil:
				reason = "not executable"
			case hookcmd.IsVersioned(exe):
				reason = "in a versioned directory that the next upgrade removes"
			}
			if reason != "" {
				problems = append(problems, hookProblem{Label: source.label, Executable: exe, Reason: reason, repair: source.repair, fix: source.fix})
			}
		}
	}
	return checked, problems
}

// repairHooks reinstalls each integration with a problem once, which
// rewrites its hooks to the current executable's stable path.
func repairHooks(problems []hookProblem) (repaired []string, err error) {
	done := map[string]bool{}
	var errs []error
	for _, p := range problems {
		if done[p.repair] {
			continue
		}
		done[p.repair] = true
		if fixErr := p.fix(); fixErr != nil {
			errs = append(errs, fmt.Errorf("rewriting %s: %w", p.Label, fixErr))
			continue
		}
		repaired = append(repaired, p.repair)
	}
	sort.Strings(repaired)
	return repaired, errors.Join(errs...)
}

// hookExecutableDetail summarizes a hook executable check for doctor.
func hookExecutableDetail(checked int, problems []hookProblem) string {
	if len(problems) == 0 {
		if checked == 0 {
			return "no installed hooks found"
		}
		return fmt.Sprintf("%d hook files run an existing executable", checked)
	}
	var parts []string
	for i, p := range problems {
		if i == 3 {
			parts = append(parts, fmt.Sprintf("%d more", len(problems)-i))
			break
		}
		parts = append(parts, fmt.Sprintf("%s runs %s (%s)", p.Label, p.Executable, p.Reason))
	}
	return strings.Join(parts, "; ") + "; run: trace doctor --fix (rewrites them to " + hookcmd.Path() + ")"
}

// claudePluginCheck explains how Claude Code turns are recorded when the
// Trace Claude Code plugin is installed. It reports false only when the
// plugin is the sole Claude integration and nothing records turns.
func claudePluginCheck(root string) (present, ok bool, detail string) {
	home, err := os.UserHomeDir()
	if err != nil {
		return false, true, ""
	}
	plugins, err := claudecode.InstalledPlugins(claudecode.ConfigDir(home))
	if err != nil {
		return true, false, err.Error()
	}
	if len(plugins) == 0 {
		return false, true, ""
	}
	var ids []string
	pluginCaptures := false
	for _, p := range plugins {
		ids = append(ids, p.ID)
		pluginCaptures = pluginCaptures || p.CaptureHooks
	}
	var sources []string
	if claudecode.HasSettingsHooks(filepath.Join(root, ".claude", "settings.local.json")) {
		sources = append(sources, "project settings (.claude/settings.local.json)")
	}
	if claudecode.HasSettingsHooks(claudecode.UserSettingsPath(home)) {
		sources = append(sources, "user settings ("+claudecode.UserSettingsPath(home)+")")
	}
	if pluginCaptures {
		sources = append(sources, "plugin hooks")
	}
	installed := "plugin " + strings.Join(ids, ", ") + " installed"
	switch {
	case len(sources) == 0:
		return true, false, installed + "; it adds skills and commands but does not record turns. Run: trace init --agent claude-code (this repository) or trace setup --agent claude-code (all repositories)"
	case len(sources) > 1:
		return true, true, installed + "; turns are recorded by Trace hooks from " + strings.Join(sources, " and ") + "; repeated tool calls from more than one source are recorded once"
	default:
		return true, true, installed + " for skills and commands; turns are recorded by Trace hooks from " + sources[0]
	}
}

// claudePluginIDs returns the installed Trace Claude Code plugins, for the
// note `trace init --agent claude-code` prints.
func claudePluginIDs() []string {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil
	}
	plugins, err := claudecode.InstalledPlugins(claudecode.ConfigDir(home))
	if err != nil {
		return nil
	}
	var ids []string
	for _, p := range plugins {
		if len(ids) == 0 || ids[len(ids)-1] != p.ID {
			ids = append(ids, p.ID)
		}
	}
	return ids
}
