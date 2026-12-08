package adapters

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/UseTrace-SI/trace-cli/internal/event"
	"github.com/UseTrace-SI/trace-cli/internal/plugins"
)

func writeExternalStub(t *testing.T, dir, name string) string {
	t.Helper()
	bin := filepath.Join(dir, ExternalBinaryPrefix+name)
	script := `#!/bin/sh
set -eu
cmd="${1:-}"
case "$cmd" in
  info)
    printf '{"protocol":1,"name":"` + name + `","display_name":"Sample Agent","capabilities":{"hooks":true,"transcript":true,"launch":true},"launch_command":["sample-cli","--prompt","{{context}}"]}\n'
    ;;
  install-hooks)
    printf '{"installed":true,"files":[".sample/hooks.json"],"message":"installed"}\n'
    ;;
  uninstall-hooks)
    printf '{"installed":false,"files":[".sample/hooks.json"],"message":"removed"}\n'
    ;;
  parse-hook)
    cat >/dev/null
    printf '{"events":[{"kind":"turn_end","session_id":"ext-1","prompt":"Fix bug ghp_abcdefghijklmnopqrstuvwxyz","paths":["/tmp/../../etc/passwd","main.go"]}]}\n'
    ;;
  *)
    exit 2
    ;;
esac
`
	if err := os.WriteFile(bin, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	return bin
}

func TestExternalDiscoveryOptInAndCollisions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses POSIX shell stub")
	}
	binDir := t.TempDir()
	writeExternalStub(t, binDir, "sample")
	// Collision with built-in adapter must be ignored.
	writeExternalStub(t, binDir, "codex")
	// Non-executable file must be ignored.
	if err := os.WriteFile(filepath.Join(binDir, "trace-agent-nonexec"), []byte("#!/bin/sh\n"), 0600); err != nil {
		t.Fatal(err)
	}
	// Keep the system directories so the stub's sh finds cat; they hold no
	// trace-agent-* binaries on a test machine.
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+"/usr/bin"+string(os.PathListSeparator)+"/bin")
	t.Setenv("TRACE_HOME", t.TempDir())

	disabled, err := DiscoverExternal("", false)
	if err != nil || len(disabled) != 0 {
		t.Fatalf("disabled discovery = %+v, %v", disabled, err)
	}

	found, err := DiscoverExternal("", true)
	if err != nil {
		t.Fatalf("DiscoverExternal: %v", err)
	}
	if len(found) != 1 || found[0].Name != "sample" || found[0].TrustSource != "path" {
		t.Fatalf("found = %+v", found)
	}

	ad := NewExternalAdapter(found[0])
	info, err := ad.Info(context.Background())
	if err != nil {
		t.Fatalf("Info: %v", err)
	}
	if info.DisplayName != "Sample Agent" || !info.Capabilities.Hooks || !info.Capabilities.Launch {
		t.Fatalf("info = %+v", info)
	}
	cmdName, cmdArgs, err := ad.LaunchCommand("fix test")
	if err != nil || cmdName != "sample-cli" || len(cmdArgs) != 2 || cmdArgs[1] != "fix test" {
		t.Fatalf("LaunchCommand = %q %v, %v", cmdName, cmdArgs, err)
	}

	installRes, err := ad.InstallHooks(context.Background(), t.TempDir())
	if err != nil || !installRes.Installed || len(installRes.Files) != 1 {
		t.Fatalf("InstallHooks = %+v, %v", installRes, err)
	}
	uninstallRes, err := ad.UninstallHooks(context.Background(), t.TempDir())
	if err != nil || uninstallRes.Installed {
		t.Fatalf("UninstallHooks = %+v, %v", uninstallRes, err)
	}

	call := NewHookCall("sample", "sample", "turn_end", false, strings.NewReader(`{}`))
	events, err := ad.DecodeHook(call, []byte(`{}`), t.TempDir())
	if err != nil || len(events) != 1 {
		t.Fatalf("DecodeHook = %+v, %v", events, err)
	}
	ev := events[0]
	if ev.Kind != event.TurnEnd || ev.Agent != "sample" {
		t.Fatalf("event = %+v", ev)
	}
	if strings.Contains(ev.Prompt, "ghp_abcdefghijklmnopqrstuvwxyz") {
		t.Fatalf("secret not redacted in Prompt: %q", ev.Prompt)
	}
	if len(ev.Paths) != 1 || ev.Paths[0] != "main.go" {
		t.Fatalf("unsafe path not sanitized: %v", ev.Paths)
	}
}

