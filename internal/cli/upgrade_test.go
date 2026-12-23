package cli

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"
	"testing"

	"github.com/UseTrace-SI/trace-cli/internal/release"
	"github.com/UseTrace-SI/trace-cli/internal/testpath"
)

func writeExecutable(t *testing.T, path string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"), 0755); err != nil {
		t.Fatal(err)
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		t.Fatal(err)
	}
	return resolved
}

func TestInstallMethodDetection(t *testing.T) {
	base := t.TempDir()
	home := filepath.Join(base, "home")
	noEnv := func(string) string { return "" }
	env := func(k, v string) func(string) string {
		return func(key string) string {
			if key == k {
				return v
			}
			return ""
		}
	}
	goInstalled := &debug.BuildInfo{Main: debug.Module{Path: traceModulePath, Version: "v0.0.1", Sum: "h1:abc="}}
	localBuild := &debug.BuildInfo{Main: debug.Module{Path: traceModulePath, Version: "(devel)"}}

	cellar := writeExecutable(t, filepath.Join(base, "homebrew", "Cellar", "trace", "0.0.1", "bin", "trace"))
	brewLink := filepath.Join(base, "homebrew", "bin", "trace")
	if err := os.MkdirAll(filepath.Dir(brewLink), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(cellar, brewLink); err != nil {
		t.Fatal(err)
	}
	installerDefault := writeExecutable(t, filepath.Join(home, ".local", "bin", "trace"))
	custom := writeExecutable(t, filepath.Join(base, "opt", "tools", "trace"))
	if err := os.Symlink("trace", filepath.Join(base, "opt", "tools", "trc")); err != nil {
		t.Fatal(err)
	}
	envDir := writeExecutable(t, filepath.Join(base, "envdir", "trace"))
	gobin := writeExecutable(t, filepath.Join(home, "go", "bin", "trace"))
	other := writeExecutable(t, filepath.Join(base, "elsewhere", "trace"))

	for _, tc := range []struct {
		name, exe string
		info      *debug.BuildInfo
		getenv    func(string) string
		want      string
	}{
		{"homebrew via bin symlink", brewLink, localBuild, noEnv, methodHomebrew},
		{"homebrew cellar", cellar, nil, noEnv, methodHomebrew},
		{"nix store", "/nix/store/0123456789abcdfghijklmnpqrsvwxyz-trace-0.0.1/bin/trace", nil, noEnv, methodNix},
		{"go install module@version", other, goInstalled, noEnv, methodGo},
		{"installer default dir", installerDefault, localBuild, noEnv, methodInstaller},
		{"installer custom dir with trc alias", custom, localBuild, noEnv, methodInstaller},
		{"installer TRACE_INSTALL_DIR", envDir, localBuild, env("TRACE_INSTALL_DIR", filepath.Dir(envDir)), methodInstaller},
		{"relative TRACE_INSTALL_DIR ignored", envDir, localBuild, env("TRACE_INSTALL_DIR", "envdir"), methodUnknown},
		{"go bin dir", gobin, localBuild, noEnv, methodGo},
		{"GOBIN", other, localBuild, env("GOBIN", filepath.Dir(other)), methodGo},
		{"unknown", other, localBuild, noEnv, methodUnknown},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if runtime.GOOS == "windows" && (tc.name == "installer default dir" || tc.name == "installer custom dir with trc alias") {
				t.Skip("the Windows installer uses other folders and trc.exe, tested below")
			}
			if got := detectInstallMethod(tc.exe, tc.info, home, tc.getenv); got.Kind != tc.want {
				t.Fatalf("detectInstallMethod(%s) = %+v, want %s", tc.exe, got, tc.want)
			}
		})
	}

	// Windows install detection: %LOCALAPPDATA%\Programs\Trace\bin and trc.exe copy/hardlink.
	localAppData := filepath.Join(base, "localappdata")
	winDefault := writeExecutable(t, filepath.Join(localAppData, "Programs", "Trace", "bin", "trace.exe"))
	if got := detectInstallMethodForOS("windows", winDefault, localBuild, home, env("LOCALAPPDATA", localAppData)); got.Kind != methodInstaller {
		t.Fatalf("windows default dir = %+v, want %s", got, methodInstaller)
	}
	winCopyDir := filepath.Join(base, "win-copy")
	winTrace := writeExecutable(t, filepath.Join(winCopyDir, "trace.exe"))
	writeExecutable(t, filepath.Join(winCopyDir, "trc.exe"))
	if got := detectInstallMethodForOS("windows", winTrace, localBuild, home, noEnv); got.Kind != methodInstaller {
		t.Fatalf("windows trc.exe copy = %+v, want %s", got, methodInstaller)
	}
	winHardlinkDir := filepath.Join(base, "win-link")
	winTraceLink := writeExecutable(t, filepath.Join(winHardlinkDir, "trace.exe"))
	if err := os.Link(winTraceLink, filepath.Join(winHardlinkDir, "trc.exe")); err != nil {
		t.Fatal(err)
	}
	if got := detectInstallMethodForOS("windows", winTraceLink, localBuild, home, noEnv); got.Kind != methodInstaller {
		t.Fatalf("windows trc.exe hardlink = %+v, want %s", got, methodInstaller)
	}
}

