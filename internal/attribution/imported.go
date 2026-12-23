package attribution

import (
	"strings"

	"github.com/UseTrace-SI/trace-cli/internal/gitx"
	"github.com/UseTrace-SI/trace-cli/internal/interop"
	"github.com/UseTrace-SI/trace-cli/internal/textutil"
)

// Notes selects imported Git notes and records that may explain lines
// Trace has no record of. Trace notes are consulted first, then git-ai
// notes, then Agent Trace records.
type Notes uint8

const (
	// TraceNotes are Trace's own notes (refs/notes/trace).
	TraceNotes Notes = 1 << iota
	// GitAINotes are git-ai authorship notes (refs/notes/ai).
	GitAINotes
	// AgentTraceRecords are Agent Trace records another tool wrote, read
	// by `trace import --from agent-trace`.
	AgentTraceRecords
	// Imported is every source `--with-imported` adds.
	Imported = GitAINotes | AgentTraceRecords
)

func (n Notes) sources() []string {
	var out []string
	if n&TraceNotes != 0 {
		out = append(out, interop.SourceTraceNotes)
	}
	if n&GitAINotes != 0 {
		out = append(out, interop.SourceGitAI)
	}
	if n&AgentTraceRecords != 0 {
		out = append(out, interop.SourceAgentTrace)
	}
	return out
}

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
	// Signature is a Trace note's signature status: valid (a trusted key
	// signed it), unknown-key or unsigned. Signer is the signing key's ID.
	Signature string `json:"signature,omitempty"`
	Signer    string `json:"signer,omitempty"`
	// CarriedFrom is the pull request commit a carried note took this line
	// from. A carried line is inferred: it was matched by content after a
	// squash or rebase merge, not recorded at this commit.
	CarriedFrom string `json:"carried_from,omitempty"`
	// Evidence is set when the note says the line was tied to the turn only by
	// when it changed: while a command or, more loosely, the turn was running.
	Evidence string `json:"evidence,omitempty"`
	// Intent is the turn's one-line intent, when the note carries it.
	Intent string `json:"intent,omitempty"`
}

// Intent is the one-line intent of the turn behind o: from its recorded
// prompt, or else from the Trace note the line was attributed by.
func (o Origin) Intent() string {
	if o.Prompt != "" {
		return textutil.Intent(o.Prompt)
	}
	if o.Imported != nil {
		return o.Imported.Intent
	}
	return ""
}

func canUseImported(v verdict) bool {
	return v.imported == nil && (v.kind == "unknown" || v.kind == "baseline") && v.message != messageExcludedOrigin
}

func importedOrigin(h *interop.Hint, line int) *ImportedOrigin {
	return &ImportedOrigin{Source: h.Source, Commit: h.Commit, Path: h.Path, Line: line,
		Contributor: h.Contributor, Tool: h.Tool, Model: h.Model, Session: h.Session, Signature: h.Signature, Signer: h.Signer, CarriedFrom: h.CarriedFrom, Evidence: h.Evidence, Intent: h.Intent}
}

func (r *resolver) importedAt(file commitFile, lines []int) ([]interop.LineHint, error) {
	if !r.pathAllowed(file.path) {
		return nil, nil
	}
	// The first source with an owner for a line explains it; a later source
	// can still mark it as covered by a conflicting note.
	var matches []interop.LineHint
	for _, source := range r.notes {
		found, err := interop.SourceHintsForLines(r.w.db, source, file.sha, file.path, lines)
		if err != nil {
			return nil, err
		}
		if matches == nil {
			matches = found
			continue
		}
		for i := range found {
			if matches[i].Hint == nil && found[i].Hint != nil {
				matches[i] = found[i]
			} else if found[i].Covered {
				matches[i].Covered = true
			}
		}
	}
	if len(matches) != 0 && !r.committedPathAllowed(file) {
		return nil, nil
	}
	return matches, nil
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
