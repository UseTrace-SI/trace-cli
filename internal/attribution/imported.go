package attribution

import (
	"strings"

	"github.com/UseTrace-SI/trace-cli/internal/gitx"
	"github.com/UseTrace-SI/trace-cli/internal/interop"
)

// ImportedOrigin is evidence from a local Git note at the given location.
// It carries no Trace turn, checkpoint or confidence rating.
type ImportedOrigin struct {
	Source      string `json:"source"`
	Commit      string `json:"commit"`
	Path        string `json:"path"`
	Line        int    `json:"line"`
	Contributor string `json:"contributor"`
	Tool        string `json:"tool,omitempty"`
	Model       string `json:"model,omitempty"`
	Session     string `json:"session"`
}

func canUseImported(v verdict) bool {
	return v.imported == nil && (v.kind == "unknown" || v.kind == "baseline") && v.message != messageExcludedOrigin
}

func importedOrigin(h *interop.Hint, line int) *ImportedOrigin {
	return &ImportedOrigin{Source: interop.SourceGitAI, Commit: h.Commit, Path: h.Path, Line: line,
		Contributor: h.Contributor, Tool: h.Tool, Model: h.Model, Session: h.Session}
}

func (r *resolver) importedAt(file commitFile, lines []int) ([]interop.LineHint, error) {
	if !r.pathAllowed(file.path) {
		return nil, nil
	}
	matches, err := interop.HintsForLines(r.w.db, file.sha, file.path, lines)
	if err == nil && len(matches) != 0 && !r.committedPathAllowed(file) {
		return nil, nil
	}
	return matches, err
}

func (r *resolver) importedAtRevision(file commitFile, lines []int, out []verdict) error {
	var selected []int
	for i, v := range out {
		if canUseImported(v) {
			selected = append(selected, lines[i])
		}
	}
	if len(selected) == 0 {
		return nil
	}
	matches, err := r.importedAt(file, selected)
	if err != nil {
		return err
	}
	covered := make([]bool, len(out))
	next := 0
	if len(matches) > 0 {
		for i := range out {
			if !canUseImported(out[i]) {
				continue
			}
			match := matches[next]
			next++
			covered[i] = match.Covered
			if match.Hint != nil {
				out[i].imported = importedOrigin(match.Hint, lines[i])
			}
		}
	}
	for i, v := range out {
		if canUseImported(v) && !covered[i] {
			blamed, ok := r.blame(file.sha, file.path)
			text, readable := r.content(file.sha, file.path)
			if ok && readable {
				return r.importedFromBlame(blamed, splitLines(text), lines, out, covered)
			}
			break
		}
	}
	return nil
}

func (r *resolver) importedFromBlame(blamed []gitx.BlameLine, current []string, lines []int, out []verdict, covered []bool) error {
	if len(blamed) != len(current) {
		return nil
	}
	groups := map[commitFile][]locatedLine{}
	for i, line := range lines {
		if !canUseImported(out[i]) || (covered != nil && covered[i]) || line < 1 || line > len(blamed) {
			continue
		}
		b := blamed[line-1]
		if b.Commit != "" {
			file := commitFile{b.Commit, b.Path}
			groups[file] = append(groups[file], locatedLine{index: i, line: b.Line})
		}
	}
	for _, file := range sortedCommitFiles(groups) {
		group := groups[file]
		positions := make([]int, len(group))
		for i, at := range group {
			positions[i] = at.line
		}
		matches, err := r.importedAt(file, positions)
		if err != nil {
			return err
		}
		if len(matches) == 0 {
			continue
		}
		text, readable := r.content(file.sha, file.path)
		if !readable {
			continue
		}
		original := splitLines(text)
		for i, match := range matches {
			at := group[i]
			// Verify the captured line against the Git blob in case Git applied
			// a clean filter while preparing the working file for blame.
			if match.Hint != nil && at.line >= 1 && at.line <= len(original) && sameLine(current[lines[at.index]-1], original[at.line-1]) {
				out[at.index].imported = importedOrigin(match.Hint, at.line)
			}
		}
	}
	return nil
}

// sameLine compares a working-tree line with a committed one. A checkout with
// core.autocrlf or an eol attribute ends lines with CRLF while the blob has
// LF; that conversion is the only difference ignored.
func sameLine(working, committed string) bool {
	return strings.TrimSuffix(working, "\r") == strings.TrimSuffix(committed, "\r")
}
