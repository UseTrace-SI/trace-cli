// Package hookcmd builds and recognizes Trace agent hook commands. Absolute
// executable paths keep hooks working when an agent starts with a minimal PATH.
package hookcmd

import (
	"errors"
	"os"
	"os/exec"
	stdpath "path"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
)

// Indirections for tests.
var (
	osExecutable = os.Executable
	lookPath     = exec.LookPath
	invokedAs    = func() string {
		if len(os.Args) > 0 {
			return os.Args[0]
		}
		return ""
	}
)

// Path returns an absolute path to the running Trace executable that stays
// valid across package-manager upgrades. A path the user runs Trace by (the
// invoked path, the `trace` found on PATH, or a Homebrew opt/bin link) is
// preferred over the file it resolves to, because Homebrew's Cellar and the
// Nix store keep one directory per version and remove old ones. The resolved
// executable is the fallback.
func Path() string {
	exe, err := osExecutable()
	if err != nil {
		if p, err := lookPath("trace"); err == nil && filepath.IsAbs(p) {
			return p
		}
		return "trace"
	}
	if abs, err := filepath.Abs(exe); err == nil {
		exe = abs
	}
	return stable(exe, invokedAs(), lookPath)
}

// stable picks the first candidate that is absolute, not versioned and the
// same file as exe.
func stable(exe, invoked string, look func(string) (string, error)) string {
	target, err := os.Stat(exe)
	if err != nil {
		return exe
	}
	resolved, err := filepath.EvalSymlinks(exe)
	if err != nil {
		resolved = exe
	}
	var candidates []string
	// A path with a separator is how the user started Trace, for example a
	// stable symlink such as ~/.local/bin/trace; a bare name came from PATH.
	if invoked != "" && strings.ContainsRune(invoked, filepath.Separator) {
		if abs, err := filepath.Abs(invoked); err == nil {
			candidates = append(candidates, abs)
		}
	}
	// exec.ErrDot means the match came from a relative PATH entry.
	if p, err := look("trace"); err == nil && filepath.IsAbs(p) {
		candidates = append(candidates, p)
	}
	candidates = append(candidates, homebrewLinks(exe)...)
	candidates = append(candidates, homebrewLinks(resolved)...)
	candidates = append(candidates, exe, resolved)
	for _, candidate := range candidates {
		if !filepath.IsAbs(candidate) || IsVersioned(candidate) {
			continue
		}
		if info, err := os.Stat(candidate); err == nil && os.SameFile(info, target) {
			return filepath.Clean(candidate)
		}
	}
	return resolved
}

// IsVersioned reports whether path lies in a package manager's per-version
// directory that an upgrade or garbage collection removes: a Homebrew Cellar
// keg or the Nix store.
func IsVersioned(path string) bool {
	slash := filepath.ToSlash(path)
	return strings.Contains(slash, "/Cellar/") || strings.HasPrefix(slash, "/nix/store/")
}

// homebrewLinks returns the version-independent links Homebrew maintains for
// an executable inside a Cellar keg: <prefix>/opt/<formula>/... and
// <prefix>/bin/....
func homebrewLinks(path string) []string {
	slash := filepath.ToSlash(path)
	i := strings.Index(slash, "/Cellar/")
	if i < 0 {
		return nil
	}
	prefix := slash[:i]
	parts := strings.Split(slash[i+len("/Cellar/"):], "/")
	// formula, version, then the path inside the keg (bin/trace).
	if len(parts) < 4 || parts[0] == "" || parts[1] == "" {
		return nil
	}
	inside := strings.Join(parts[2:], "/")
	return []string{
		filepath.FromSlash(prefix + "/opt/" + parts[0] + "/" + inside),
		filepath.FromSlash(prefix + "/" + inside),
	}
}

// TracePath is the Trace executable quoted for the host shell.
func TracePath() string { return shellPath(Path()) }

// Command returns a shell command for one agent hook.
func Command(agent, event string) string {
	return shellPath(Path()) + " hook " + agent + " " + event
}

func shellPath(path string) string {
	return shellPathForOS(runtime.GOOS, path)
}

func shellPathForOS(goos, path string) string {
	if goos == "windows" {
		if !strings.ContainsAny(path, " \t\n\"'\\&|<>^()%!$;`") {
			return path
		}
		return `"` + strings.ReplaceAll(path, `"`, `\"`) + `"`
	}
	if !strings.ContainsAny(path, " \t\n'\"\\$`&;|<>()*?[]{}!#~") {
		return path
	}
	return "'" + strings.ReplaceAll(path, "'", `'\''`) + "'"
}

func unquoteDoubleQuoted(prefix string) (string, bool) {
	if len(prefix) < 2 || prefix[0] != '"' || prefix[len(prefix)-1] != '"' {
		return "", false
	}
	inner := prefix[1 : len(prefix)-1]
	var out strings.Builder
	out.Grow(len(inner))
	for i := 0; i < len(inner); i++ {
		if inner[i] == '\\' && i+1 < len(inner) && inner[i+1] == '"' {
			out.WriteByte('"')
			i++
			continue
		}
		if inner[i] == '"' {
			return "", false
		}
		out.WriteByte(inner[i])
	}
	return out.String(), true
}

func isAbsForOS(goos, p string) bool {
	if goos == runtime.GOOS {
		return filepath.IsAbs(p)
	}
	if goos == "windows" {
		if len(p) >= 3 && ((p[0] >= 'A' && p[0] <= 'Z') || (p[0] >= 'a' && p[0] <= 'z')) && p[1] == ':' && (p[2] == '\\' || p[2] == '/') {
			return true
		}
		return strings.HasPrefix(p, `\\`)
	}
	return strings.HasPrefix(p, "/")
}

