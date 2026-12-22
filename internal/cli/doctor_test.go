package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/UseTrace-SI/trace-cli/internal/adapters"
	"github.com/UseTrace-SI/trace-cli/internal/adapters/claudecode"
	"github.com/UseTrace-SI/trace-cli/internal/adapters/hookcmd"
	"github.com/UseTrace-SI/trace-cli/internal/gitx"
	"github.com/UseTrace-SI/trace-cli/internal/testpath"
)

func doctorChecks(t *testing.T, root string, args ...string) map[string]struct {
	OK     bool
	Detail string
} {
	t.Helper()
	jsonOutput := true
	cmd := doctorCommand(&root, &jsonOutput)
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetArgs(args)
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	var report struct {
		Checks []struct {
			Name   string
			OK     bool
			Detail string
		}
	}
	if err := json.Unmarshal(out.Bytes(), &report); err != nil {
		t.Fatalf("%v: %s", err, out.String())
	}
	checks := map[string]struct {
		OK     bool
		Detail string
	}{}
	for _, c := range report.Checks {
		checks[c.Name] = struct {
			OK     bool
			Detail string
		}{c.OK, c.Detail}
	}
	return checks
}

func TestDoctorWarnsAboutStoreSizeAndDroppedEvents(t *testing.T) {
	t.Setenv("TRACE_HOME", t.TempDir())
	t.Setenv("TRACE_MAX_STORE_BYTES", "")
	root := competitiveRepo(t)
	checks := doctorChecks(t, root)
	if c := checks[".trace size"]; !c.OK {
		t.Fatalf("small store flagged: %+v", c)
	}
	if c := checks["event spool"]; !c.OK {
		t.Fatalf("empty spool flagged: %+v", c)
	}
	t.Setenv("TRACE_MAX_STORE_BYTES", "1")
	if c := doctorChecks(t, root)[".trace size"]; c.OK || !strings.Contains(c.Detail, "trace gc") {
		t.Fatalf("oversized store not flagged: %+v", c)
	}
	t.Setenv("TRACE_MAX_STORE_BYTES", "")
	if err := os.WriteFile(filepath.Join(root, ".trace", "spool-dropped"), []byte("xxx"), 0600); err != nil {
		t.Fatal(err)
	}
	if c := doctorChecks(t, root)["event spool"]; c.OK || !strings.Contains(c.Detail, "3 hook events dropped") {
		t.Fatalf("dropped events not reported: %+v", c)
	}
	old := time.Now().Add(-2 * spoolDropWarnWindow)
	if err := os.Chtimes(filepath.Join(root, ".trace", "spool-dropped"), old, old); err != nil {
		t.Fatal(err)
	}
	if c := doctorChecks(t, root)["event spool"]; !c.OK {
		t.Fatalf("drops from long ago still flagged: %+v", c)
	}
}

