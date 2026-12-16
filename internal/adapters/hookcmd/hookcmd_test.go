package hookcmd

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestCommandUsesAbsolutePath(t *testing.T) {
	command := Command("claude-code", "Stop")
	if strings.HasPrefix(command, "trace hook ") {
		t.Fatalf("command is not absolute: %q", command)
	}
	if !strings.HasSuffix(command, " hook claude-code Stop") {
		t.Fatalf("command = %q", command)
	}
}

func TestShellPath(t *testing.T) {
	for _, tc := range []struct {
		name string
		goos string
		in   string
		want string
	}{
		{"posix plain", "linux", "/usr/local/bin/trace", "/usr/local/bin/trace"},
		{"posix space", "linux", "/Users/a b/trace", `'/Users/a b/trace'`},
		{"posix single quote", "linux", "/tmp/it's/trace", `'/tmp/it'\''s/trace'`},
		{"posix dollar", "linux", "/tmp/$x/trace", `'/tmp/$x/trace'`},
		{"windows bare", "windows", "trace.exe", "trace.exe"},
		{"windows backslash", "windows", `C:\Users\alice\bin\trace.exe`, `"C:\Users\alice\bin\trace.exe"`},
		{"windows space", "windows", `C:\Program Files\Trace\trace.exe`, `"C:\Program Files\Trace\trace.exe"`},
		{"windows apostrophe", "windows", `C:\Users\O'Brien\trace.exe`, `"C:\Users\O'Brien\trace.exe"`},
		{"windows embedded quote", "windows", `C:\Users\a"b\trace.exe`, `"C:\Users\a\"b\trace.exe"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := shellPathForOS(tc.goos, tc.in); got != tc.want {
				t.Fatalf("shellPathForOS(%q, %q) = %q, want %q", tc.goos, tc.in, got, tc.want)
			}
		})
	}
}

func TestIsTraceHookFor(t *testing.T) {
	for _, tc := range []struct {
		name    string
		command string
		agent   string
		event   string
		want    bool
	}{
		{"legacy", "trace hook cursor stop", "cursor", "stop", true},
		{"absolute", "/opt/trace hook cursor stop", "cursor", "stop", true},
		{"quoted absolute", "'/opt/my trace' hook cursor stop", "cursor", "stop", true},
		{"trailing space", "trace hook cursor stop  ", "cursor", "stop", true},
		{"wrong event", "trace hook cursor sessionStart", "cursor", "stop", false},
		{"wrong agent", "trace hook gemini stop", "cursor", "stop", false},
		{"unrelated", "echo stop", "cursor", "stop", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := IsTraceHookFor(tc.command, tc.agent, tc.event); got != tc.want {
				t.Fatalf("IsTraceHookFor(%q) = %t, want %t", tc.command, got, tc.want)
			}
		})
	}
}

func TestIsTraceHook(t *testing.T) {
	for _, tc := range []struct {
		name    string
		command string
		agent   string
		want    bool
		goos    string // only on this OS ("" for all)
	}{
		{"legacy", "trace hook agy Stop", "agy", true, ""},
		{"absolute", "/usr/local/bin/trace hook agy Stop", "agy", true, "unix"},
		{"quoted absolute", "'/Users/a b/trace' hook agy Stop", "agy", true, "unix"},
		{"quoted apostrophe", `'/tmp/it'\''s/trace' hook agy Stop`, "agy", true, "unix"},
		// Command double-quotes a Windows path; legacy single-quoted Windows
		// hooks also stay recognized for upgrades and removal.
		{"windows double-quoted absolute", `"C:\Program Files\Trace\trace.exe" hook agy Stop`, "agy", true, "windows"},
		{"windows legacy single-quoted absolute", `'C:\Program Files\Trace\trace.exe' hook agy Stop`, "agy", true, "windows"},
		{"windows other executable", `"C:\Tools\other.exe" hook agy Stop`, "agy", false, "windows"},
		{"windows injection attempt", `"C:\Tools\a" & calc.exe & "C:\trace.exe" hook agy Stop`, "agy", false, "windows"},
		// Project configs are repository content; a lone quote before the
		// hook arguments must be rejected, not sliced as a quoted path.
		{"lone quote prefix", "' hook agy Stop", "agy", false, ""},
		{"lone double quote prefix", `" hook agy Stop`, "agy", false, ""},
		{"empty quoted prefix", "'' hook agy Stop", "agy", false, ""},
		{"empty double quoted prefix", `"" hook agy Stop`, "agy", false, ""},
		{"other executable", "/usr/bin/other hook agy Stop", "agy", false, ""},
		{"quoted other executable", "'/usr/bin/other' hook agy Stop", "agy", false, ""},
		{"shell compound", "/bin/echo hi; trace hook agy Stop", "agy", false, ""},
		{"unrelated prefix", "mytrace hook agy Stop", "agy", false, ""},
		{"other agent", "trace hook gemini Stop", "agy", false, ""},
		{"not a hook", "trace daemon", "agy", false, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.goos != "" {
				goos := tc.goos
				if goos == "unix" {
					goos = "linux"
				}
				if got := isTraceHookForOS(goos, tc.command, tc.agent); got != tc.want {
					t.Fatalf("isTraceHookForOS(%q, %q, %q) = %t, want %t", goos, tc.command, tc.agent, got, tc.want)
				}
				if (tc.goos == "windows") != (runtime.GOOS == "windows") {
					return
				}
			}
			if got := IsTraceHook(tc.command, tc.agent); got != tc.want {
				t.Fatalf("IsTraceHook(%q, %q) = %t, want %t", tc.command, tc.agent, got, tc.want)
			}
		})
	}
}