func baseForOS(goos, p string) string {
	if goos == runtime.GOOS {
		return filepath.Base(p)
	}
	if goos == "windows" {
		p = strings.TrimRight(p, `\/`)
		if i := strings.LastIndexAny(p, `\/`); i >= 0 {
			return p[i+1:]
		}
		return p
	}
	return stdpath.Base(p)
}

// IsTraceHookFor reports whether command invokes the given agent event. It
// recognizes both legacy bare `trace hook ...` commands and absolute paths.
func IsTraceHookFor(command, agent, event string) bool {
	return strings.HasSuffix(strings.TrimSpace(command), " hook "+agent+" "+event)
}

// IsTraceHook reports whether command is any Trace hook for agent.
func IsTraceHook(command, agent string) bool {
	return isTraceHookForOS(runtime.GOOS, command, agent)
}

func isTraceHookForOS(goos, command, agent string) bool {
	trimmed := strings.TrimSpace(command)
	idx := strings.LastIndex(trimmed, " hook "+agent+" ")
	if idx < 0 {
		return false
	}
	prefix := trimmed[:idx]
	if prefix == "trace" {
		return true
	}
	path := prefix
	validQuote := false
	// A lone quote both starts and ends the prefix; it is not a quoted path.
	if len(prefix) >= 2 && strings.HasPrefix(prefix, "'") && strings.HasSuffix(prefix, "'") {
		parts := strings.Split(prefix[1:len(prefix)-1], `'\''`)
		for _, part := range parts {
			if strings.Contains(part, "'") {
				return false
			}
		}
		path = strings.Join(parts, "'")
		// Accept POSIX-quoted paths on Unix, and legacy single-quoted paths on Windows.
		validQuote = shellPathForOS("linux", path) == prefix
	} else if goos == "windows" && len(prefix) >= 2 && strings.HasPrefix(prefix, `"`) && strings.HasSuffix(prefix, `"`) {
		unquoted, ok := unquoteDoubleQuoted(prefix)
		if !ok {
			return false
		}
		path = unquoted
		validQuote = shellPathForOS("windows", path) == prefix
	} else {
		validQuote = shellPathForOS(goos, path) == prefix
	}
	if !isAbsForOS(goos, path) || !validQuote {
		return false
	}
	base := baseForOS(goos, path)
	return base == "trace" || base == "trace.exe" || (goos == runtime.GOOS && path == Path())
}

var (
	// '<path>' followed by a Trace hook argument, as POSIX shellPath quotes it.
	quotedReference = regexp.MustCompile(`'((?:[^'\n]|'\\'')+)'[ \t]+(?:hook|trailer-hook|--repo)[ \t]`)
	// "<path>" followed by a Trace hook argument, as Windows shellPath quotes it.
	doubleQuotedReference = regexp.MustCompile(`"((?:[^"\n\\]|\\.)+)"[ \t]+(?:hook|trailer-hook|--repo)[ \t]`)
	// An unquoted absolute path followed by a Trace hook argument.
	bareReference = regexp.MustCompile(`(?:^|[\s"|;&(])(/[^\s'"|;&()]+|[A-Za-z]:\\[^\s'"|;&()]+)[ \t]+(?:hook|trailer-hook|--repo)[ \t]`)
	// A double-quoted string literal (strconv.Quote, JSON) holding the
	// executable, as plugin and bridge templates embed it.
	literalReference = regexp.MustCompile(`"((?:[^"\\\n]|\\.)+)"`)
)

// References returns the Trace executables that installed hook content
// runs: shell commands such as `/opt/homebrew/bin/trace hook claude-code
// Stop` and string literals such as `const traceBin = "/usr/local/bin/trace"`.
// Only absolute paths whose name is trace or trace.exe are returned, once
// each, in order of appearance.
func References(content []byte) []string {
	var out []string
	seen := map[string]bool{}
	add := func(path string) {
		// A JSON config escapes a Windows path's backslashes, so the raw
		// text holds C:\\dir\\trace.exe; Clean collapses the doubled
		// separators. A Unix reference is already clean.
		path = filepath.Clean(path)
		base := filepath.Base(path)
		if !filepath.IsAbs(path) || (base != "trace" && base != "trace.exe") || seen[path] {
			return
		}
		seen[path] = true
		out = append(out, path)
	}
	scanText := func(text string) {
		for _, m := range quotedReference.FindAllStringSubmatch(text, -1) {
			add(strings.ReplaceAll(m[1], `'\''`, "'"))
		}
		for _, m := range doubleQuotedReference.FindAllStringSubmatch(text, -1) {
			add(strings.ReplaceAll(m[1], `\"`, `"`))
		}
		for _, m := range bareReference.FindAllStringSubmatch(text, -1) {
			add(m[1])
		}
	}
	text := string(content)
	scanText(text)
	for _, m := range literalReference.FindAllStringSubmatch(text, -1) {
		if value, err := strconv.Unquote(`"` + m[1] + `"`); err == nil {
			add(value)
			scanText(value)
		}
	}
	return out
}

// ErrNotExecutable reports a hook executable that exists but cannot run.
var ErrNotExecutable = errors.New("not an executable file")

// CheckExecutable reports why a referenced executable cannot run: it is
// missing (an error satisfying os.IsNotExist) or not an executable file.
func CheckExecutable(path string) error {
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	// Windows has no execute permission bits.
	if !info.Mode().IsRegular() || (runtime.GOOS != "windows" && info.Mode().Perm()&0111 == 0) {
		return ErrNotExecutable
	}
	return nil
}
