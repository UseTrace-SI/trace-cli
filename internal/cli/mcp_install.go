package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/UseTrace-SI/trace-cli/internal/platform"
)

type mcpConfig struct {
	Servers map[string]json.RawMessage `json:"mcpServers"`
}

// resolveMCPTarget resolves path when it is a symlink and rejects any target
// outside canonical root, preventing repository-controlled symlinks from
// reading or overwriting arbitrary files on the host.
func resolveMCPTarget(root, path string) (string, error) {
	canonicalRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", fmt.Errorf("resolving repository root %s: %w", root, err)
	}
	target := path
	if info, err := os.Lstat(path); err == nil && info.Mode()&os.ModeSymlink != 0 {
		resolved, err := filepath.EvalSymlinks(path)
		if err != nil {
			return "", fmt.Errorf("resolving symlink %s: %w", path, err)
		}
		rel, err := filepath.Rel(canonicalRoot, resolved)
		if err != nil {
			return "", fmt.Errorf("checking symlink target %s: %w", path, err)
		}
		rel = filepath.ToSlash(rel)
		if rel == "." || rel == ".." || strings.HasPrefix(rel, "../") {
			return "", fmt.Errorf("refusing to follow symlink %s outside repository root", path)
		}
		target = resolved
	} else if err != nil && !os.IsNotExist(err) {
		return "", fmt.Errorf("checking %s: %w", path, err)
	}
	return target, nil
}

// atomicWriteMCP replaces path via a synced temporary file and rename, so an
// interrupted write cannot truncate a user's .mcp.json. If path is a symlink
// staying inside root, the resolved target is replaced instead so the symlink
// itself is preserved; symlinks escaping root are rejected. An existing file's
// permissions are kept; new files are private (0600).
func atomicWriteMCP(root, path string, original, data []byte) error {
	target, err := resolveMCPTarget(root, path)
	if err != nil {
		return err
	}
	mode := os.FileMode(0600)
	if info, err := os.Stat(target); err == nil {
		mode = info.Mode().Perm()
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("checking mode of %s: %w", target, err)
	}
	file, err := os.CreateTemp(filepath.Dir(target), ".trace-mcp-")
	if err != nil {
		return fmt.Errorf("creating temporary file for %s: %w", target, err)
	}
	temporary := file.Name()
	defer os.Remove(temporary)
	if _, err := file.Write(data); err != nil {
		file.Close()
		return fmt.Errorf("writing temporary %s: %w", target, err)
	}
	if err := file.Chmod(mode); err != nil {
		file.Close()
		return fmt.Errorf("setting mode on %s: %w", target, err)
	}
	if err := file.Sync(); err != nil {
		file.Close()
		return fmt.Errorf("syncing temporary %s: %w", target, err)
	}
	if err := file.Close(); err != nil {
		return fmt.Errorf("closing temporary %s: %w", target, err)
	}
	if err := checkMCPFile(target, original); err != nil {
		return err
	}
	if err := platform.ReplaceFile(temporary, target); err != nil {
		return fmt.Errorf("replacing %s: %w", target, err)
	}
	return nil
}

// An editor or another installer may have changed the file while Trace
// prepared the replacement. Leave that edit alone and retry from a new read.
func checkMCPFile(path string, original []byte) error {
	current, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if os.IsNotExist(err) != (original == nil) || !bytes.Equal(current, original) {
		return fmt.Errorf("%s changed during setup, please retry", path)
	}
	return nil
}

// Only an unmodified registration that also has our receipt is ours to
// remove. A manually configured server with extra settings can still serve
// this repository, so installation should not add a duplicate.
func matchesMCPServer(raw json.RawMessage, root string, exact bool) bool {
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil || (exact && len(fields) != 2) {
		return false
	}
	var command string
	var args []string
	return json.Unmarshal(fields["command"], &command) == nil && command == "trace" &&
		json.Unmarshal(fields["args"], &args) == nil && slices.Equal(args, []string{"--repo", root, "mcp"})
}

func (cfg mcpConfig) registered(root string) bool {
	for _, raw := range cfg.Servers {
		if matchesMCPServer(raw, root, false) {
			return true
		}
	}
	return false
}

