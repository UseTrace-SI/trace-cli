package inspect

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// The CLI already enforces exclusion rules, attribution, trust and stale
// preview checks. The desktop never opens a source file or a history DB.
type Session struct {
	root, tools    string
	ctx            context.Context
	cancel         context.CancelFunc
	done           chan struct{}
	client         *http.Client
	origin, cookie string
	project        Project
}

// A View binds later actions to a particular response from this session.
// The frontend does not supply its own file version, URL or command.
type View struct {
	owner         *Session
	path, version string
	total         int
	steps         map[int64]bool
	lines         map[int]bool
	origins       map[int]lineOrigin
}

var launchPattern = regexp.MustCompile(`^dashboard listening on http://127\.0\.0\.1:([1-9]\d{0,4})/\?token=([a-zA-Z0-9_-]{43}) \(Ctrl-C to stop\)$`)
var commitID = regexp.MustCompile(`^(?:[0-9a-f]{40}|[0-9a-f]{64})$`)
var digest = regexp.MustCompile(`^[0-9a-f]{64}$`)

func Open(parent context.Context, dir, tools string, review bool) (*Session, error) {
	root, err := checkout(dir)
	if err != nil {
		return nil, err
	}
	if !review {
		history := filepath.Join(root, ".trace", "trace.db")
		if _, err := os.Lstat(history); !os.IsNotExist(err) && !regularIndex(history) {
			return nil, errors.New("local history is linked or unavailable. Choose shared review to read Git notes only")
		}
	}
	ctx, cancel := context.WithCancel(parent)
	s := &Session{root: root, tools: tools, ctx: ctx, cancel: cancel, done: make(chan struct{}),
		client: &http.Client{
			// No environment proxies. No redirects, even to another local port.
			Transport:     &http.Transport{DisableCompression: true, MaxConnsPerHost: 2, IdleConnTimeout: 20 * time.Second, MaxResponseHeaderBytes: 16384},
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
			Timeout:       25 * time.Second,
		},
	}
	args := []string{"dashboard", "--port", "0"}
	if review {
		args = append(args, "--review")
	}
	cmd, err := s.command(ctx, "trace", args...)
	if err != nil {
		cancel()
		return nil, err
	}
	stderr := &boundedBuffer{limit: 8192}
	cmd.Stderr = stderr
	if runtime.GOOS != "windows" {
		cmd.Cancel = func() error { return cmd.Process.Signal(os.Interrupt) }
	}
	pipe, err := cmd.StdoutPipe()
	if err != nil || cmd.Start() != nil {
		cancel()
		return nil, errTools
	}
	first := make(chan string, 1)
	go func() {
		row, err := bufio.NewReaderSize(pipe, 4096).ReadSlice('\n')
		if err == nil {
			first <- strings.TrimSuffix(strings.TrimSuffix(string(row), "\n"), "\r")
		}
		_ = cmd.Wait()
		close(s.done)
	}()
	var line string
	select {
	case line = <-first:
	case <-s.done:
		// A short-lived child may have printed a launch line then failed.
		s.Close()
		return nil, startupError(stderr.String())
	case <-time.After(16 * time.Second):
		s.Close()
		return nil, errors.New("opening Trace took too long. Check the repository and retry")
	case <-ctx.Done():
		s.Close()
		return nil, errRead
	}
	if err = s.attach(line, review); err != nil {
		s.Close()
		return nil, err
	}
	return s, nil
}

func startupError(stderr string) error {
	switch {
	case strings.Contains(stderr, "no local Trace notes"):
		return errors.New("no local notes. Fetch your team’s Trace notes separately, then refresh")
	case strings.Contains(stderr, "trace is not initialized"):
		return errors.New("no history found. Open a recorded checkout or a clone with Trace notes")
	case strings.Contains(stderr, "unknown flag"), strings.Contains(stderr, "unknown command"):
		return errFormat
	}
	return errors.New("could not open the repository. Check the history and CLI version")
}

func (s *Session) Close() {
	s.cancel()
	s.client.CloseIdleConnections()
	<-s.done
}
func (s *Session) Project() Project {
	out := s.project
	out.Files = slices.Clone(s.project.Files)
	return out
}
func (s *Session) Root() string { return s.root }