func writeExecutable(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"), 0755); err != nil {
		t.Fatal(err)
	}
}

func noLookPath(string) (string, error) { return "", exec.ErrNotFound }

// A Homebrew install runs from a versioned Cellar keg that `brew upgrade`
// deletes. Hooks must name the opt link instead.
func TestStablePathAvoidsHomebrewCellar(t *testing.T) {
	prefix := t.TempDir()
	keg := filepath.Join(prefix, "Cellar", "trace", "0.0.1", "bin", "trace")
	writeExecutable(t, keg)
	for _, dir := range []string{filepath.Join(prefix, "opt"), filepath.Join(prefix, "bin")} {
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(filepath.Join("..", "Cellar", "trace", "0.0.1"), filepath.Join(prefix, "opt", "trace")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join("..", "Cellar", "trace", "0.0.1", "bin", "trace"), filepath.Join(prefix, "bin", "trace")); err != nil {
		t.Fatal(err)
	}
	// Linux reports the resolved keg path; the user typed `trace`.
	got := stable(keg, "trace", noLookPath)
	if want := filepath.Join(prefix, "opt", "trace", "bin", "trace"); got != want {
		t.Fatalf("stable = %q, want %q", got, want)
	}
	// The PATH entry (prefix/bin/trace) wins when it is found first.
	look := func(string) (string, error) { return filepath.Join(prefix, "bin", "trace"), nil }
	if got := stable(keg, "trace", look); got != filepath.Join(prefix, "bin", "trace") {
		t.Fatalf("stable with PATH = %q", got)
	}
}

// Simulated upgrade: bin/trace links to v1, hooks are written, the link moves
// to v2 and v1 is deleted. The hook path must still run.
func TestStablePathSurvivesSymlinkSwap(t *testing.T) {
	dir := t.TempDir()
	v1, v2 := filepath.Join(dir, "v1", "trace"), filepath.Join(dir, "v2", "trace")
	writeExecutable(t, v1)
	writeExecutable(t, v2)
	link := filepath.Join(dir, "bin", "trace")
	if err := os.MkdirAll(filepath.Dir(link), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(v1, link); err != nil {
		t.Fatal(err)
	}
	look := func(string) (string, error) { return link, nil }
	for _, invoked := range []string{link, "trace"} {
		got := stable(v1, invoked, look)
		if got != link {
			t.Fatalf("invoked as %q: stable = %q, want %q", invoked, got, link)
		}
	}
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(v2, link); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Dir(v1)); err != nil {
		t.Fatal(err)
	}
	if err := CheckExecutable(link); err != nil {
		t.Fatalf("hook executable after upgrade: %v", err)
	}
}

func TestStablePathIgnoresOtherExecutablesAndRelativePath(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "real", "trace")
	other := filepath.Join(dir, "other", "trace")
	writeExecutable(t, exe)
	writeExecutable(t, other)
	look := func(string) (string, error) { return other, nil }
	if got := stable(exe, "trace", look); got != exe {
		t.Fatalf("a different trace on PATH was chosen: %q", got)
	}
	dot := func(string) (string, error) { return "trace", exec.ErrDot }
	if got := stable(exe, "trace", dot); got != exe {
		t.Fatalf("relative PATH match chosen: %q", got)
	}
}