func TestDoctorChecksRedactionKey(t *testing.T) {
	home := t.TempDir()
	t.Setenv("TRACE_HOME", home)
	root := competitiveRepo(t)
	if c := doctorChecks(t, root)["redaction key"]; c.OK || !strings.Contains(c.Detail, "missing") {
		t.Fatalf("missing key not flagged: %+v", c)
	}
	if err := os.WriteFile(filepath.Join(home, "redaction.key"), []byte(strings.Repeat("ab", 32)+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if c := doctorChecks(t, root)["redaction key"]; !c.OK {
		t.Fatalf("usable key flagged: %+v", c)
	}
	if runtime.GOOS == "windows" {
		return // access control is not checked there
	}
	if err := os.Chmod(filepath.Join(home, "redaction.key"), 0644); err != nil {
		t.Fatal(err)
	}
	if c := doctorChecks(t, root)["redaction key"]; c.OK || !strings.Contains(c.Detail, "0600") {
		t.Fatalf("readable key not flagged: %+v", c)
	}
}

// isolateUserConfig keeps doctor away from the real user's agent settings.
func isolateUserConfig(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	testpath.SetHome(t, home)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv("CODEX_HOME", "")
	t.Setenv("TRACE_HOME", filepath.Join(home, ".trace"))
	return home
}

// A package upgrade that deletes the executable hooks name stops capture
// silently; doctor must flag it and --fix must rewrite the hooks.
func TestDoctorHookExecutableMissingAndFix(t *testing.T) {
	isolateUserConfig(t)
	root := competitiveRepo(t)
	if err := claudecode.Install(root); err != nil {
		t.Fatal(err)
	}
	settings := filepath.Join(root, ".claude", "settings.local.json")
	if c := doctorChecks(t, root)["hook executable"]; !c.OK {
		t.Fatalf("fresh hooks flagged: %+v", c)
	}
	gone := filepath.Join(t.TempDir(), "deleted", "trace")
	b, err := os.ReadFile(settings)
	if err != nil {
		t.Fatal(err)
	}
	current := hookcmd.TracePath()
	goneCommand := gone
	if runtime.GOOS == "windows" {
		goneCommand = `"` + gone + `"`
	}
	stale := strings.ReplaceAll(string(b), inJSON(current)+" hook", inJSON(goneCommand)+" hook")
	if stale == string(b) {
		t.Fatalf("hook command does not use %q: %s", current, b)
	}
	if err := os.WriteFile(settings, []byte(stale), 0600); err != nil {
		t.Fatal(err)
	}
	c := doctorChecks(t, root)["hook executable"]
	if c.OK || !strings.Contains(c.Detail, gone) || !strings.Contains(c.Detail, "missing") || !strings.Contains(c.Detail, "trace doctor --fix") {
		t.Fatalf("deleted hook executable not flagged: %+v", c)
	}
	if c := doctorChecks(t, root, "--fix")["hook executable"]; !c.OK {
		t.Fatalf("--fix did not repair: %+v", c)
	}
	b, err = os.ReadFile(settings)
	if err != nil || strings.Contains(string(b), inJSON(gone)) || !strings.Contains(string(b), inJSON(current)+" hook claude-code Stop") {
		t.Fatalf("settings after --fix: %s %v", b, err)
	}
}

func TestDoctorFlagsVersionedGitHook(t *testing.T) {
	isolateUserConfig(t)
	root := competitiveRepo(t)
	if err := gitx.InstallHook(root); err != nil {
		t.Fatal(err)
	}
	hook, err := gitx.GitPath(root, "hooks/post-commit")
	if err != nil {
		t.Fatal(err)
	}
	// An existing executable inside a Homebrew keg still works today but
	// disappears with the next brew upgrade.
	keg := filepath.Join(t.TempDir(), "Cellar", "trace", "1.0.0", "bin", "trace")
	if err := os.MkdirAll(filepath.Dir(keg), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keg, []byte("#!/bin/sh\n"), 0755); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(hook)
	if err != nil {
		t.Fatal(err)
	}
	stale := strings.ReplaceAll(string(b), hookcmd.TracePath()+" hook git", keg+" hook git")
	if err := os.WriteFile(hook, []byte(stale), 0755); err != nil {
		t.Fatal(err)
	}
	c := doctorChecks(t, root)["hook executable"]
	if c.OK || !strings.Contains(c.Detail, "git post-commit hook runs "+keg) || !strings.Contains(c.Detail, "versioned") {
		t.Fatalf("versioned git hook not flagged: %+v", c)
	}
	if c := doctorChecks(t, root, "--fix")["hook executable"]; !c.OK {
		t.Fatalf("--fix did not repair the git hook: %+v", c)
	}
}

func TestDoctorExplainsClaudePlugin(t *testing.T) {
	home := isolateUserConfig(t)
	root := competitiveRepo(t)
	if _, ok := doctorChecks(t, root)["claude code plugin"]; ok {
		t.Fatal("plugin check reported without the plugin")
	}
	install := filepath.Join(home, ".claude", "plugins", "cache", "usetrace", "trace", "0.0.1")
	if err := os.MkdirAll(filepath.Join(install, "hooks"), 0700); err != nil {
		t.Fatal(err)
	}
	// The plugin's only hook prints a setup hint; it does not record.
	if err := os.WriteFile(filepath.Join(install, "hooks", "hooks.json"), []byte(`{"hooks":{"SessionStart":[{"hooks":[{"type":"command","command":"sh \"${CLAUDE_PLUGIN_ROOT}/hooks/session-start.sh\"; exit 0"}]}]}}`), 0600); err != nil {
		t.Fatal(err)
	}
	registry, err := json.Marshal(map[string]any{"version": 2, "plugins": map[string]any{
		"trace@usetrace": []map[string]string{{"scope": "user", "installPath": install, "version": "0.0.1"}},
		"other@usetrace": []map[string]string{{"scope": "user", "installPath": install}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".claude", "plugins", "installed_plugins.json"), registry, 0600); err != nil {
		t.Fatal(err)
	}
	c, ok := doctorChecks(t, root)["claude code plugin"]
	if !ok || c.OK || !strings.Contains(c.Detail, "trace@usetrace") || !strings.Contains(c.Detail, "does not record turns") || strings.Contains(c.Detail, "other@") {
		t.Fatalf("plugin without hooks: %+v", c)
	}
	if err := claudecode.Install(root); err != nil {
		t.Fatal(err)
	}
	if c := doctorChecks(t, root)["claude code plugin"]; !c.OK || !strings.Contains(c.Detail, "project settings") {
		t.Fatalf("plugin with project hooks: %+v", c)
	}
	global, _ := adapters.ForGlobal("claude-code")
	if err := global.SetupGlobal(home, false); err != nil {
		t.Fatal(err)
	}
	if c := doctorChecks(t, root)["claude code plugin"]; !c.OK || !strings.Contains(c.Detail, "user settings") || !strings.Contains(c.Detail, "recorded once") {
		t.Fatalf("plugin with two hook sources: %+v", c)
	}
}

func TestClaudePluginIDsForInit(t *testing.T) {
	home := isolateUserConfig(t)
	if ids := claudePluginIDs(); len(ids) != 0 {
		t.Fatalf("ids without a registry: %v", ids)
	}
	config := filepath.Join(home, "claude-config")
	t.Setenv("CLAUDE_CONFIG_DIR", config)
	if err := os.MkdirAll(filepath.Join(config, "plugins"), 0700); err != nil {
		t.Fatal(err)
	}
	// One plugin installed at user and project scope is named once.
	registry := `{"version":2,"plugins":{"trace@usetrace":[{"scope":"user"},{"scope":"project","projectPath":"/repo"}],"tracer@x":[{"scope":"user"}]}}`
	if err := os.WriteFile(filepath.Join(config, "plugins", "installed_plugins.json"), []byte(registry), 0600); err != nil {
		t.Fatal(err)
	}
	if ids := claudePluginIDs(); len(ids) != 1 || ids[0] != "trace@usetrace" {
		t.Fatalf("ids = %v", ids)
	}
}

func TestDoctorRecognizesUserLevelHooksConsistently(t *testing.T) {
	home := isolateUserConfig(t)
	root := competitiveRepo(t)
	// Without project or user hooks, agent integration check fails.
	if c := doctorChecks(t, root)["agent integration installed"]; c.OK {
		t.Fatalf("expected agent integration check to fail without hooks: %+v", c)
	}
	// Installing user-level Claude hooks must satisfy agent integration check
	// consistently with hook executable check.
	global, ok := adapters.ForGlobal("claude-code")
	if !ok {
		t.Fatal("claude-code global adapter not registered")
	}
	if err := global.SetupGlobal(home, false); err != nil {
		t.Fatal(err)
	}
	checks := doctorChecks(t, root)
	if c := checks["agent integration installed"]; !c.OK || !strings.Contains(c.Detail, "settings.json") {
		t.Fatalf("user-level Claude hooks not recognized by doctor: %+v", c)
	}
	if c := checks["hook executable"]; !c.OK {
		t.Fatalf("hook executable failed for user-level Claude hooks: %+v", c)
	}
}

// inJSON returns s as it appears inside a JSON string.
func inJSON(s string) string {
	return strings.TrimSuffix(strings.TrimPrefix(testpath.Quote(s), `"`), `"`)
}
