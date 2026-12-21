// Package userstate stores per-user recording controls, shared by all projects.
package userstate

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

func Path(name string) (string, error) {
	if directory := os.Getenv("TRACE_HOME"); directory != "" {
		if !filepath.IsAbs(directory) {
			return "", fmt.Errorf("TRACE_HOME must be an absolute directory")
		}
		return filepath.Join(directory, name), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".trace", name), nil
}

// A missing marker preserves existing installations; other failures pause
// capture rather than ignoring a recording control that cannot be read.
func Disabled() bool {
	path, err := Path("disabled")
	if err != nil {
		return true
	}
	_, err = os.Stat(path)
	return !os.IsNotExist(err)
}

func SetDisabled(disabled bool) error {
	path, err := Path("disabled")
	if err != nil {
		return err
	}
	if !disabled {
		err = os.Remove(path)
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	return os.WriteFile(path, []byte("disabled\n"), 0600)
}

func agentPath(agent string) (string, error) {
	// Agents recorded through `trace acp` are named "acp:<command>"; one
	// marker pauses all of them.
	if command, ok := strings.CutPrefix(agent, "acp:"); ok && command != "" && strings.Trim(command, "abcdefghijklmnopqrstuvwxyz0123456789-") == "" {
		agent = "acp"
	}
	if agent == "" || strings.Trim(agent, "abcdefghijklmnopqrstuvwxyz0123456789-") != "" {
		return "", fmt.Errorf("invalid agent name")
	}
	return Path(filepath.Join("agents", agent+".disabled"))
}

func AgentDisabled(agent string) bool {
	path, err := agentPath(agent)
	if err != nil {
		return true
	}
	_, err = os.Stat(path)
	return !os.IsNotExist(err)
}

func DisabledFor(agent string) bool { return Disabled() || AgentDisabled(agent) }

func SetAgentDisabled(agent string, disabled bool) error {
	path, err := agentPath(agent)
	if err != nil {
		return err
	}
	if !disabled {
		err = os.Remove(path)
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	return os.WriteFile(path, []byte("disabled\n"), 0600)
}

func ConfiguredAgents() ([]string, error) {
	path, err := Path("integrations.json")
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var agents []string
	if err = json.Unmarshal(data, &agents); err != nil {
		return nil, err
	}
	for _, agent := range agents {
		if _, err := agentPath(agent); err != nil {
			return nil, err
		}
	}
	return agents, nil
}

// GlobalScope is the `enable --global` scope: orgs (host/org pairs, e.g.
// "github.com/UseTrace-SI") limits automatic recording to those organizations,
// and ExcludedPrefixes lists home-relative folder prefixes (ending in "/")
// that are never recorded. Empty orgs means every repository.
type GlobalScope struct {
	Orgs             []string `json:"orgs,omitempty"`
	ExcludedPrefixes []string `json:"excluded_prefixes,omitempty"`
}

func globalScopePath() (string, error) { return Path("global.json") }

// GlobalScope reads the stored scope; a missing file is the default scope
// (every repository, no exclusions).
func LoadGlobalScope() (GlobalScope, error) {
	path, err := globalScopePath()
	if err != nil {
		return GlobalScope{}, err
	}
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return GlobalScope{}, nil
	}
	if err != nil {
		return GlobalScope{}, err
	}
	var scope GlobalScope
	if err := json.Unmarshal(data, &scope); err != nil {
		return GlobalScope{}, err
	}
	return scope, nil
}

func SetGlobalScope(scope GlobalScope) error {
	path, err := globalScopePath()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	data, err := json.Marshal(scope)
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(data, '\n'), 0600)
}

// InExcludedFolder reports whether dir (an absolute path) falls under one of
// the scope's excluded folder prefixes, matched relative to the home
// directory. A prefix must end in "/" so "dev" does not exclude "devtools".
func (s GlobalScope) InExcludedFolder(dir string) bool {
	home, err := os.UserHomeDir()
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(home, dir)
	if err != nil || filepath.IsAbs(rel) || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return false
	}
	rel = filepath.ToSlash(rel)
	for _, prefix := range s.ExcludedPrefixes {
		if strings.HasPrefix(rel, strings.TrimPrefix(filepath.ToSlash(prefix), "./")) {
			return true
		}
	}
	return false
}

func RememberAgents(selected []string) error {
	agents, err := ConfiguredAgents()
	if err != nil {
		return err
	}
	seen := map[string]bool{}
	for _, agent := range append(agents, selected...) {
		if _, err := agentPath(agent); err != nil {
			return err
		}
		seen[agent] = true
	}
	agents = nil
	for agent := range seen {
		agents = append(agents, agent)
	}
	sort.Strings(agents)
	path, err := Path("integrations.json")
	if err != nil {
		return err
	}
	if err = os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	data, err := json.Marshal(agents)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".integrations-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, writeErr := f.Write(data)
	closeErr := f.Close()
	if writeErr != nil {
		return writeErr
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(f.Name(), path)
}
