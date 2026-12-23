package codex

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/UseTrace-SI/trace-cli/internal/adapters/transcriptio"
	"github.com/UseTrace-SI/trace-cli/internal/event"
	"github.com/UseTrace-SI/trace-cli/internal/platform"
)

type cursor struct {
	Offset int64 `json:"offset"`
	State
}

// unread is what one session file holds that no scan has delivered yet.
type unread struct {
	path  string
	lines []unreadLine
	// oversized counts the records that were too long to read.
	oversized int
}

// unreadLine is a line with events, or the last one read.
type unreadLine struct {
	events []event.Event
	at     int64
	after  cursor
}

// maxScanBytes bounds how much of one file a scan reads. The next one goes on.
const maxScanBytes = 32 << 20

// readUnread parses what a file holds after cur.
func readUnread(path string, cur cursor, root string) (unread, error) {
	file := unread{path: path}
	f, _, err := transcriptio.OpenRegularNoFollow(path)
	if err != nil {
		return file, err
	}
	defer f.Close()
	if _, err := f.Seek(cur.Offset, io.SeekStart); err != nil {
		return file, fmt.Errorf("seeking: %w", err)
	}
	reader := bufio.NewReader(f)
	parser := Parser{Root: root, State: cur.State}
	end := cur.Offset + maxScanBytes
	var at int64
	for cur.Offset < end {
		line, size, err := transcriptio.NextLine(reader)
		if err == io.EOF {
			break
		}
		if err != nil {
			return file, err
		}
		var events []event.Event
		if line == nil {
			file.oversized++
		} else {
			events, _ = parser.Feed(line) // an unknown record is skipped
		}
		cur = cursor{Offset: cur.Offset + size, State: parser.State}
		if len(events) > 0 {
			at = max(at, events[len(events)-1].At)
		}
		if n := len(file.lines); n > 0 && len(events) == 0 {
			file.lines[n-1].after = cur
			continue
		}
		file.lines = append(file.lines, unreadLine{events: events, at: at, after: cur})
	}
	return file, nil
}

// pollInterval is the delay between Codex rollout scans (overridden in tests).
var pollInterval = time.Second

func Run(ctx context.Context, root, sessionsDir string, process func(event.Event) error) error {
	return RunWithLogger(ctx, root, sessionsDir, nil, process)
}

func RunWithLogger(ctx context.Context, root, sessionsDir string, logger *slog.Logger, process func(event.Event) error) error {
	r, err := NewReader(root, sessionsDir, logger)
	if err != nil {
		return err
	}
	if err := r.Scan(ctx, process); err != nil {
		r.warn("initial Codex rollout scan failed; will retry", "error", err)
	}
	ticker := time.NewTicker(pollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			if err := r.Scan(ctx, process); err != nil {
				r.warn("Codex rollout scan failed; will retry", "error", err)
			}
		}
	}
}

// Reader reads what is new in the session files for one repository. It saves
// how far it got, so that another one goes on from there.
type Reader struct {
	root, sessions string
	logger         *slog.Logger
	cursors        map[string]cursor // by path
	// first is set until a scan has found which sessions are older than Trace
	// in this repository. Only what is added to them is read.
	first bool
}

// NewReader loads the saved state.
func NewReader(root, sessionsDir string, logger *slog.Logger) (*Reader, error) {
	r := &Reader{root: root, sessions: sessionsDir, logger: logger, cursors: map[string]cursor{}}
	data, err := os.ReadFile(r.statePath())
	r.first = os.IsNotExist(err)
	if err != nil && !r.first {
		return nil, fmt.Errorf("reading Codex offsets: %w", err)
	}
	if len(data) > 0 {
		if err := json.Unmarshal(data, &r.cursors); err != nil {
			return nil, fmt.Errorf("parsing Codex offsets: %w", err)
		}
	}
	return r, nil
}

func (r *Reader) statePath() string { return filepath.Join(r.root, ".trace", "codex-offsets.json") }

func (r *Reader) warn(msg string, args ...any) {
	if r.logger != nil {
		r.logger.Warn(msg, args...)
	}
}

