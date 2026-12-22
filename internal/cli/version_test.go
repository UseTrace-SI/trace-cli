package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"testing"

	"github.com/UseTrace-SI/trace-cli/internal/platform"
	"github.com/spf13/cobra"
)

func TestVersionJSONManifest(t *testing.T) {
	var jsonOutput bool
	root := &cobra.Command{Use: "trace"}
	root.Version = versionLine("0.0.1", "abc123", "2026-12-06")
	root.InitDefaultVersionFlag()
	root.PersistentFlags().BoolVar(&jsonOutput, "json", false, "")
	root.AddCommand(versionCommand("0.0.1", "abc123", "2026-12-06", &jsonOutput))
	root.AddCommand(whyCommand(new(string), &jsonOutput), updateCommand(&jsonOutput, "0.0.1"), upgradeCommand(&jsonOutput, "0.0.1"))
	daemon := daemonCommand(new(string), &jsonOutput)
	root.AddCommand(daemon)
	root.AddCommand(&cobra.Command{Use: "brain", Short: "plugin: brain", DisableFlagParsing: true, Run: func(*cobra.Command, []string) {}})
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetArgs([]string{"version", "--json"})
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	var raw map[string]any
	if err := json.Unmarshal(out.Bytes(), &raw); err != nil {
		t.Fatal(err)
	}
	// Keys from before the manifest must remain.
	for _, key := range []string{"version", "commit", "date", "schema", "release_epoch", "go_version", "os", "arch", "capabilities", "plugins"} {
		if _, ok := raw[key]; !ok {
			t.Errorf("missing key %q in %s", key, out.String())
		}
	}
	var m versionManifest
	if err := json.Unmarshal(out.Bytes(), &m); err != nil {
		t.Fatal(err)
	}
	if m.Version != "0.0.1" || m.Commit != "abc123" || m.Date != "2026-12-06" || m.ReleaseEpoch != 1 || m.GoVersion != runtime.Version() || m.OS != runtime.GOOS || m.Arch != runtime.GOARCH {
		t.Fatalf("manifest = %+v", m)
	}
	for _, want := range []string{"why", "why --rev", "update-check", "upgrade", "upgrade --dry-run", "daemon start", "daemon stop", "version", "--json", "--version", "agent:codex", "feature:release_epoch", "feature:stack_advisories"} {
		if !slices.Contains(m.Capabilities, want) {
			t.Errorf("capabilities lack %q", want)
		}
	}
	for _, unwanted := range []string{"brain", "help", "why --help", ""} {
		if slices.Contains(m.Capabilities, unwanted) {
			t.Errorf("capabilities include %q", unwanted)
		}
	}
	if !slices.IsSorted(m.Capabilities) || !slices.Equal(m.Plugins, []string{"brain"}) {
		t.Fatalf("capabilities sorted=%v plugins=%v", slices.IsSorted(m.Capabilities), m.Plugins)
	}
}

// TestVersionFlagAndCommandAgree builds the real binary and checks
// `trace --version` against `trace version`, both from outside a repository,
// and that release builds can set the epoch with -ldflags.
func TestVersionFlagAndCommandAgree(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the trace binary")
	}
	bin := filepath.Join(t.TempDir(), platform.ProgramFile("trace"))
	build := exec.Command("go", "build", "-ldflags", "-X main.version=0.0.1 -X main.commit=abc -X main.date=today -X github.com/UseTrace-SI/trace-cli/internal/release.Epoch=7", "-o", bin, "../../cmd/trace")
	if b, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, b)
	}
	run := func(args ...string) string {
		cmd := exec.Command(bin, args...)
		cmd.Dir = t.TempDir()
		cmd.Env = append(os.Environ(), "TRACE_HOME="+t.TempDir(), "TRACE_NO_UPDATE_CHECK=1", "PATH=")
		b, err := cmd.Output()
		if err != nil {
			t.Fatalf("trace %v: %v", args, err)
		}
		return string(b)
	}
	flag, command := run("--version"), run("version")
	if flag != "trace 0.0.1 (abc, today)\n" || flag != command {
		t.Fatalf("--version = %q, version = %q", flag, command)
	}
	var m versionManifest
	if err := json.Unmarshal([]byte(run("version", "--json")), &m); err != nil {
		t.Fatal(err)
	}
	if m.Version != "0.0.1" || m.ReleaseEpoch != 7 || !slices.Contains(m.Capabilities, "why") || !slices.Contains(m.Capabilities, "upgrade") || len(m.Plugins) != 0 {
		t.Fatalf("manifest = %+v", m)
	}
}