func (s *Session) attach(line string, review bool) error {
	m := launchPattern.FindStringSubmatch(line)
	if m == nil {
		return errFormat
	}
	port, _ := strconv.Atoi(m[1])
	if port > 65535 {
		return errFormat
	}
	s.origin = "http://127.0.0.1:" + m[1]
	req, err := http.NewRequestWithContext(s.ctx, http.MethodGet, s.origin+"/?token="+m[2], nil)
	if err != nil {
		return errRead
	}
	res, err := s.client.Do(req)
	if err != nil {
		return errRead
	}
	res.Body.Close()
	name := "trace_dashboard_" + m[1]
	cookies := res.Cookies()
	if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/" || len(cookies) != 1 ||
		cookies[0].Name != name || cookies[0].Value != m[2] || !cookies[0].HttpOnly {
		return errFormat
	}
	s.cookie = name + "=" + m[2]
	var data json.RawMessage
	if err = s.read("line-files", nil, &data); err != nil {
		return err
	}
	data = bytes.TrimSpace(data)
	if len(data) == 0 {
		return errFormat
	}
	if data[0] == '[' {
		if review || json.Unmarshal(data, &s.project.Files) != nil {
			return errFormat
		}
	} else {
		if json.Unmarshal(data, &s.project) != nil || !commitID.MatchString(s.project.Commit) {
			return errFormat
		}
		s.project.Review = true
	}
	s.project.Name = filepath.Base(s.root)
	if s.project.Files == nil || len(s.project.Files) > 100 {
		return errFormat
	}
	for _, file := range s.project.Files {
		if !validPath(file) {
			return errFormat
		}
	}
	return nil
}

type Location struct {
	Path string `json:"path"`
	Line int    `json:"line"`
}

const maxLine = 1 << 20

// ParseLocation accepts the same local paths as the file list. Read still
// requires an exact match in the CLI's list for the active workspace.
func ParseLocation(input string) (Location, error) {
	file, value, ok := strings.Cut(input, ":")
	file = filepath.ToSlash(file)
	line, err := strconv.ParseUint(value, 10, 32)
	if !ok || !validPath(file) || err != nil || line == 0 || line > maxLine {
		return Location{}, errors.New("use --line with a repository-relative path and a positive line number, such as src/main.go:12")
	}
	return Location{Path: file, Line: int(line)}, nil
}

func validPath(file string) bool {
	return filepath.IsLocal(file) && file != "." && filepath.ToSlash(filepath.Clean(file)) == file && !strings.ContainsAny(file, "\\:\r\n\x00")
}
func (s *Session) read(action string, q url.Values, dest any) error {
	return s.request(action, q, "", dest)
}

func (s *Session) request(action string, q url.Values, needle string, dest any) error {
	select {
	case <-s.done:
		return errRead
	default:
	}
	address := s.origin + "/api/" + action
	if len(q) > 0 {
		address += "?" + q.Encode()
	}
	req, err := http.NewRequestWithContext(s.ctx, http.MethodGet, address, nil)
	if err != nil {
		return errRead
	}
	req.Header.Set("Cookie", s.cookie)
	if needle != "" {
		req.Header.Set("X-Trace-Find", base64.RawURLEncoding.EncodeToString([]byte(needle)))
	}
	res, err := s.client.Do(req)
	if err != nil {
		return errRead
	}
	defer res.Body.Close()
	switch res.StatusCode {
	case 200:
	case 404:
		return errors.New("no history available for this selection")
	case 409:
		return errStale
	case 416:
		return errors.New("this line is outside the selected file")
	case 422:
		if action == "line-preview" {
			return errors.New("this edit needs terminal review. Only single-file text previews are available")
		}
		return errors.New("select a regular UTF-8 file up to 1 MiB")
	default:
		return errRead
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, responseLimit+1))
	if err != nil || len(data) > responseLimit || json.Unmarshal(data, dest) != nil {
		return errFormat
	}
	return nil
}

