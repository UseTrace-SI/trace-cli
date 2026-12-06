package claudecode

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// PluginName is the name of the Trace Claude Code plugin. Its marketplace
// entry is "trace@<marketplace>".
const PluginName = "trace"

// maxRegistryBytes bounds the Claude files read for detection.
const maxRegistryBytes = 4 << 20

// Plugin is one installation of the Trace plugin recorded by Claude Code.
type Plugin struct {
	// ID is "trace@<marketplace>".
	ID          string `json:"id"`
	Scope       string `json:"scope,omitempty"`
	Version     string `json:"version,omitempty"`
	InstallPath string `json:"install_path,omitempty"`
	// CaptureHooks reports that the installed plugin's hooks/hooks.json runs
	// `trace hook claude-code ...` itself. Current plugin versions do not:
	// they add skills and commands, and recording comes from Trace's hooks.
	CaptureHooks bool `json:"capture_hooks"`
}

// ConfigDir is Claude Code's user configuration directory: an absolute
// CLAUDE_CONFIG_DIR, or ~/.claude.
func ConfigDir(home string) string {
	if dir := os.Getenv("CLAUDE_CONFIG_DIR"); filepath.IsAbs(dir) {
		return dir
	}
	return filepath.Join(home, ".claude")
}

// UserSettingsPath is the user-level settings file `trace setup --agent
// claude-code` merges its hooks into.
func UserSettingsPath(home string) string {
	return filepath.Join(ConfigDir(home), "settings.json")
}

// InstalledPlugins lists the Trace plugin installations in Claude Code's
// plugin registry (plugins/installed_plugins.json). A missing registry is
// not an error.
func InstalledPlugins(configDir string) ([]Plugin, error) {
	data, err := readLimited(filepath.Join(configDir, "plugins", "installed_plugins.json"))
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var registry struct {
		Plugins map[string]json.RawMessage `json:"plugins"`
	}
	if err := json.Unmarshal(data, &registry); err != nil {
		return nil, fmt.Errorf("parsing Claude plugin registry: %w", err)
	}
	type install struct {
		Scope       string `json:"scope"`
		Version     string `json:"version"`
		InstallPath string `json:"installPath"`
	}
	var out []Plugin
	for id, raw := range registry.Plugins {
		name, _, _ := strings.Cut(id, "@")
		if name != PluginName {
			continue
		}
		// Version 2 registries hold a list of installations per plugin;
		// version 1 held one object.
		var installs []install
		if err := json.Unmarshal(raw, &installs); err != nil {
			var one install
			if json.Unmarshal(raw, &one) != nil {
				continue
			}
			installs = []install{one}
		}
		for _, in := range installs {
			p := Plugin{ID: id, Scope: in.Scope, Version: in.Version}
			if filepath.IsAbs(in.InstallPath) {
				p.InstallPath = in.InstallPath
				p.CaptureHooks = pluginCaptures(in.InstallPath)
			}
			out = append(out, p)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].ID != out[j].ID {
			return out[i].ID < out[j].ID
		}
		return out[i].Scope < out[j].Scope
	})
	return out, nil
}

func pluginCaptures(installPath string) bool {
	data, err := readLimited(filepath.Join(installPath, "hooks", "hooks.json"))
	return err == nil && bytes.Contains(data, []byte(" hook claude-code "))
}

// HasSettingsHooks reports whether a Claude settings file holds Trace's
// recording hooks.
func HasSettingsHooks(path string) bool {
	data, err := readLimited(path)
	return err == nil && bytes.Contains(data, []byte(" hook claude-code "))
}

func readLimited(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxRegistryBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxRegistryBytes {
		return nil, fmt.Errorf("%s exceeds %d bytes", path, maxRegistryBytes)
	}
	return data, nil
}
