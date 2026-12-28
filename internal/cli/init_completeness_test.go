package cli

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/UseTrace-SI/trace-cli/internal/brief"
	"github.com/UseTrace-SI/trace-cli/internal/repo"
)

func TestInitializationComplete(t *testing.T) {
	for _, tc := range []struct {
		name string
		skip func(t *testing.T, root, traceDir string)
		want bool
	}{
		{"all artifacts", nil, true},
		{"missing mcp registration", func(t *testing.T, root, _ string) {
			if err := os.Remove(filepath.Join(root, ".mcp.json")); err != nil {
				t.Fatal(err)
			}
		}, false},
		{"missing agent hook", func(t *testing.T, root, _ string) {
			if err := os.Remove(filepath.Join(root, ".claude", "settings.local.json")); err != nil {
				t.Fatal(err)
			}
		}, false},
		{"missing database", func(t *testing.T, _, traceDir string) {
			if err := os.Remove(filepath.Join(traceDir, "trace.db")); err != nil {
				t.Fatal(err)
			}
		}, false},
		{"missing completion marker", func(t *testing.T, _, traceDir string) {
			if err := os.Remove(filepath.Join(traceDir, "init-complete")); err != nil {
				t.Fatal(err)
			}
		}, false},
		{"marker for another agent", func(t *testing.T, _, traceDir string) {
			if err := os.WriteFile(filepath.Join(traceDir, "init-complete"), []byte("codex\n"), 0600); err != nil {
				t.Fatal(err)
			}
		}, false},
		{"missing daemon marker", func(t *testing.T, _, traceDir string) {
			if err := os.Remove(filepath.Join(traceDir, "daemon.pid")); err != nil {
				t.Fatal(err)
			}
		}, false},
		{"missing git exclude", func(t *testing.T, root, _ string) {
			p, err := gitExcludePath(root)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, nil, 0600); err != nil {
				t.Fatal(err)
			}
		}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			if out, err := exec.Command("git", "-C", root, "init", "-q").CombinedOutput(); err != nil {
				t.Fatalf("git init: %s: %v", out, err)
			}
			traceDir := repo.TraceDir(root)
			if err := os.MkdirAll(traceDir, 0700); err != nil {
				t.Fatal(err)
			}
			for name, data := range map[string]string{
				"trace.db":      "db",
				"init-complete": "claude-code\n",
				"daemon.pid":    "123",
			} {
				if err := os.WriteFile(filepath.Join(traceDir, name), []byte(data), 0600); err != nil {
					t.Fatal(err)
				}
			}
			if err := addExclude(root); err != nil {
				t.Fatal(err)
			}
			if err := installMCP(root); err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(filepath.Join(root, ".claude"), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(root, ".claude", "settings.local.json"), []byte(`{"command":"trace hook claude-code Stop"}`), 0600); err != nil {
				t.Fatal(err)
			}
			if tc.skip != nil {
				tc.skip(t, root, traceDir)
			}
			if got := initializationComplete(root, "claude-code"); got != tc.want {
				t.Fatalf("initializationComplete = %t, want %t", got, tc.want)
			}
		})
	}
}

// TestInitEnablesSessionBriefByDefault checks that a fresh `trace init`
// turns the session brief on, so starting sessions receive recent history
// without a separate `trace config set session-brief on`. The marker is
// written before the daemon start, so the check holds even when the
// daemon cannot start in a test process (EnsureRunning re-executes the
// test binary, which is not a daemon).
func TestInitEnablesSessionBriefByDefault(t *testing.T) {
	root := t.TempDir()
	for _, args := range [][]string{
		{"init", "-q"},
		{"config", "user.name", "Trace"},
		{"config", "user.email", "trace@example.invalid"},
	} {
		if out, err := exec.Command("git", append([]string{"-C", root}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	t.Setenv("TRACE_HOME", t.TempDir())
	rp := root
	jo := false
	cmd := initCommand(&rp, &jo)
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	if err := cmd.Execute(); err != nil && !bytes.Contains(out.Bytes(), []byte("daemon did not start")) {
		t.Fatalf("trace init: %v\n%s", err, out.String())
	}
	if !brief.Enabled(root) {
		t.Fatalf("trace init did not enable the session brief: %s", out.String())
	}
	if err := brief.SetEnabled(root, false); err != nil {
		t.Fatal(err)
	}
	if brief.Enabled(root) {
		t.Fatal("trace config set session-brief off path (SetEnabled) did not turn the brief off")
	}
	// Adding another adapter is a common handoff workflow. It must not
	// silently opt the user back into automatic context injection.
	cmd = initCommand(&rp, &jo)
	cmd.SetArgs([]string{"--agent", "codex"})
	out.Reset()
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	if err := cmd.Execute(); err != nil && !bytes.Contains(out.Bytes(), []byte("daemon did not start")) {
		t.Fatalf("adding Codex: %v\n%s", err, out.String())
	}
	if brief.Enabled(root) {
		t.Fatal("adding Codex re-enabled the disabled session brief")
	}
}

func TestInitChecksTraceDirBeforeMutatingRepo(t *testing.T) {
	root := t.TempDir()
	for _, args := range [][]string{
		{"init", "-q"},
		{"config", "user.name", "Trace"},
		{"config", "user.email", "trace@example.invalid"},
	} {
		if out, err := exec.Command("git", append([]string{"-C", root}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(root, ".trace")); err != nil {
		t.Fatal(err)
	}
	rp := root
	jo := false
	cmd := initCommand(&rp, &jo)
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	if err := cmd.Execute(); err == nil {
		t.Fatal("trace init succeeded when .trace is a symlink")
	}
	// Verify init did NOT mutate .mcp.json, .claude, git hooks, or the symlink target.
	for _, untouched := range []string{
		filepath.Join(root, ".mcp.json"),
		filepath.Join(root, ".claude", "settings.local.json"),
		filepath.Join(outside, "trace.db"),
	} {
		if _, err := os.Lstat(untouched); !os.IsNotExist(err) {
			t.Fatalf("trace init mutated %s despite invalid .trace symlink", untouched)
		}
	}
	excludePath, err := gitExcludePath(root)
	if err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(excludePath); err == nil && bytes.Contains(b, []byte(".trace/")) {
		t.Fatal("trace init modified git exclude despite invalid .trace symlink")
	}
}
