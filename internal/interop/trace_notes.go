package interop

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/UseTrace-SI/trace-cli/internal/notesig"
	"github.com/UseTrace-SI/trace-cli/internal/textutil"
)

// SourceTraceNotes names hints read from Trace's own notes (refs/notes/trace)
// in imported_attributions.
const SourceTraceNotes = "trace-notes"

// TraceNotesSchema names the note format inside metadata["dev.usetrace"].
const TraceNotesSchema = "trace.notes/v1"

// CarriedFromType is the related-resource type a carried Trace note gives
// each conversation; its URL is CarriedFromPrefix and the source commit.
const (
	CarriedFromType   = "trace.carried-from"
	CarriedFromPrefix = "trace://commit/"
	// EvidenceType marks a conversation whose lines are tied to the turn only
	// by when they changed; its URL is EvidencePrefix and the kind.
	EvidenceType   = "trace.evidence"
	EvidencePrefix = "trace://evidence/"
)

// HumanSession is the session recorded for human ranges of a Trace note,
// which name no conversation.
const HumanSession = "human"

type traceNote struct {
	VCS *struct {
		Type     string `json:"type"`
		Revision string `json:"revision"`
	} `json:"vcs"`
	Files []struct {
		Path          string `json:"path"`
		Conversations []struct {
			URL         string `json:"url"`
			Contributor *struct {
				Type    string `json:"type"`
				ModelID string `json:"model_id"`
			} `json:"contributor"`
			Ranges []struct {
				StartLine int `json:"start_line"`
				EndLine   int `json:"end_line"`
			} `json:"ranges"`
			Related []struct {
				Type string `json:"type"`
				URL  string `json:"url"`
			} `json:"related"`
		} `json:"conversations"`
	} `json:"files"`
	Metadata struct {
		Trace struct {
			Schema string `json:"schema"`
			Turns  map[string]struct {
				Agent  string `json:"agent"`
				Intent string `json:"intent"`
			} `json:"turns"`
		} `json:"dev.usetrace"`
	} `json:"metadata"`
}

// ParseVerifiedTraceNote is ParseTraceNote for a note whose signature is
// checked against trust first. A note whose signature does not match is
// rejected; an unsigned note or one signed by an unknown key is accepted,
// and every hint records that.
func ParseVerifiedTraceNote(commit string, note []byte, trust notesig.Trust) ([]Hint, error) {
	v := notesig.Verify(note, trust)
	if v.Status == notesig.Invalid {
		return nil, fmt.Errorf("invalid signature: %s", v.Reason)
	}
	hints, err := ParseTraceNote(commit, note)
	for i := range hints {
		hints[i].Signature, hints[i].Signer = string(v.Status), v.KeyID
	}
	return hints, err
}

// ParseTraceNote parses one Trace note (an Agent Trace record) attached to
// commit. A note written for another commit, for example one Git copied
// during a rewrite, is rejected because its line numbers describe that
// commit. Only ai and human ranges become hints; an ai range keeps its turn
// URL as the session, so equal turns from different notes stay distinct.
func ParseTraceNote(commit string, note []byte) ([]Hint, error) {
	var rec traceNote
	dec := json.NewDecoder(bytes.NewReader(note))
	if err := dec.Decode(&rec); err != nil {
		return nil, fmt.Errorf("parsing note: %w", err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("note has data after the record")
	}
	if rec.Metadata.Trace.Schema != TraceNotesSchema {
		return nil, fmt.Errorf("unsupported Trace note schema %q", rec.Metadata.Trace.Schema)
	}
	if rec.VCS == nil || rec.VCS.Type != "git" || !strings.EqualFold(rec.VCS.Revision, commit) {
		return nil, errors.New("note describes another commit")
	}
	var hints []Hint
	perPath := map[string]int{}
	for _, f := range rec.Files {
		if f.Path == "" {
			continue
		}
		for _, c := range f.Conversations {
			if c.Contributor == nil {
				continue
			}
			h := Hint{Source: SourceTraceNotes, Commit: commit, Path: f.Path, Contributor: c.Contributor.Type}
			switch c.Contributor.Type {
			case "ai":
				h.Model, h.Session = c.Contributor.ModelID, c.URL
				if strings.HasPrefix(c.URL, "trace://turn/") {
					turn := rec.Metadata.Trace.Turns[c.URL]
					// A note is untrusted input: the intent is made one
					// bounded line again.
					h.Tool, h.Intent = turn.Agent, textutil.Intent(turn.Intent)
				} else if c.URL == "" {
					for _, r := range c.Related {
						if r.Type == "git-ai.session" {
							h.Session = r.URL
						}
					}
				}
			case "human":
				h.Session = HumanSession
			default:
				continue
			}
			for _, r := range c.Related {
				if sha, ok := strings.CutPrefix(r.URL, CarriedFromPrefix); ok && r.Type == CarriedFromType && commitID(sha) {
					h.CarriedFrom = sha
				}
				if kind, ok := strings.CutPrefix(r.URL, EvidencePrefix); ok && r.Type == EvidenceType {
					h.Evidence = kind
				}
			}
			for _, r := range c.Ranges {
				if r.StartLine < 1 || r.EndLine < r.StartLine {
					continue
				}
				if len(hints) >= MaxHintsPerNote {
					return hints, nil
				}
				if perPath[f.Path] >= MaxHintsPerPath {
					break
				}
				perPath[f.Path]++
				h.StartLine, h.EndLine = r.StartLine, r.EndLine
				hints = append(hints, h)
			}
		}
	}
	return hints, nil
}

// commitID reports whether s is a full lowercase SHA-1 or SHA-256 object ID.
func commitID(s string) bool {
	if len(s) != 40 && len(s) != 64 {
		return false
	}
	for _, c := range s {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}
