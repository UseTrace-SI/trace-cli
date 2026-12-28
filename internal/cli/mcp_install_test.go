package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/UseTrace-SI/trace-cli/internal/testpath"
)

func TestMCPRemoveKeepsUserReplacements(t *testing.T) {
	for _, field := range []string{"command", "args", "env", "deleted"} {
		t.Run(field, func(t *testing.T) {
			root := t.TempDir()
			if err := os.MkdirAll(filepath.Join(root, ".trace"), 0700); err != nil {
				t.Fatal(err)
			}
			if err := installMCP(root); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(root, ".mcp.json")
			custom := map[string]any{"command": "trace", "args": []string{"--repo", root, "mcp"}}
			entry := map[string]any{"mcpServers": map[string]any{"trace": custom}}
			switch field {
			case "command":
				custom["command"] = "custom-wrapper"
			case "args":
				custom["args"] = []string{"--repo", "another", "mcp"}
			case "env":
				custom["env"] = map[string]string{"THEME": "dark"}
			case "deleted":
				entry = map[string]any{"userConfig": true}
			}
			before, err := json.Marshal(entry)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, before, 0600); err != nil {
				t.Fatal(err)
			}
			if err := uninstallMCP(root); err != nil {
				t.Fatal(err)
			}
			if after, err := os.ReadFile(path); err != nil || !bytes.Equal(before, after) {
				t.Fatalf("changed user config %s to %s (%v)", before, after, err)
			}
			if _, err := os.Stat(filepath.Join(root, ".trace", "mcp-server-name")); !os.IsNotExist(err) {
				t.Fatalf("stale ownership marker: %v", err)
			}
		})
	}
}

// A .mcp.json that is a symlink must stay a symlink after install/uninstall:
// the atomic write has to replace the resolved target, not the link itself.
func TestMCPInstallPreservesSymlink(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, ".trace"), 0700); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(root, "shared-mcp.json")
	if err := os.WriteFile(target, []byte(`{"mcpServers":{"other":{"command":"x"}}}`), 0600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, ".mcp.json")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}

	if err := installMCP(root); err != nil {
		t.Fatal(err)
	}
	info, err := os.Lstat(link)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode()&os.ModeSymlink == 0 {
		t.Fatal("installMCP replaced the .mcp.json symlink with a regular file")
	}
	var cfg mcpConfig
	b, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, &cfg); err != nil {
		t.Fatal(err)
	}
	if _, ok := cfg.Servers["trace"]; !ok {
		t.Fatalf("trace server not installed in symlink target: %s", b)
	}
	if _, ok := cfg.Servers["other"]; !ok {
		t.Fatalf("existing server lost from symlink target: %s", b)
	}

	if err := uninstallMCP(root); err != nil {
		t.Fatal(err)
	}
	info, err = os.Lstat(link)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode()&os.ModeSymlink == 0 {
		t.Fatal("uninstallMCP replaced the .mcp.json symlink with a regular file")
	}
	b, err = os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	var after mcpConfig
	if err := json.Unmarshal(b, &after); err != nil {
		t.Fatal(err)
	}
	if _, ok := after.Servers["trace"]; ok {
		t.Fatalf("trace server still installed after uninstall: %s", b)
	}
	if _, ok := after.Servers["other"]; !ok {
		t.Fatalf("existing server lost after uninstall: %s", b)
	}
}

// Atomic replacement must keep an existing file's mode and use 0600 for new
// files, matching the previous os.WriteFile behaviour.
func TestMCPWritePreservesMode(t *testing.T) {
	for _, tc := range []struct {
		name     string
		initial  []byte
		wantMode os.FileMode
	}{
		{name: "existing file keeps mode", initial: []byte(`{"mcpServers":{}}`), wantMode: 0640},
		{name: "new file is private", initial: nil, wantMode: 0600},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			if err := os.MkdirAll(filepath.Join(root, ".trace"), 0700); err != nil {
				t.Fatal(err)
			}
			p := filepath.Join(root, ".mcp.json")
			if tc.initial != nil {
				if err := os.WriteFile(p, tc.initial, tc.wantMode); err != nil {
					t.Fatal(err)
				}
			}
			if err := installMCP(root); err != nil {
				t.Fatal(err)
			}
			info, err := os.Stat(p)
			if err != nil {
				t.Fatal(err)
			}
			if got := info.Mode().Perm(); got != testpath.Perm(tc.wantMode) {
				t.Fatalf(".mcp.json mode = %o, want %o", got, tc.wantMode)
			}
		})
	}
}

func TestMCPInstallRejectsSymlinkEscapingRoot(t *testing.T) {
	root := t.TempDir()
	outsideDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, ".trace"), 0700); err != nil {
		t.Fatal(err)
	}
	victim := filepath.Join(outsideDir, "victim.json")
	orig := `{"mcpServers":{"victim":{"command":"keep"}}}`
	if err := os.WriteFile(victim, []byte(orig), 0600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, ".mcp.json")
	if err := os.Symlink(victim, link); err != nil {
		t.Fatal(err)
	}
	if err := installMCP(root); err == nil {
		t.Fatal("installMCP succeeded for .mcp.json symlink escaping repository root")
	}
	got, err := os.ReadFile(victim)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != orig {
		t.Fatalf("outside victim file was modified: %q", string(got))
	}
	if err := os.WriteFile(filepath.Join(root, ".trace", "mcp-server-name"), []byte("victim"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := uninstallMCP(root); err == nil {
		t.Fatal("uninstallMCP succeeded for .mcp.json symlink escaping repository root")
	}
}

func TestMCPHonorsManualRegistration(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, ".trace"), 0700); err != nil {
		t.Fatal(err)
	}
	config := filepath.Join(root, ".mcp.json")
	manual, err := json.Marshal(map[string]any{"mcpServers": map[string]any{
		"customName": map[string]any{"command": "trace", "args": []string{"--repo", root, "mcp"}, "env": map[string]string{"TRACE_OFFLINE": "1"}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(config, manual, 0600); err != nil {
		t.Fatal(err)
	}
	for _, action := range []func(string) error{installMCP, uninstallMCP} {
		if err := action(root); err != nil {
			t.Fatal(err)
		}
		if data, err := os.ReadFile(config); err != nil || !bytes.Equal(data, manual) {
			t.Fatalf("changed manual registration: %s (%v)", data, err)
		}
		if _, err := os.Stat(filepath.Join(root, ".trace", "mcp-server-name")); !os.IsNotExist(err) {
			t.Fatalf("manual server marked as managed: %v", err)
		}
	}
}

func TestMCPRefusesToOverwriteANewerFile(t *testing.T) {
	root := t.TempDir()
	config := filepath.Join(root, ".mcp.json")
	current := []byte(`{"other":true}`)
	if err := os.WriteFile(config, current, 0600); err != nil {
		t.Fatal(err)
	}
	for _, before := range [][]byte{nil, []byte(`{}`)} {
		if err := atomicWriteMCP(root, config, before, []byte(`{"new":true}`)); err == nil {
			t.Fatal("replaced a file changed during setup")
		}
		if data, err := os.ReadFile(config); err != nil || !bytes.Equal(data, current) {
			t.Fatalf("lost concurrent edit: %s (%v)", data, err)
		}
	}
}
