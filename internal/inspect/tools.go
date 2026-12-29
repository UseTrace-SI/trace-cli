package inspect

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
	"unicode/utf8"
)

var (
	errTools  = errors.New("keep the Trace tools beside Trace Desktop, outside the repository")
	errRoot   = errors.New("choose the root of a local Git checkout")
	errScope  = errors.New("select a line in the open file first")
	errReview = errors.New("shared review excludes private history and local previews")
	errRead   = errors.New("could not read this history. Refresh the repository to try again")
	errFormat = errors.New("use the matching Trace tools included with this desktop build")
)

func checkout(dir string) (string, error) {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return "", errRoot
	}
	dir, err = filepath.EvalSymlinks(dir)
	if err != nil {
		return "", errRoot
	}
	entry, err := os.Lstat(filepath.Join(dir, ".git"))
	if err != nil || !(entry.IsDir() || entry.Mode().IsRegular()) {
		return "", errRoot
	}
	return dir, nil
}

func within(root, file string) bool {
	rel, err := filepath.Rel(root, file)
	return err == nil && (rel == "." || filepath.IsLocal(rel))
}

// Only the executable's own installation directory or a directory supplied
// on the native command line may provide tools. Never search a checkout.
func executable(tools, root, name string) (string, error) {
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	path := filepath.Join(tools, name)
	if !filepath.IsAbs(path) || within(root, path) {
		return "", errTools
	}
	real, err := filepath.EvalSymlinks(path)
	if err != nil || within(root, real) || (runtime.GOOS == "darwin" && real == "/usr/bin/trace") {
		return "", errTools
	}
	fi, err := os.Stat(real)
	if err != nil || !fi.Mode().IsRegular() || runtime.GOOS != "windows" && fi.Mode().Perm()&0111 == 0 {
		return "", errTools
	}
	return real, nil
}

// Inherit no provider credentials, Git overrides or user-selected databases.
// Git itself is resolved by the CLI. Exclude relative and project paths.
func environment(root string) []string {
	paths := []string{}
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		if !filepath.IsAbs(dir) || within(root, dir) {
			continue
		}
		if real, err := filepath.EvalSymlinks(dir); err == nil && !within(root, real) {
			paths = append(paths, real)
		}
	}
	env := []string{"PATH=" + strings.Join(paths, string(os.PathListSeparator)), "TRACE_OFFLINE=1", "TRACE_NO_UPDATE_CHECK=1", "GIT_OPTIONAL_LOCKS=0", "GIT_NO_LAZY_FETCH=1", "GIT_TERMINAL_PROMPT=0"}
	for _, key := range []string{"SystemRoot", "WINDIR", "HOME", "USERPROFILE", "APPDATA", "LOCALAPPDATA", "TMPDIR", "TEMP", "TMP", "LANG", "LC_ALL", "XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_CACHE_HOME"} {
		if val := os.Getenv(key); val != "" {
			env = append(env, key+"="+val)
		}
	}
	return env
}

const responseLimit = 8 << 20

type boundedBuffer struct {
	body  bytes.Buffer
	limit int
}

func (b *boundedBuffer) String() string { return b.body.String() }
func (b *boundedBuffer) Bytes() []byte  { return b.body.Bytes() }
func (b *boundedBuffer) Write(p []byte) (int, error) {
	n := len(p)
	if n > b.limit-b.body.Len() {
		p = p[:b.limit-b.body.Len()]
	}
	b.body.Write(p)
	if len(p) < n {
		return len(p), errors.New("output exceeded its bound")
	}
	return n, nil
}

func (s *Session) command(ctx context.Context, name string, args ...string) (*exec.Cmd, error) {
	exe, err := executable(s.tools, s.root, name)
	if err != nil {
		return nil, err
	}
	c := exec.CommandContext(ctx, exe, args...)
	c.Dir = s.root
	c.Env = environment(s.root)
	c.WaitDelay = 2 * time.Second
	hideConsole(c)
	return c, nil
}

func (s *Session) query(name string, dest any, args ...string) error {
	ctx, cancel := context.WithTimeout(s.ctx, 12*time.Second)
	defer cancel()
	c, err := s.command(ctx, name, args...)
	if err != nil {
		return err
	}
	buf := &boundedBuffer{limit: responseLimit}
	c.Stdout = buf
	if c.Run() != nil {
		return errors.New("the local index could not be read. Check the companion version and index status")
	}
	if json.Unmarshal(buf.Bytes(), dest) != nil {
		return errFormat
	}
	return nil
}

// Resolve the same project-local layouts as the CLI. No following links
// through an index folder, file or SQLite sidecar.
func (s *Session) database(name, filename string) (string, error) {
	legacy := ".trace-" + name
	for _, folder := range []string{legacy, filepath.Join(".trace", name)} {
		file := filepath.Join(s.root, folder, filename)
		if _, err := os.Lstat(file); os.IsNotExist(err) {
			continue
		}
		if !regularIndex(file) {
			return "", errRead
		}
		return file, nil
	}
	return "", errors.New("no local " + name + " index was found. This view never creates one")
}

func regularIndex(file string) bool {
	real, err := filepath.EvalSymlinks(file)
	if err != nil || real != file {
		return false
	}
	for _, suffix := range []string{"", "-wal", "-shm", "-journal"} {
		fi, err := os.Lstat(file + suffix)
		if os.IsNotExist(err) && suffix != "" {
			continue
		}
		if err != nil || !fi.Mode().IsRegular() {
			return false
		}
	}
	return true
}

func (s *Session) Memory(query string) (Recall, error) {
	if s.project.Review {
		return Recall{}, errReview
	}
	query = strings.TrimSpace(query)
	if len(query) > 1024 || strings.ContainsRune(query, 0) || !utf8.ValidString(query) {
		return Recall{}, errors.New("enter a shorter memory query")
	}
	db, err := s.database("brain", "memory.db")
	if err != nil {
		return Recall{}, err
	}
	history := filepath.Join(s.root, ".trace", "trace.db")
	if !regularIndex(history) {
		return Recall{}, errRead
	}
	var out Recall
	err = s.query("trace-brain", &out, "--db", db, "context", "--limit=10", "--trace-db", history, "--query="+query)
	if err != nil {
		return Recall{}, err
	}
	if out.Protocol != 1 {
		return Recall{}, errFormat
	}
	return out, nil
}

func (s *Session) Impact(view *View, line int) (Impact, error) {
	if s.project.Review {
		return Impact{}, errReview
	}
	if view == nil || view.owner != s || !view.lines[line] {
		return Impact{}, errScope
	}
	db, err := s.database("graph", "graph.db")
	if err != nil {
		return Impact{}, err
	}
	var out Impact
	err = s.query("trace-graph", &out, "--repo", s.root, "--db", db, "tests", "--json", "--", view.path+":"+number(line))
	if err != nil {
		return Impact{}, err
	}
	if out.Protocol != 1 {
		return Impact{}, errFormat
	}
	return out, nil
}