func number(i int) string { return strconv.Itoa(i) }
func (s *Session) Read(path string, line int) (Source, *View, error) {
	if !slices.Contains(s.project.Files, path) || line < 1 || line > maxLine {
		return Source{}, nil, errScope
	}
	var result struct {
		Source
		Version string `json:"version"`
	}
	if err := s.read("lines", url.Values{"path": {path}, "line": {number(line)}}, &result); err != nil {
		return Source{}, nil, err
	}
	if result.Path != path || result.Total < 0 || result.Total > maxLine || len(result.Lines) > 100 || len(result.Edits) > 20 {
		return Source{}, nil, errFormat
	}
	if s.project.Review {
		if result.Version != "" || len(result.Edits) > 0 {
			return Source{}, nil, errFormat
		}
	} else if !digest.MatchString(result.Version) {
		return Source{}, nil, errFormat
	}
	v := &View{owner: s, path: path, version: result.Version, total: result.Total, steps: map[int64]bool{}, lines: map[int]bool{}, origins: map[int]lineOrigin{}}
	for _, row := range result.Lines {
		if row.Number < 1 || row.Number > result.Total || v.lines[row.Number] {
			return Source{}, nil, errFormat
		}
		if s.project.Review && (row.Request != "" || row.Step != 0 || row.Kind == "turn") {
			return Source{}, nil, errFormat
		}
		v.lines[row.Number] = true
		if !s.project.Review && row.Kind == "turn" && row.Confidence == "exact" && row.Step > 0 {
			v.origins[row.Number] = lineOrigin{Step: row.Step, Commit: row.Commit}
		}
		if row.Kind == "turn" && row.Step > 0 {
			v.steps[row.Step] = true
		}
	}
	if result.Total > 0 && !v.lines[line] {
		return Source{}, nil, errFormat
	}
	for _, edit := range result.Edits {
		if edit.Step > 0 {
			v.steps[edit.Step] = true
		}
	}
	return result.Source, v, nil
}

func (s *Session) step(v *View, step int64) error {
	if s.project.Review {
		return errReview
	}
	if v == nil || v.owner != s || !v.steps[step] {
		return errScope
	}
	return nil
}
func (s *Session) Preview(v *View, step int64) (Preview, error) {
	if err := s.step(v, step); err != nil {
		return Preview{}, err
	}
	var p Preview
	err := s.read("line-preview", url.Values{"step": {strconv.FormatInt(step, 10)}, "path": {v.path}, "version": {v.version}}, &p)
	return p, err
}
func (s *Session) Brief(v *View, step int64) (Brief, error) {
	if err := s.step(v, step); err != nil {
		return Brief{}, err
	}
	var p struct {
		Report Brief `json:"brief"`
	}
	err := s.read("brief", url.Values{"step": {strconv.FormatInt(step, 10)}}, &p)
	return p.Report, err
}

var errStale = errors.New("the file changed. Refresh it and try again")

// Find uses the dashboard's current path policy and full-document redaction.
// The renderer cannot choose a path or supply a version for a search.
func (s *Session) Find(v *View, needle string, matchCase bool) ([]int, error) {
	if v == nil || v.owner != s {
		return nil, errScope
	}
	if needle == "" || len(needle) > 2048 || !utf8.ValidString(needle) || strings.ContainsAny(needle, "\x00\r\n") {
		return nil, errors.New("enter a single search line of at most 2,048 UTF-8 bytes")
	}
	q := url.Values{"path": {v.path}}
	if !s.project.Review {
		q.Set("version", v.version)
	}
	if matchCase {
		q.Set("case", "1")
	}
	var lines []int
	if err := s.request("line-search", q, needle, &lines); err != nil {
		return nil, err
	}
	if lines == nil || len(lines) > v.total {
		return nil, errFormat
	}
	previous := 0
	for _, n := range lines {
		if n <= previous || n > v.total {
			return nil, errFormat
		}
		previous = n
	}
	return lines, nil
}

// A result can go stale while the user is reading or typing. Verify the
// newly displayed version before letting a jump claim the old match.
func (s *Session) ReadMatch(v *View, line int) (Source, *View, error) {
	if v == nil || v.owner != s || line < 1 || line > v.total {
		return Source{}, nil, errScope
	}
	source, next, err := s.Read(v.path, line)
	if err != nil {
		return Source{}, nil, err
	}
	if next.version != v.version || next.total != v.total {
		return Source{}, nil, errStale
	}
	return source, next, nil
}
