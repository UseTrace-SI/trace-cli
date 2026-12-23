package testreport

import (
	"bytes"
	"compress/gzip"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strings"
)

// maxPacked bounds the stored results of one run.
const maxPacked = 8 << 20

// Map changes every name in the reports, for example to redact it. The same
// name is changed once, because most suites and files repeat.
func Map(reports []Report, change func(string) string) {
	known := map[string]string{}
	once := func(name string) string {
		changed, ok := known[name]
		if !ok {
			changed = change(name)
			known[name] = changed
		}
		return changed
	}
	for i := range reports {
		reports[i].Source = once(reports[i].Source)
		for j := range reports[i].Cases {
			c := &reports[i].Cases[j]
			c.Suite, c.Class, c.Name, c.File = once(c.Suite), once(c.Class), once(c.Name), once(c.File)
			for k, title := range c.Titles {
				c.Titles[k] = once(title)
			}
		}
	}
}

// InRepo turns the absolute paths of tests that ran in root into paths of
// the repository.
func InRepo(reports []Report, root string) {
	roots := []string{root}
	if resolved, err := filepath.EvalSymlinks(root); err == nil && resolved != root {
		roots = append(roots, resolved)
	}
	for i := range reports {
		for j := range reports[i].Cases {
			c := &reports[i].Cases[j]
			if !filepath.IsAbs(c.File) {
				continue
			}
			for _, root := range roots {
				if rel, err := filepath.Rel(root, c.File); err == nil && filepath.IsLocal(rel) {
					c.File, c.InRepo = filepath.ToSlash(rel), true
					break
				}
			}
		}
	}
}

// Pack turns reports into text to store.
func Pack(reports []Report) (string, error) {
	var b bytes.Buffer
	text := base64.NewEncoder(base64.StdEncoding, &b)
	packed := gzip.NewWriter(text)
	if err := json.NewEncoder(packed).Encode(reports); err != nil {
		return "", err
	}
	if err := errors.Join(packed.Close(), text.Close()); err != nil {
		return "", err
	}
	if b.Len() > maxPacked {
		return "", fmt.Errorf("its results take more than %d MiB", maxPacked>>20)
	}
	return b.String(), nil
}

// Unpack reads what Pack wrote. The text may come from another machine's
// export, so its size and its values are checked.
func Unpack(text string) ([]Report, error) {
	if text == "" {
		return nil, nil
	}
	r, err := gzip.NewReader(base64.NewDecoder(base64.StdEncoding, strings.NewReader(text)))
	if err != nil {
		return nil, fmt.Errorf("reading stored test results: %w", err)
	}
	data, err := io.ReadAll(io.LimitReader(r, MaxBytes+1))
	if err != nil {
		return nil, fmt.Errorf("reading stored test results: %w", err)
	}
	if len(data) > MaxBytes {
		return nil, errors.New("stored test results are too large")
	}
	var reports []Report
	if err := json.Unmarshal(data, &reports); err != nil {
		return nil, fmt.Errorf("reading stored test results: %w", err)
	}
	for _, report := range reports {
		for _, c := range report.Cases {
			if !slices.Contains([]Status{Passed, Failed, Skipped}, c.Status) {
				return nil, fmt.Errorf("stored test results have an unknown status %q", c.Status)
			}
		}
	}
	return reports, nil
}