func TestStablePathFallsBackToVersionedExecutable(t *testing.T) {
	keg := filepath.Join(t.TempDir(), "Cellar", "trace", "1.0.0", "bin", "trace")
	writeExecutable(t, keg)
	// stable resolves symlinks, so on macOS the /var temp dir becomes /private/var.
	want, err := filepath.EvalSymlinks(keg)
	if err != nil {
		t.Fatal(err)
	}
	if got := stable(keg, "trace", noLookPath); got != want {
		t.Fatalf("stable = %q, want the only existing path %q", got, want)
	}
}

func TestIsVersioned(t *testing.T) {
	for path, want := range map[string]bool{
		"/opt/homebrew/Cellar/trace/0.0.1/bin/trace":              true,
		"/home/linuxbrew/.linuxbrew/Cellar/trace/1.0.0/bin/trace": true,
		"/nix/store/abc123-trace-0.0.1/bin/trace":                 true,
		"/opt/homebrew/opt/trace/bin/trace":                       false,
		"/opt/homebrew/bin/trace":                                 false,
		"/home/me/.nix-profile/bin/trace":                         false,
		"/usr/local/bin/trace":                                    false,
	} {
		if got := IsVersioned(path); got != want {
			t.Errorf("IsVersioned(%q) = %t, want %t", path, got, want)
		}
	}
}

func TestReferences(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix hook text; see TestReferencesWindows")
	}
	content := strings.Join([]string{
		`{"hooks":{"Stop":[{"hooks":[{"type":"command","command":"/opt/homebrew/Cellar/trace/1.0.0/bin/trace hook claude-code Stop"}]}]}}`,
		`'/Users/a b/trace' --repo '/Users/a b/repo' hook cline TaskComplete >/dev/null 2>&1`,
		`printf '%s\n' '{"cancel":false}'`,
		`	'/tmp/it'\''s/trace' trailer-hook "$1" "$2" >/dev/null 2>&1 || true`,
		`const traceBin = "/usr/local/bin/trace";`,
		`const repoRoot = "/repo";`,
		`/usr/bin/other hook agy Stop`,
		`echo /opt/homebrew/Cellar/trace/1.0.0/bin/trace hook claude-code Stop`,
	}, "\n")
	got := References([]byte(content))
	want := []string{"/Users/a b/trace", "/tmp/it's/trace", "/opt/homebrew/Cellar/trace/1.0.0/bin/trace", "/usr/local/bin/trace"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("References = %q, want %q", got, want)
	}
	if got := References([]byte("trace hook claude-code Stop")); len(got) != 0 {
		t.Fatalf("bare command has no path: %q", got)
	}
}

func TestCheckExecutable(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "trace")
	writeExecutable(t, exe)
	if err := CheckExecutable(exe); err != nil {
		t.Fatal(err)
	}
	if err := CheckExecutable(filepath.Join(dir, "missing")); !os.IsNotExist(err) {
		t.Fatalf("missing: %v", err)
	}
	if runtime.GOOS == "windows" {
		return // no execute permission bits to clear
	}
	if err := os.Chmod(exe, 0644); err != nil {
		t.Fatal(err)
	}
	if err := CheckExecutable(exe); err != ErrNotExecutable {
		t.Fatalf("not executable: %v", err)
	}
}