func (r *Reader) save() error {
	b, err := json.Marshal(r.cursors)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(r.statePath()), ".codex-offsets-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return platform.ReplaceFile(tmp.Name(), r.statePath())
}

// Scan passes on what was added to the session files since the last scan.
func (r *Reader) Scan(ctx context.Context, process func(event.Event) error) error {
	if ctx.Err() != nil {
		return nil
	}
	first := r.first
	r.first = false
	changed := first // the saved file tells a later reader which sessions are new
	var files []unread
	err := filepath.WalkDir(r.sessions, func(path string, d os.DirEntry, walkErr error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if os.IsNotExist(walkErr) {
			return nil
		}
		if walkErr != nil {
			r.warn("skipping unreadable Codex sessions path", "path", path, "error", walkErr)
			return nil
		}
		if d.IsDir() || !strings.HasSuffix(path, ".jsonl") {
			return nil
		}
		// Not d.Info(): Windows lists the size a file had when it was last
		// closed, and Codex keeps the file of a session open.
		info, err := os.Lstat(path)
		if err != nil {
			if !os.IsNotExist(err) {
				r.warn("inspecting Codex rollout", "path", path, "error", err)
			}
			return nil
		}
		cur, known := r.cursors[path]
		if first && !known {
			if state, ok := r.older(path); ok {
				r.cursors[path] = cursor{Offset: info.Size(), State: state}
			}
			return nil
		}
		if info.Size() < cur.Offset {
			// Rollout was rotated or truncated; restart from offset 0.
			cur = cursor{}
		} else if info.Size() == cur.Offset {
			return nil
		}
		file, err := readUnread(path, cur, r.root)
		if err != nil && !os.IsNotExist(err) {
			r.warn("reading Codex rollout", "path", path, "error", err)
		}
		if file.oversized > 0 {
			r.warn("Codex records too long to read were left out", "path", path, "records", file.oversized)
		}
		if len(file.lines) > 0 {
			files = append(files, file)
		}
		return nil
	})
	if r.deliver(ctx, files, process) {
		changed = true
	}
	if err != nil && ctx.Err() == nil {
		return fmt.Errorf("scanning Codex sessions: %w", err)
	}
	if changed && (len(files) > 0 || ctx.Err() == nil) {
		return r.save()
	}
	return nil
}

// older reads whose session a file from before the first scan is.
func (r *Reader) older(path string) (State, bool) {
	f, _, err := transcriptio.OpenRegularNoFollow(path)
	if err != nil {
		if !os.IsNotExist(err) {
			r.warn("opening Codex rollout", "path", path, "error", err)
		}
		return State{}, false
	}
	defer f.Close()
	line, err := transcriptio.ReadBoundedLine(bufio.NewReader(f), transcriptio.MaxLineBytes)
	if err != nil && err != io.EOF {
		r.warn("reading initial Codex rollout", "path", path, "error", err)
		return State{}, false
	}
	parser := Parser{Root: r.root}
	_, _ = parser.Feed(line)
	return parser.State, true
}

// deliver passes on the lines of all files in order of time: a subagent has a
// file of its own, and what it did comes before the end of the turn that
// waited for it. It reports whether any line was dealt with.
func (r *Reader) deliver(ctx context.Context, files []unread, process func(event.Event) error) (some bool) {
	files = slices.Clone(files)
	for len(files) > 0 && ctx.Err() == nil {
		next := 0
		for i := range files {
			if files[i].lines[0].at < files[next].lines[0].at {
				next = i
			}
		}
		file := &files[next]
		var failed bool
		for _, ev := range file.lines[0].events {
			if err := process(ev); err != nil {
				// Transient processing errors (e.g. SQLite busy) are retried
				// by the next scan, from the same line.
				r.warn("processing Codex rollout event; will retry", "path", file.path, "error", err)
				failed = true
				break
			}
		}
		if !failed {
			r.cursors[file.path] = file.lines[0].after
			file.lines = file.lines[1:]
			some = true
		}
		if failed || len(file.lines) == 0 {
			files = slices.Delete(files, next, next+1)
		}
	}
	return some
}
