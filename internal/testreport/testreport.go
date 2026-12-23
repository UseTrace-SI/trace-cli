// Package testreport reads the files test runners write: which tests ran and
// how each one ended. It keeps names and outcomes, never a test's output or
// failure text.
package testreport

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// Status is how one test ended.
type Status string

// Statuses.
const (
	Passed Status = "passed"
	// Failed includes an error, and a test that started and never finished.
	Failed Status = "failed"
	// Skipped tests, planned ones and those that failed as expected prove
	// nothing.
	Skipped Status = "skipped"
)

// Formats.
const (
	Go    = "go"    // go test -json, also as saved by gotestsum
	JUnit = "junit" // JUnit XML
	Jest  = "jest"  // Jest and Vitest JSON
	Mocha = "mocha" // Mocha JSON
)

// Case is one result as the runner named it.
type Case struct {
	// Suite is a Go import path or the innermost JUnit suite.
	Suite string `json:"suite,omitempty"`
	// Class is JUnit's classname: a module and class, a package or a file.
	Class string `json:"class,omitempty"`
	// Name is empty when the result is for the whole suite or file.
	Name string `json:"name,omitempty"`
	// Titles are the suites and the title of a JavaScript test, outermost
	// first, when the format keeps them apart.
	Titles []string `json:"titles,omitempty"`
	// File is as reported: absolute, or relative to where the tests ran.
	// InRepo is set when it is a path of the repository instead.
	File   string `json:"file,omitempty"`
	InRepo bool   `json:"in_repo,omitempty"`
	Status Status `json:"status"`
	MS     int64  `json:"ms,omitempty"`
	// Why explains a whole suite's failure. It is never text of the report.
	Why string `json:"why,omitempty"`
}

// Whole reports a result for a package or file instead of one test.
func (c Case) Whole() bool { return c.Name == "" && len(c.Titles) == 0 }

// Report is one file of results.
type Report struct {
	Format string `json:"format"`
	Source string `json:"source,omitempty"` // the name of the file
	Cases  []Case `json:"cases"`
}

// Reasons for a whole suite's failure.
const (
	whyBuild      = "it did not build"
	whyUnfinished = "it did not finish"
	whyLoad       = "it could not be loaded"
	whyOutside    = "it failed outside its tests"
)

// Limits of one read. A report beyond them is refused, because a result that
// was not read could be a failure.
const (
	MaxBytes     = 64 << 20
	maxCases     = 100_000
	maxReports   = 500
	maxNameBytes = 4096
	// maxNesting bounds suites inside suites: a report can come from code
	// nobody has reviewed yet, and each test repeats the names above it.
	maxNesting = 64
)

// ErrUnknown means that a file is no report of a supported format.
var ErrUnknown = errors.New("not a test report in a format Trace reads (go test -json, JUnit XML, Jest, Vitest or Mocha JSON)")

// Read reads one report. A damaged or cut-off report is an error.
func Read(name string, r io.Reader) (*Report, error) {
	data, err := io.ReadAll(io.LimitReader(r, MaxBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > MaxBytes {
		return nil, fmt.Errorf("it is larger than %d MiB", MaxBytes>>20)
	}
	report := &Report{Source: name}
	add := func(c Case) error {
		if len(report.Cases) == maxCases {
			return fmt.Errorf("it has more than %d results", maxCases)
		}
		for _, text := range append([]string{c.Suite, c.Class, c.Name, c.File}, c.Titles...) {
			if len(text) > maxNameBytes {
				return fmt.Errorf("a name in it is longer than %d bytes", maxNameBytes)
			}
		}
		report.Cases = append(report.Cases, c)
		return nil
	}
	text := bytes.TrimPrefix(bytes.TrimSpace(data), []byte("\xef\xbb\xbf"))
	switch {
	case bytes.HasPrefix(text, []byte("<")):
		report.Format, err = JUnit, readJUnit(text, add)
	case isGoStream(text):
		report.Format, err = Go, readGo(text, add)
	case bytes.HasPrefix(text, []byte("{")):
		report.Format, err = readJavaScript(text, add)
	default:
		err = ErrUnknown
	}
	if err != nil {
		return nil, err
	}
	return report, nil
}

// Files lists what may be a report at path: the file itself, or the XML and
// JSON files of a directory. A missing path has none.
func Files(path string) ([]string, error) {
	info, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil || !info.IsDir() {
		return []string{path}, err
	}
	var files []string
	err = filepath.WalkDir(path, func(file string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !entry.Type().IsRegular() {
			return nil // a link could lead out of the directory
		}
		switch strings.ToLower(filepath.Ext(file)) {
		case ".xml", ".json", ".jsonl", ".ndjson":
			if files = append(files, file); len(files) > maxReports {
				return fmt.Errorf("%s has more than %d files that may be reports", filepath.Base(path), maxReports)
			}
		}
		return nil
	})
	return files, err
}

// ReadFile reads the report in a file and calls it name.
func ReadFile(file, name string) (*Report, error) {
	f, err := os.Open(file)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return Read(name, f)
}

// ReadPath reads one report, or every report of a directory. Other XML and
// JSON files there are left alone. A damaged report is an error, because
// what it does not say could be a failure.
func ReadPath(path string) ([]Report, error) {
	if _, err := os.Stat(path); err != nil {
		return nil, err
	}
	files, err := Files(path)
	if err != nil {
		return nil, err
	}
	var reports []Report
	for _, file := range files {
		name, err := filepath.Rel(path, file)
		if err != nil || name == "." {
			name = filepath.Base(file)
		}
		report, err := ReadFile(file, filepath.ToSlash(name))
		if errors.Is(err, ErrUnknown) && file != path {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("%s: %w", filepath.ToSlash(name), err)
		}
		reports = append(reports, *report)
	}
	return reports, nil
}

// lines calls f with each line of data.
func lines(data []byte, f func([]byte) error) error {
	r := bufio.NewReaderSize(bytes.NewReader(data), 64<<10)
	for {
		line, err := r.ReadBytes('\n')
		if len(line) > 0 {
			if err := f(bytes.TrimSpace(line)); err != nil {
				return err
			}
		}
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

// Counts are the results of single tests.
type Counts struct {
	Passed  int `json:"passed"`
	Failed  int `json:"failed"`
	Skipped int `json:"skipped"`
	// Suites are results for a whole package or file.
	Suites int `json:"suites"`
}

// Count adds up reports.
func Count(reports []Report) (n Counts) {
	for _, report := range reports {
		for _, c := range report.Cases {
			switch {
			case c.Whole():
				n.Suites++
			case c.Status == Passed:
				n.Passed++
			case c.Status == Failed:
				n.Failed++
			default:
				n.Skipped++
			}
		}
	}
	return n
}
