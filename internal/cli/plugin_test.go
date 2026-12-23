package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/UseTrace-SI/trace-cli/internal/fakebin"
	"github.com/spf13/cobra"
)

func TestCompanionPluginRepositoryRouting(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want []string
		repo string
	}{
		{[]string{"--repo", "/project with spaces", "remember", "note"}, []string{"remember", "note"}, "/project with spaces"},
		{[]string{"context", "--repo=/project", "--path", "main.go"}, []string{"context", "--path", "main.go"}, "/project"},
		{[]string{"remember", "--", "--repo", "literal"}, []string{"remember", "--", "--repo", "literal"}, "inherited"},
	} {
		got, repo, err := pluginRepoArgs(tc.args, "inherited")
		if err != nil || repo != tc.repo || !reflect.DeepEqual(got, tc.want) {
			t.Fatalf("%v -> %v, %q, %v", tc.args, got, repo, err)
		}
	}
	if _, _, err := pluginRepoArgs([]string{"--repo"}, ""); err == nil {
		t.Fatal("missing repository flag value accepted")
	}
}

// writePlugin writes an executable that records that it ran in marker.
func writePlugin(t *testing.T, dir, name, marker string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\necho plugin \"$@\"\n"
	if marker != "" {
		script += "echo ran > '" + marker + "'\n"
	}
	if mode&0100 != 0 {
		fakebin.Script(t, dir, name, script)
		return
	}
	if err := os.WriteFile(filepath.Join(dir, name), []byte(script), mode); err != nil {
		t.Fatal(err)
	}
}

func pluginTestRoot() *cobra.Command {
	root := &cobra.Command{Use: "trace", SilenceUsage: true, SilenceErrors: true}
	root.PersistentFlags().Bool("json", false, "")
	root.PersistentFlags().String("repo", "", "")
	root.AddCommand(&cobra.Command{Use: "search", Run: func(*cobra.Command, []string) {}})
	return root
}

func runPluginRoot(t *testing.T, args ...string) (string, error) {
	t.Helper()
	root := pluginTestRoot()
	addPathPlugin(root, args)
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&out)
	root.SetArgs(args)
	err := root.Execute()
	return out.String(), err
}

func TestPluginLazyDispatch(t *testing.T) {
	first, second := t.TempDir(), t.TempDir()
	// A non-executable match earlier on PATH is skipped.
	writePlugin(t, first, "trace-example", "", 0600)
	writePlugin(t, second, "trace-example", "", 0700)
	writePlugin(t, second, "trace-search", "", 0700)
	t.Setenv("PATH", first+string(os.PathListSeparator)+second)
	// Trace's --json is passed on, as before lazy dispatch.
	out, err := runPluginRoot(t, "--json", "example", "a", "b")
	if err != nil || strings.TrimSpace(out) != "plugin --json a b" {
		t.Fatalf("plugin run: %q %v", out, err)
	}
	for _, args := range [][]string{{"--repo", "/r", "example"}, {"--repo=/r", "--json", "example"}} {
		root := pluginTestRoot()
		addPathPlugin(root, args)
		if found, _, err := root.Find([]string{"example"}); err != nil || found.Name() != "example" {
			t.Fatalf("%v did not register the plugin: %v", args, err)
		}
	}
	// A built-in command is never replaced.
	root := pluginTestRoot()
	addPathPlugin(root, []string{"search"})
	if n := len(root.Commands()); n != 1 {
		t.Fatalf("built-in shadowed: %d commands", n)
	}
	// Nothing is looked up for help, flags or names that are not plain words.
	for _, args := range [][]string{{"--help"}, {"-h", "example"}, {"--", "example"}, {"../example"}, {"trace-example"}, {".example"}, {"help", "example"}} {
		root := pluginTestRoot()
		addPathPlugin(root, args)
		if n := len(root.Commands()); n != 1 {
			t.Fatalf("%v registered a plugin", args)
		}
	}
	// Unknown plugins stay unknown commands.
	if _, err := runPluginRoot(t, "missing"); err == nil || !strings.Contains(err.Error(), "unknown command") {
		t.Fatalf("missing plugin: %v", err)
	}
}

// With ./trace-evil in an untrusted checkout and "." (or any relative
// directory) on PATH, trace evil must refuse to run it.
func TestPluginRefusesRelativePathEntries(t *testing.T) {
	work := t.TempDir()
	t.Chdir(work)
	marker := filepath.Join(t.TempDir(), "ran")
	writePlugin(t, work, "trace-evil", marker, 0700)
	writePlugin(t, filepath.Join(work, "bin"), "trace-sneaky", marker, 0700)
	safe := t.TempDir()
	writePlugin(t, safe, "trace-good", "", 0700)
	for _, path := range []string{".", "", "bin", safe + string(os.PathListSeparator) + "."} {
		t.Setenv("PATH", path)
		for _, name := range []string{"evil", "sneaky"} {
			_, err := runPluginRoot(t, name)
			if _, statErr := os.Stat(marker); statErr == nil {
				t.Fatalf("PATH=%q ran trace-%s from a relative entry", path, name)
			}
			if err == nil {
				t.Fatalf("PATH=%q trace %s succeeded", path, name)
			}
			found := name == "evil" && path != "bin" && path != "" || name == "sneaky" && path == "bin"
			if found && !strings.Contains(err.Error(), "relative PATH entry") {
				t.Fatalf("PATH=%q trace %s: %v", path, name, err)
			}
		}
	}
	// An absolute entry before "." still works.
	t.Setenv("PATH", safe+string(os.PathListSeparator)+".")
	if out, err := runPluginRoot(t, "good"); err != nil || strings.TrimSpace(out) != "plugin" {
		t.Fatalf("absolute plugin: %q %v", out, err)
	}
}

// trace-cmd is the Linux ftrace front end, not a Trace plugin; it must not be
// run as `trace cmd` or listed in help, and help lists no PATH executables.
func TestPluginDenylistAndHelp(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(t.TempDir(), "ran")
	writePlugin(t, dir, "trace-cmd", marker, 0700)
	writePlugin(t, dir, "trace-example", "", 0700)
	t.Setenv("PATH", dir)
	if _, err := runPluginRoot(t, "cmd"); err == nil {
		t.Fatal("trace cmd ran trace-cmd")
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("trace-cmd executed")
	}
	out, err := runPluginRoot(t, "--help")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "cmd") || strings.Contains(out, "example") {
		t.Fatalf("help lists PATH executables:\n%s", out)
	}
}