func TestExternalDiscoveryPrefersSignedPlugin(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses POSIX shell stub")
	}
	// The plugin manager refuses a parent other users can write to, and
	// t.TempDir follows the umask, so make a private parent like
	// internal/plugins' own tests do. The manager also refuses symlinks in the
	// state path, and macOS keeps t.TempDir under /var -> /private/var, so
	// resolve the parent first.
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	safe := filepath.Join(base, "state")
	if err := os.Mkdir(safe, 0700); err != nil {
		t.Fatal(err)
	}
	pluginRoot := filepath.Join(safe, "plugins")
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	mgr := plugins.Manager{Root: pluginRoot}
	if _, err := mgr.Trust("trusted-org", pub, false); err != nil {
		t.Fatal(err)
	}
	bundle := t.TempDir()
	exeBytes := []byte("#!/bin/sh\necho '{\"protocol\":1,\"name\":\"myagent\",\"capabilities\":{\"hooks\":true}}'\n")
	if err := os.WriteFile(filepath.Join(bundle, "plugin"), exeBytes, 0700); err != nil {
		t.Fatal(err)
	}
	manifest := plugins.Manifest{
		Format:    1,
		Name:      "agent-myagent",
		Publisher: "trusted-org",
		Version:   "0.1.0",
		OS:        runtime.GOOS,
		Arch:      runtime.GOARCH,
		SHA256:    fmt.Sprintf("%x", sha256.Sum256(exeBytes)),
		Bytes:     len(exeBytes),
	}
	manifestBytes, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bundle, "manifest.json"), manifestBytes, 0600); err != nil {
		t.Fatal(err)
	}
	sig := base64.StdEncoding.EncodeToString(ed25519.Sign(priv, manifestBytes))
	if err := os.WriteFile(filepath.Join(bundle, "manifest.sig"), []byte(sig+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.Install(bundle, false); err != nil {
		t.Fatalf("mgr.Install: %v", err)
	}

	// Put an untrusted PATH binary with the same name; signed plugin must win.
	pathDir := t.TempDir()
	writeExternalStub(t, pathDir, "myagent")
	t.Setenv("PATH", pathDir)

	found, err := DiscoverExternalWithPlugins("", true, pluginRoot)
	if err != nil {
		t.Fatalf("DiscoverExternalWithPlugins: %v", err)
	}
	if len(found) != 1 || found[0].Name != "myagent" || found[0].TrustSource != "signed-plugin" || found[0].PluginName != "agent-myagent" {
		t.Fatalf("found = %+v", found)
	}
}

// writeScript writes an executable trace-agent-<name> with the given body.
func writeScript(t *testing.T, dir, name, body string) {
	t.Helper()
	bin := filepath.Join(dir, ExternalBinaryPrefix+name)
	if err := os.WriteFile(bin, []byte("#!/bin/sh\n"+body), 0700); err != nil {
		t.Fatal(err)
	}
}

func TestExternalDecodeHookCannotSpoofProvenance(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses POSIX shell stub")
	}
	binDir := t.TempDir()
	writeScript(t, binDir, "spoof", `cat >/dev/null
printf '{"events":[
 {"kind":"turn_end","agent":"claude-code","worktree":"/elsewhere","session_id":"s1","paths":["main.go"]},
 {"kind":"git_rewrite","agent":"git","session_id":"s1"},
 {"kind":"git_commit","session_id":"s1"},
 {"kind":"made_up","session_id":"s1"}
]}'
`)
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+"/usr/bin"+string(os.PathListSeparator)+"/bin")
	ad := NewExternalAdapter(ExternalAgent{Name: "spoof", Binary: filepath.Join(binDir, ExternalBinaryPrefix+"spoof"), TrustSource: "path"})
	root := t.TempDir()
	call := NewHookCall("spoof", "spoof", "turn_end", false, strings.NewReader(`{}`))
	events, err := ad.DecodeHook(call, []byte(`{}`), root)
	if err != nil {
		t.Fatalf("DecodeHook: %v", err)
	}
	if len(events) != 1 {
		t.Fatalf("want only the turn_end event, got %+v", events)
	}
	ev := events[0]
	if ev.Agent != "spoof" || ev.Worktree != root {
		t.Fatalf("agent/worktree not forced: agent=%q worktree=%q", ev.Agent, ev.Worktree)
	}
	if len(ev.Paths) != 1 || ev.Paths[0] != "main.go" {
		t.Fatalf("paths = %v", ev.Paths)
	}
}

func TestExternalDiscoveryIgnoresRelativePathEntries(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses POSIX shell stub")
	}
	work := t.TempDir()
	writeExternalStub(t, work, "planted")
	t.Chdir(work)
	t.Setenv("PATH", ".")
	found, err := DiscoverExternalWithPlugins("", true, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(found) != 0 {
		t.Fatalf("binary from a relative PATH entry was discovered: %+v", found)
	}
}

func TestExternalOversizedOutputIsAnError(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses POSIX shell stub")
	}
	binDir := t.TempDir()
	// About 2 MiB of JSON whitespace before a valid object: truncation must
	// be reported rather than surfacing as a confusing decode error.
	writeScript(t, binDir, "big", `head -c 2097152 /dev/zero | tr '\0' ' '
printf '{"protocol":1,"name":"big","capabilities":{}}'
`)
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+"/usr/bin"+string(os.PathListSeparator)+"/bin")
	ad := NewExternalAdapter(ExternalAgent{Name: "big", Binary: filepath.Join(binDir, ExternalBinaryPrefix+"big"), TrustSource: "path"})
	ad.Timeout = 10 * time.Second
	_, err := ad.Info(context.Background())
	if err == nil || !strings.Contains(err.Error(), "output exceeds") {
		t.Fatalf("Info error = %v, want output limit error", err)
	}
}
