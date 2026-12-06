package cli

import (
	"encoding/json"
	"fmt"
	"runtime"
	"sort"
	"strings"

	"github.com/UseTrace-SI/trace-cli/internal/adapters"
	"github.com/UseTrace-SI/trace-cli/internal/release"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// versionManifestSchema versions the `trace version --json` document. New
// keys may be added without a bump; removing or changing a key bumps it.
const versionManifestSchema = 1

// versionFeatures are capabilities that are not commands, flags or agents.
var versionFeatures = []string{"feature:release_epoch", "feature:stack_advisories"}

type versionManifest struct {
	Version      string   `json:"version"`
	Commit       string   `json:"commit"`
	Date         string   `json:"date"`
	Schema       int      `json:"schema"`
	ReleaseEpoch int      `json:"release_epoch"`
	GoVersion    string   `json:"go_version"`
	OS           string   `json:"os"`
	Arch         string   `json:"arch"`
	Capabilities []string `json:"capabilities"`
	Plugins      []string `json:"plugins"`
}

// effectiveVersion uses the module version recorded by `go install
// module@version` when the build did not set one with -ldflags.
func effectiveVersion(version string) string {
	if version != "dev" && version != "" {
		return version
	}
	if info, ok := readBuildInfo(); ok && info.Main.Path == traceModulePath && info.Main.Sum != "" && info.Main.Version != "" && info.Main.Version != "(devel)" {
		return strings.TrimPrefix(info.Main.Version, "v")
	}
	return version
}

func versionLine(version, commit, date string) string {
	return fmt.Sprintf("trace %s (%s, %s)", version, commit, date)
}

func versionCommand(version, commit, date string, jsonOutput *bool) *cobra.Command {
	return &cobra.Command{
		Use:   "version",
		Short: "Print the version, or with --json the capability manifest",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if *jsonOutput {
				capabilities, plugins := commandCapabilities(cmd.Root())
				return json.NewEncoder(cmd.OutOrStdout()).Encode(versionManifest{
					Version:      version,
					Commit:       commit,
					Date:         date,
					Schema:       versionManifestSchema,
					ReleaseEpoch: release.BinaryEpoch(),
					GoVersion:    runtime.Version(),
					OS:           runtime.GOOS,
					Arch:         runtime.GOARCH,
					Capabilities: capabilities,
					Plugins:      plugins,
				})
			}
			_, err := fmt.Fprintln(cmd.OutOrStdout(), versionLine(version, commit, date))
			return err
		},
	}
}

// isPluginCommand matches commands added by addPathPlugin for trace-* programs
// on PATH; they are reported separately because they are not part of this
// binary.
func isPluginCommand(c *cobra.Command) bool {
	return c.DisableFlagParsing && strings.HasPrefix(c.Short, "plugin: ")
}

// commandCapabilities walks the registered command tree. Each command path
// ("why", "daemon start") is a capability, each of its own visible flags is
// "<path> --<flag>" (root flags are "--<flag>"), and each supported agent is
// "agent:<name>".
func commandCapabilities(root *cobra.Command) (capabilities, plugins []string) {
	seen := map[string]bool{}
	add := func(s string) {
		if !seen[s] {
			seen[s] = true
			capabilities = append(capabilities, s)
		}
	}
	var walk func(c *cobra.Command)
	walk = func(c *cobra.Command) {
		path := strings.TrimSpace(strings.TrimPrefix(c.CommandPath(), root.Name()))
		if path != "" {
			add(path)
		}
		c.NonInheritedFlags().VisitAll(func(f *pflag.Flag) {
			if f.Hidden || f.Name == "help" {
				return
			}
			add(strings.TrimSpace(path + " --" + f.Name))
		})
		for _, child := range c.Commands() {
			name := child.Name()
			if name == "help" || strings.HasPrefix(name, "__") {
				continue
			}
			if c == root && isPluginCommand(child) {
				plugins = append(plugins, name)
				continue
			}
			walk(child)
		}
	}
	walk(root)
	for _, a := range adapters.All() {
		add("agent:" + a.Name())
	}
	for _, f := range versionFeatures {
		add(f)
	}
	sort.Strings(capabilities)
	sort.Strings(plugins)
	if plugins == nil {
		plugins = []string{}
	}
	return capabilities, plugins
}