func TestUpgradeInstructions(t *testing.T) {
	target, _ := release.ParseSemver("0.0.2", 1)
	for _, tc := range []struct {
		method       installMethod
		command, not string
	}{
		{installMethod{Kind: methodHomebrew}, "brew upgrade UseTrace-SI/tap/trace", ""},
		{installMethod{Kind: methodGo}, "go install github.com/UseTrace-SI/trace-cli/cmd/trace@v0.0.2", "@latest"},
		{installMethod{Kind: methodInstaller, Dir: "/home/a b/.local/bin"}, "curl -fsSL https://usetrace.si/install.sh | sh -s -- --version v0.0.2 --install-dir '/home/a b/.local/bin'", ""},
		{installMethod{Kind: methodNix}, "", ""},
		{installMethod{Kind: methodUnknown, Executable: "/x/trace"}, "curl -fsSL https://usetrace.si/install.sh | sh -s -- --version v0.0.2", ""},
	} {
		command, _ := upgradeInstructionsForOS("linux", tc.method, target)
		if command != tc.command || (tc.not != "" && strings.Contains(command, tc.not)) {
			t.Errorf("%s: command = %q, want %q", tc.method.Kind, command, tc.command)
		}
	}
	winCmd, winNote := upgradeInstructionsForOS("windows", installMethod{Kind: methodInstaller, Dir: `C:\Users\dev\.local\bin`}, target)
	if !strings.Contains(winCmd, "install.ps1") || !strings.Contains(winCmd, "v0.0.2") || winNote == "" {
		t.Fatalf("windows upgrade instructions = %q, %q", winCmd, winNote)
	}
	if q := shellQuote("it's"); q != `'it'\''s'` {
		t.Fatalf("shellQuote = %s", q)
	}
}

type upgradeFixture struct {
	stack   *stackServer
	ran     [][]string
	exe     string
	install string
}

// newUpgradeFixture serves stack.json and install.sh over local HTTPS, places
// the executable in the hosted installer's default directory, and records
// installer runs instead of executing them.
func newUpgradeFixture(t *testing.T, stack string) *upgradeFixture {
	t.Helper()
	isolateUpdateState(t)
	withBinaryEpoch(t, "1")
	f := &upgradeFixture{}
	f.stack = newStackServer(t, stack)
	installer := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "#!/bin/sh\necho installer\n")
	}))
	t.Cleanup(installer.Close)
	savedURL := hostedInstallerURL
	hostedInstallerURL = installer.URL + "/install.sh"
	// The stack server's client must also trust the installer server.
	newUpdateClient().Transport.(*http.Transport).TLSClientConfig.RootCAs.AddCert(installer.Certificate())
	home := t.TempDir()
	testpath.SetHome(t, home)
	f.install = filepath.Join(home, ".local", "bin")
	f.exe = writeExecutable(t, filepath.Join(f.install, "trace"))
	f.install = filepath.Dir(f.exe)
	savedExe, savedInfo, savedRun, savedTTY := upgradeExecutable, readBuildInfo, runInstaller, stdinIsTerminal
	upgradeExecutable = func() (string, error) { return f.exe, nil }
	readBuildInfo = func() (*debug.BuildInfo, bool) { return nil, false }
	stdinIsTerminal = func() bool { return false }
	runInstaller = func(_ context.Context, script string, args []string, stdout, _ io.Writer) error {
		b, err := os.ReadFile(script)
		if err != nil || !strings.HasPrefix(string(b), "#!/bin/sh\n") {
			return errors.New("installer script not written")
		}
		f.ran = append(f.ran, args)
		_, _ = io.WriteString(stdout, "installer ran\n")
		return nil
	}
	t.Cleanup(func() {
		hostedInstallerURL = savedURL
		upgradeExecutable, readBuildInfo, runInstaller, stdinIsTerminal = savedExe, savedInfo, savedRun, savedTTY
	})
	return f
}