func mcpRegistered(root string) bool {
	target, err := resolveMCPTarget(root, filepath.Join(root, ".mcp.json"))
	if err != nil {
		return false
	}
	data, err := os.ReadFile(target)
	var cfg mcpConfig
	return err == nil && json.Unmarshal(data, &cfg) == nil && cfg.registered(root)
}

func installMCP(root string) error {
	p := filepath.Join(root, ".mcp.json")
	target, err := resolveMCPTarget(root, p)
	if err != nil {
		return fmt.Errorf("checking MCP config: %w", err)
	}
	b, err := os.ReadFile(target)
	if err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("reading MCP config: %w", err)
	}
	var cfg mcpConfig
	if len(b) > 0 {
		if err := json.Unmarshal(b, &cfg); err != nil {
			return fmt.Errorf("parsing MCP config: %w", err)
		}
	}
	if cfg.Servers == nil {
		cfg.Servers = map[string]json.RawMessage{}
	}
	if cfg.registered(root) {
		return nil
	}
	name := "trace"
	if _, exists := cfg.Servers[name]; exists {
		name = "trace-usetrace"
		if _, exists := cfg.Servers[name]; exists {
			return fmt.Errorf("cannot register Trace in .mcp.json: both trace and trace-usetrace are in use")
		}
	}
	server, err := json.Marshal(map[string]any{"command": "trace", "args": []string{"--repo", root, "mcp"}})
	if err != nil {
		return err
	}
	cfg.Servers[name] = server
	var top map[string]json.RawMessage
	if len(b) > 0 {
		if err := json.Unmarshal(b, &top); err != nil {
			return err
		}
	}
	if top == nil {
		top = map[string]json.RawMessage{}
	}
	servers, err := json.Marshal(cfg.Servers)
	if err != nil {
		return err
	}
	top["mcpServers"] = servers
	data, err := json.MarshalIndent(top, "", "  ")
	if err != nil {
		return err
	}
	// Write the receipt first. An interrupted install can then be retried,
	// and uninstall verifies the actual command before removing anything.
	receipt := filepath.Join(root, ".trace", "mcp-server-name")
	previous, err := os.ReadFile(receipt)
	if err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("reading MCP registration: %w", err)
	}
	if err := atomicWriteMCP(root, receipt, previous, []byte(name)); err != nil {
		return fmt.Errorf("recording MCP registration: %w", err)
	}
	if err := atomicWriteMCP(root, p, b, append(data, '\n')); err != nil {
		return fmt.Errorf("writing MCP config: %w", err)
	}
	return nil
}

func uninstallMCP(root string) error {
	receipt := filepath.Join(root, ".trace", "mcp-server-name")
	nameBytes, err := os.ReadFile(receipt)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	p := filepath.Join(root, ".mcp.json")
	target, err := resolveMCPTarget(root, p)
	if err != nil {
		return err
	}
	b, err := os.ReadFile(target)
	if os.IsNotExist(err) {
		return os.Remove(receipt)
	}
	if err != nil {
		return err
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(b, &top); err != nil {
		return err
	}
	var servers map[string]json.RawMessage
	if raw, ok := top["mcpServers"]; ok {
		if err := json.Unmarshal(raw, &servers); err != nil {
			return err
		}
	}
	name := string(nameBytes)
	if (name != "trace" && name != "trace-usetrace") || !matchesMCPServer(servers[name], root, true) {
		return os.Remove(receipt)
	}
	delete(servers, name)
	if len(servers) == 0 {
		delete(top, "mcpServers")
	} else {
		data, err := json.Marshal(servers)
		if err != nil {
			return err
		}
		top["mcpServers"] = data
	}
	if len(top) == 0 && target == p {
		if err := checkMCPFile(p, b); err != nil {
			return err
		}
		if err := os.Remove(p); err != nil {
			return err
		}
	} else {
		data, err := json.MarshalIndent(top, "", "  ")
		if err != nil {
			return err
		}
		if err := atomicWriteMCP(root, p, b, append(data, '\n')); err != nil {
			return err
		}
	}
	return os.Remove(receipt)
}
