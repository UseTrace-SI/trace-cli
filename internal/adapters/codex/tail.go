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
	"strings"
	"time"

	"github.com/UseTrace-SI/trace-cli/internal/adapters/transcriptio"
	"github.com/UseTrace-SI/trace-cli/internal/event"
	"github.com/UseTrace-SI/trace-cli/internal/platform"
)

type cursor struct {
	Offset    int64  `json:"offset"`
	SessionID string `json:"session_id"`
	Active    bool   `json:"active"`
}

// pollInterval is the delay between Codex rollout scans (overridden in tests).
var pollInterval = time.Second

func Run(ctx context.Context, root, sessionsDir string, process func(event.Event) error) error {
	return RunWithLogger(ctx, root, sessionsDir, nil, process)
}

func RunWithLogger(ctx context.Context, root, sessionsDir string, logger *slog.Logger, process func(event.Event) error) error {
	statePath := filepath.Join(root, ".trace", "codex-offsets.json")
	cursors := map[string]cursor{}
	data, err := os.ReadFile(statePath)
	fresh := os.IsNotExist(err)
	if err != nil && !fresh {
		return fmt.Errorf("reading Codex offsets: %w", err)
	}
	if len(data) > 0 {
		if err := json.Unmarshal(data, &cursors); err != nil {
			return fmt.Errorf("parsing Codex offsets: %w", err)
		}
	}
	warn := func(msg string, args ...any) {
		if logger != nil {
			logger.Warn(msg, args...)
		}
	}
	flushCursors := func() error {
		b, err := json.Marshal(cursors)
		if err != nil {
			return err
		}
		tmp, err := os.CreateTemp(filepath.Dir(statePath), ".codex-offsets-*")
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
		return platform.ReplaceFile(tmp.Name(), statePath)
	}
	scan := func() error {
		if ctx.Err() != nil {
			return nil
		}
		dirty := false
		err := filepath.WalkDir(sessionsDir, func(path string, d os.DirEntry, walkErr error) error {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if os.IsNotExist(walkErr) {
				return nil
			}
			if walkErr != nil {
				warn("skipping unreadable Codex sessions path", "path", path, "error", walkErr)
				return nil
			}
			if d.IsDir() || !strings.HasSuffix(path, ".jsonl") {
				return nil
			}
			info, err := d.Info()
			if err != nil {
				if !os.IsNotExist(err) {
					warn("inspecting Codex rollout", "path", path, "error", err)
				}
				return nil
			}
			cur, known := cursors[path]
			if fresh && !known {
				f, _, err := transcriptio.OpenRegularNoFollow(path)
				if err != nil {
					if !os.IsNotExist(err) {
						warn("opening Codex rollout", "path", path, "error", err)
					}
					return nil
				}
				line, err := transcriptio.ReadBoundedLine(bufio.NewReader(f), transcriptio.MaxLineBytes)
				f.Close()
				if err != nil && err != io.EOF {
					warn("reading initial Codex rollout", "path", path, "error", err)
					return nil
				}
				parser := Parser{Root: root}
				_, _ = parser.Feed(line)
				cursors[path] = cursor{Offset: info.Size(), SessionID: parser.SessionID, Active: parser.Active}
				dirty = true
				return nil
			}
			if info.Size() < cur.Offset {
				// Rollout was rotated or truncated; restart from offset 0.
				cur = cursor{}
			} else if info.Size() == cur.Offset {
				return nil
			}
			f, _, err := transcriptio.OpenRegularNoFollow(path)
			if err != nil {
				if !os.IsNotExist(err) {
					warn("opening Codex rollout", "path", path, "error", err)
				}
				return nil
			}
			defer f.Close()
			if _, err := f.Seek(cur.Offset, io.SeekStart); err != nil {
				warn("seeking Codex rollout", "path", path, "error", err)
				return nil
			}
			reader := bufio.NewReader(f)
			parser := Parser{Root: root, SessionID: cur.SessionID, Active: cur.Active}
			for {
				if ctx.Err() != nil {
					break
				}
				line, err := transcriptio.ReadBoundedLine(reader, transcriptio.MaxLineBytes)
				if err == io.EOF {
					break
				}
				if err != nil {
					warn("reading Codex rollout", "path", path, "error", err)
					break
				}
				prevSessionID, prevActive := parser.SessionID, parser.Active
				events, feedErr := parser.Feed(line)
				if feedErr == nil {
					failed := false
					for _, ev := range events {
						if procErr := process(ev); procErr != nil {
							// Transient processing errors (e.g. SQLite busy) are
							// retried on the next tick without advancing offset.
							warn("processing Codex rollout event; will retry", "path", path, "error", procErr)
							parser.SessionID, parser.Active = prevSessionID, prevActive
							failed = true
							break
						}
					}
					if failed {
						break
					}
				}
				cur.Offset += int64(len(line))
			}
			cur.SessionID = parser.SessionID
			cur.Active = parser.Active
			if prev, exists := cursors[path]; !exists || prev != cur {
				dirty = true
			}
			cursors[path] = cur
			return nil
		})
		if err != nil && ctx.Err() == nil {
			return fmt.Errorf("scanning Codex sessions: %w", err)
		}
		if ctx.Err() != nil {
			if dirty {
				if flushErr := flushCursors(); flushErr != nil {
					return flushErr
				}
			}
			return nil
		}
		return flushCursors()
	}
	if err := scan(); err != nil {
		warn("initial Codex rollout scan failed; will retry", "error", err)
	}
	fresh = false
	ticker := time.NewTicker(pollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			if err := scan(); err != nil {
				warn("Codex rollout scan failed; will retry", "error", err)
			}
		}
	}
}