func skipUnlessInstallerPlatform(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("the hosted installer supports macOS and Linux")
	}
}

func TestUpgradeInstallerDryRunAndConfirmation(t *testing.T) {
	skipUnlessInstallerPlatform(t)
	f := newUpgradeFixture(t, `{"version":"0.0.2","release_epoch":1}`)
	out, err := runVersionCommands(t, "0.0.1", "upgrade", "--dry-run")
	if err != nil || len(f.ran) != 0 {
		t.Fatalf("dry run: %v ran=%v", err, f.ran)
	}
	if !strings.Contains(out, "Installed with: installer") || !strings.Contains(out, "--version v0.0.2 --install-dir "+shellQuote(f.install)) {
		t.Fatalf("dry run output = %q", out)
	}
	if _, err := runVersionCommands(t, "0.0.1", "upgrade"); err == nil || !strings.Contains(err.Error(), "--yes") || len(f.ran) != 0 {
		t.Fatalf("ran without confirmation: %v ran=%v", err, f.ran)
	}
	stdinIsTerminal = func() bool { return true }
	if _, err := runVersionCommands(t, "0.0.1", "upgrade"); err == nil || len(f.ran) != 0 {
		t.Fatalf("empty answer accepted: %v ran=%v", err, f.ran)
	}
	out, err = runVersionCommands(t, "0.0.1", "upgrade", "--yes")
	if err != nil {
		t.Fatal(err)
	}
	if len(f.ran) != 1 || strings.Join(f.ran[0], " ") != "--version v0.0.2 --install-dir "+f.install {
		t.Fatalf("installer args = %v", f.ran)
	}
	if !strings.Contains(out, "installer ran") || !strings.Contains(out, "trace daemon stop") {
		t.Fatalf("output = %q", out)
	}
}

func TestUpgradeJSONRequiresYesAndKeepsStdoutJSON(t *testing.T) {
	skipUnlessInstallerPlatform(t)
	f := newUpgradeFixture(t, `{"version":"0.0.2","release_epoch":1}`)
	if _, err := runVersionCommands(t, "0.0.1", "upgrade", "--json"); err == nil || len(f.ran) != 0 {
		t.Fatalf("JSON upgrade ran without --yes: %v", err)
	}
	out, err := runVersionCommands(t, "0.0.1", "upgrade", "--json", "--dry-run")
	if err != nil {
		t.Fatal(err)
	}
	var plan upgradePlan
	if err := json.Unmarshal([]byte(out), &plan); err != nil || plan.Action != "dry-run" || plan.InstallMethod.Kind != methodInstaller || plan.Target != "0.0.2" || plan.TargetEpoch != 1 || !plan.UpdateAvailable {
		t.Fatalf("plan = %+v (%v) %q", plan, err, out)
	}
}

func TestUpgradeFromOldReleaseLine(t *testing.T) {
	skipUnlessInstallerPlatform(t)
	f := newUpgradeFixture(t, `{"version":"0.0.1","release_epoch":1}`)
	withBinaryEpoch(t, "0")
	if _, err := runVersionCommands(t, "1.1.0-solo.4", "upgrade", "--yes"); err != nil {
		t.Fatal(err)
	}
	if len(f.ran) != 1 || f.ran[0][1] != "v0.0.1" {
		t.Fatalf("installer args = %v", f.ran)
	}
}

