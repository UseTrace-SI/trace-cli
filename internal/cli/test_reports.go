package cli

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/UseTrace-SI/trace-cli/internal/testreport"
)

// stdoutReport names the command's own output as a report.
const stdoutReport = "-"

// reportWatch finds the test reports that one run of a command writes. A
// report that was there before says nothing about this run.
type reportWatch struct {
	dir    string // where the command runs
	paths  []string
	output *reportOutput // nil unless its output is a report
	before map[string]fileStamp
	// reports are untracked files of dir that hold a report. They are no
	// input of the command, so they do not count as uncommitted changes.
	reports []string
}

type fileStamp struct {
	size     int64
	modified time.Time
}

// reportOutput keeps what a command prints, up to the size of a report.
type reportOutput struct {
	bytes.Buffer
	full bool
}

func (o *reportOutput) Write(p []byte) (int, error) {
	if o.full = o.full || o.Len()+len(p) > testreport.MaxBytes; !o.full {
		o.Buffer.Write(p)
	}
	return len(p), nil
}

func stamp(file string) (fileStamp, error) {
	info, err := os.Stat(file)
	if err != nil {
		return fileStamp{}, err
	}
	return fileStamp{info.Size(), info.ModTime()}, nil
}

func watchReports(dir string, paths []string) (*reportWatch, error) {
	w := &reportWatch{dir: dir, before: map[string]fileStamp{}}
	for _, path := range paths {
		if path == stdoutReport {
			w.output = &reportOutput{}
			continue
		}
		if path == "" {
			return nil, errors.New("--report needs a file, a directory or - for the command's output")
		}
		if !filepath.IsAbs(path) {
			path = filepath.Join(dir, path)
		}
		w.paths = append(w.paths, path)
		files, err := testreport.Files(path)
		if err != nil {
			return nil, err
		}
		for _, file := range files {
			if w.before[file], err = stamp(file); err != nil {
				return nil, err
			}
			if _, err := testreport.ReadFile(file, file); err == nil {
				w.note(file)
			}
		}
	}
	return w, nil
}

func (w *reportWatch) note(file string) {
	if rel, err := filepath.Rel(w.dir, file); err == nil && filepath.IsLocal(rel) {
		w.reports = append(w.reports, filepath.ToSlash(rel))
	}
}

// stdout also keeps the output when it is a report.
func (w *reportWatch) stdout(out io.Writer) io.Writer {
	if w.output == nil {
		return out
	}
	return io.MultiWriter(out, w.output)
}

// read returns the reports the run wrote. One that cannot be read spoils all
// of them: what it does not say could be a failure.
func (w *reportWatch) read() ([]testreport.Report, error) {
	var reports []testreport.Report
	if w.output != nil {
		if w.output.full {
			return nil, fmt.Errorf("the command's output is larger than %d MiB", testreport.MaxBytes>>20)
		}
		report, err := testreport.Read("output", &w.output.Buffer)
		if err != nil {
			return nil, fmt.Errorf("the command's output: %w", err)
		}
		reports = append(reports, *report)
	}
	for _, path := range w.paths {
		files, err := testreport.Files(path)
		if err != nil {
			return nil, err
		}
		found := false
		for _, file := range files {
			now, err := stamp(file)
			if err != nil {
				return nil, err
			}
			if old, ok := w.before[file]; ok && old == now {
				continue
			}
			name := filepath.Base(file)
			report, err := testreport.ReadFile(file, name)
			if errors.Is(err, testreport.ErrUnknown) && file != path {
				continue
			}
			if err != nil {
				return nil, fmt.Errorf("%s: %w", name, err)
			}
			w.note(file)
			found = true
			reports = append(reports, *report)
		}
		if !found {
			return nil, fmt.Errorf("the command wrote no test report to %s", filepath.Base(path))
		}
	}
	testreport.InRepo(reports, w.dir)
	return reports, nil
}

func describeCounts(n testreport.Counts) string {
	var parts []string
	for _, part := range []struct {
		n    int
		what string
	}{{n.Passed, "passed"}, {n.Failed, "failed"}, {n.Skipped, "skipped"}} {
		if part.n > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", part.n, part.what))
		}
	}
	if len(parts) == 0 {
		return "no single test"
	}
	return strings.Join(parts, ", ")
}
