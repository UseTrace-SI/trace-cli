package manifest

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/UseTrace-SI/trace-cli/internal/platform"
)

type capturePolicy struct {
	fileBytes, totalBytes, minFree int64
	excludes                       []string
}

func positiveLimit(name string, fallback int64) (int64, error) {
	value := os.Getenv(name)
	if value == "" {
		return fallback, nil
	}
	n, err := strconv.ParseInt(value, 10, 64)
	if err != nil || n <= 0 {
		return 0, fmt.Errorf("%s must be a positive byte count", name)
	}
	return n, nil
}

func loadPolicy(root string) (capturePolicy, error) {
	p := capturePolicy{}
	var err error
	if p.fileBytes, err = positiveLimit("TRACE_MAX_FILE_BYTES", 64<<20); err != nil {
		return p, err
	}
	if p.totalBytes, err = positiveLimit("TRACE_MAX_CAPTURE_BYTES", 512<<20); err != nil {
		return p, err
	}
	if p.minFree, err = positiveLimit("TRACE_MIN_FREE_BYTES", 64<<20); err != nil {
		return p, err
	}
	ignorePath := filepath.Join(root, ".traceignore")
	if info, statErr := os.Lstat(ignorePath); statErr == nil && (!info.Mode().IsRegular() || info.Size() > 65536) {
		return p, fmt.Errorf(".traceignore must be a regular file at most 64 KiB")
	} else if statErr != nil && !os.IsNotExist(statErr) {
		return p, statErr
	}
	f, err := os.Open(ignorePath)
	if os.IsNotExist(err) {
		return p, nil
	}
	if err != nil {
		return p, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, 65537))
	if err != nil {
		return p, err
	}
	p.excludes, err = parsePathExclusions(string(b))
	return p, err
}

func parsePathExclusions(text string) ([]string, error) {
	if len(text) > 65536 {
		return nil, fmt.Errorf(".traceignore exceeds 64 KiB")
	}
	var patterns []string
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.HasPrefix(line, "!") || strings.Contains(line, "**") {
			return nil, fmt.Errorf(".traceignore supports relative paths, directory prefixes and single-level globs; ! and ** are unsupported")
		}
		if _, err := path.Match(line, ""); err != nil {
			return nil, fmt.Errorf("invalid .traceignore pattern: %w", err)
		}
		patterns = append(patterns, strings.TrimPrefix(line, "/"))
	}
	return patterns, nil
}

func (p capturePolicy) excluded(rel string) bool {
	for _, pattern := range p.excludes {
		if strings.HasSuffix(pattern, "/") {
			base := strings.TrimSuffix(pattern, "/")
			if rel == base || strings.HasPrefix(rel, pattern) {
				return true
			}
		}
		if match, _ := path.Match(pattern, rel); match {
			return true
		}
		if !strings.Contains(pattern, "/") {
			for _, part := range strings.Split(rel, "/") {
				if match, _ := path.Match(pattern, part); match {
					return true
				}
			}
		}
	}
	return false
}

func (p capturePolicy) check(root string, size, total int64) error {
	if size > p.totalBytes-total {
		return fmt.Errorf("capture exceeds TRACE_MAX_CAPTURE_BYTES (%d)", p.totalBytes)
	}
	free, err := platform.FreeDiskSpace(root)
	if err != nil {
		return fmt.Errorf("checking capture disk space: %w", err)
	}
	if uint64(p.minFree) > free || uint64(size) > free-uint64(p.minFree) {
		return fmt.Errorf("capture paused: insufficient disk space above TRACE_MIN_FREE_BYTES (%d)", p.minFree)
	}
	return nil
}

// CaptureExcluded applies project capture policy. Built-in secret exclusions
// remain unconditional, even when a user changes .traceignore.
func CaptureExcluded(root, rel string) (bool, error) {
	p, err := loadPolicy(root)
	return Excluded(rel) || p.excluded(rel), err
}

// PathExclusions takes a snapshot of project exclusions and adds the policies
// supplied by callers inspecting Git history. Every policy is restrictive.
func PathExclusions(root string, additional ...string) (func(string) bool, error) {
	p, err := loadPolicy(root)
	if err != nil {
		return nil, err
	}
	return p.and(additional)
}

// CommittedExclusions is PathExclusions for policies from Git history alone.
// The project's files as they are now have no say in it.
func CommittedExclusions(policies ...string) (func(string) bool, error) {
	return capturePolicy{}.and(policies)
}

func (p capturePolicy) and(policies []string) (func(string) bool, error) {
	for _, content := range policies {
		patterns, err := parsePathExclusions(content)
		if err != nil {
			return nil, err
		}
		p.excludes = append(p.excludes, patterns...)
	}
	return func(path string) bool { return Excluded(path) || p.excluded(path) }, nil
}

var errGrew = errors.New("file grew beyond its capture limit")

type boundedFile struct {
	io.Reader
	remaining int64
	read      int64
}

func (r *boundedFile) Read(p []byte) (int, error) {
	if int64(len(p)) > r.remaining+1 {
		p = p[:r.remaining+1]
	}
	n, err := r.Reader.Read(p)
	r.remaining -= int64(n)
	r.read += int64(n)
	if r.remaining < 0 {
		return 0, errGrew
	}
	return n, err
}