func TestUpgradeUpToDateAndYanked(t *testing.T) {
	skipUnlessInstallerPlatform(t)
	f := newUpgradeFixture(t, advisoryStack)
	out, err := runVersionCommands(t, "0.0.3", "upgrade", "--yes")
	if err != nil || !strings.Contains(out, "Trace 0.0.3 is up to date.") || len(f.ran) != 0 {
		t.Fatalf("up to date: %v %q ran=%v", err, out, f.ran)
	}
	if _, err := runVersionCommands(t, "0.0.2", "upgrade", "--yes", "--version", "0.0.1"); err == nil || !strings.Contains(err.Error(), "yanked") || len(f.ran) != 0 {
		t.Fatalf("installed a yanked release: %v ran=%v", err, f.ran)
	}
	out, err = runVersionCommands(t, "0.0.1", "upgrade", "--dry-run")
	if err != nil || !strings.Contains(out, "Warning: Trace 0.0.1 has been yanked") || !strings.Contains(out, "TRACE-2026-001") {
		t.Fatalf("security warnings missing: %v %q", err, out)
	}
	if _, err := runVersionCommands(t, "0.0.1", "upgrade", "--version", "not-a-version"); err == nil {
		t.Fatal("invalid --version accepted")
	}
}

func TestUpgradePackageManagedPrintsCommand(t *testing.T) {
	f := newUpgradeFixture(t, `{"version":"0.0.2","release_epoch":1}`)
	cellar := writeExecutable(t, filepath.Join(t.TempDir(), "Cellar", "trace", "0.0.1", "bin", "trace"))
	f.exe = cellar
	out, err := runVersionCommands(t, "0.0.1", "upgrade", "--yes")
	if err != nil || len(f.ran) != 0 || !strings.Contains(out, "Upgrade with:\n  brew upgrade UseTrace-SI/tap/trace\n") {
		t.Fatalf("homebrew: %v ran=%v %q", err, f.ran, out)
	}
	readBuildInfo = func() (*debug.BuildInfo, bool) {
		return &debug.BuildInfo{Main: debug.Module{Path: traceModulePath, Version: "v0.0.1", Sum: "h1:x="}}, true
	}
	f.exe = writeExecutable(t, filepath.Join(t.TempDir(), "trace"))
	out, err = runVersionCommands(t, "0.0.1", "upgrade", "--json")
	var plan upgradePlan
	if err != nil || json.Unmarshal([]byte(out), &plan) != nil || plan.Action != "print" || plan.Command != "go install github.com/UseTrace-SI/trace-cli/cmd/trace@v0.0.2" || len(f.ran) != 0 {
		t.Fatalf("go install plan: %v %q", err, out)
	}
}

func TestDownloadInstallerValidation(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		status     int
		ok         bool
	}{
		{"shell script", "#!/bin/sh\nexit 0\n", 200, true},
		{"html", "<html>", 200, false},
		{"error status", "#!/bin/sh\n", 500, false},
		{"oversized", "#!/bin/sh\n" + strings.Repeat("#", maxInstallerBytes), 200, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.body)
			}))
			defer server.Close()
			savedURL, savedClient := hostedInstallerURL, newUpdateClient
			defer func() { hostedInstallerURL, newUpdateClient = savedURL, savedClient }()
			hostedInstallerURL, newUpdateClient = server.URL+"/install.sh", server.Client
			if _, err := downloadInstaller(context.Background()); (err == nil) != tc.ok {
				t.Fatalf("err = %v, ok = %v", err, tc.ok)
			}
		})
	}
	saved := hostedInstallerURL
	defer func() { hostedInstallerURL = saved }()
	hostedInstallerURL = "http://usetrace.si/install.sh"
	if err := upgradeWithInstaller(context.Background(), installMethod{Kind: methodInstaller, Dir: "/tmp"}, release.Version{}, io.Discard, io.Discard); err == nil {
		t.Fatal("plain HTTP installer accepted")
	}
}
