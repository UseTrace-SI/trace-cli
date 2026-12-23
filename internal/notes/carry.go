package notes

import (
	"fmt"
	"sort"
	"strings"

	"github.com/UseTrace-SI/trace-cli/internal/export"
	"github.com/UseTrace-SI/trace-cli/internal/gitx"
	"github.com/UseTrace-SI/trace-cli/internal/interop"
	"github.com/UseTrace-SI/trace-cli/internal/notesig"
)

// Statuses only carry reports.
const (
	// Reachable: the pull request's commits are in the target's history, so
	// their own notes already explain its lines (a merge commit or a
	// fast-forward); nothing is carried.
	Reachable Status = "reachable"
	// MergeCommit: the target is a merge commit that does not contain the
	// pull request; carry writes notes only for single-parent commits.
	MergeCommit Status = "merge-commit"
)

// Confidence is the confidence a carried note records: its lines were
// matched by content, never recorded at the target commit.
const Confidence = "inferred"

// CarryOptions selects the pull request a carry reads from.
type CarryOptions struct {
	// Base and Head bound the pull request's commits (Base..Head), as full
	// object IDs.
	Base, Head string
	// Trust decides which source notes are trusted.
	Trust notesig.Trust
	// IncludeUnverified also carries ranges from unsigned notes and notes
	// signed by untrusted keys. A note built from them is left unsigned, so
	// a carry never makes a range look more trusted than its source.
	IncludeUnverified bool
	Force, DryRun     bool
}

// CarryResult is the outcome for one target commit.
type CarryResult struct {
	Commit string `json:"commit"`
	Status Status `json:"status"`
	// Lines counts the target's lines the note explains.
	Lines int `json:"lines,omitempty"`
	// Sources lists the pull request commits whose notes supplied ranges.
	Sources []string       `json:"sources,omitempty"`
	KeyID   string         `json:"key_id,omitempty"`
	Record  *export.Record `json:"record,omitempty"`
	Body    []byte         `json:"-"`
}

// SkippedNote is a pull request commit whose note carry did not use.
type SkippedNote struct {
	Commit string `json:"commit"`
	Reason string `json:"reason"`
}

// Carrier carries notes from one pull request onto commits a hosting
// service made from it: a squash commit, or the commits of a rebase merge.
type Carrier struct {
	root    string
	opts    CarryOptions
	notes   map[string][]interop.Hint
	sources map[string][]*interop.Hint
	skipped map[string]string
}

// NewCarrier prepares a carry from the pull request opts.Base..opts.Head.
func NewCarrier(root string, opts CarryOptions) (*Carrier, error) {
	if !gitx.ValidSHA(opts.Base) || !gitx.ValidSHA(opts.Head) {
		return nil, fmt.Errorf("invalid pull request range")
	}
	if !gitx.IsAncestor(root, opts.Base, opts.Head) {
		return nil, fmt.Errorf("%s is not an ancestor of %s", short(opts.Base), short(opts.Head))
	}
	return &Carrier{root: root, opts: opts, notes: map[string][]interop.Hint{},
		sources: map[string][]*interop.Hint{}, skipped: map[string]string{}}, nil
}

// Skipped lists source notes that were not used, by commit.
func (c *Carrier) Skipped() []SkippedNote {
	out := make([]SkippedNote, 0, len(c.skipped))
	for sha, reason := range c.skipped {
		out = append(out, SkippedNote{sha, reason})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Commit < out[j].Commit })
	return out
}

func short(sha string) string { return sha[:min(8, len(sha))] }

// noteHints returns the usable hints of one pull request commit's note.
func (c *Carrier) noteHints(sha string) ([]interop.Hint, error) {
	if hints, ok := c.notes[sha]; ok {
		return hints, nil
	}
	c.notes[sha] = nil
	body, _, ok, err := gitx.ReadAnyNote(c.root, sha)
	if err != nil || !ok {
		return nil, err
	}
	hints, err := interop.ParseVerifiedTraceNote(sha, body, c.opts.Trust)
	if err != nil {
		c.skipped[sha] = err.Error()
		return nil, nil
	}
	if len(hints) > 0 && hints[0].Signature != string(notesig.Valid) && !c.opts.IncludeUnverified {
		reason := "unsigned"
		if hints[0].Signature == string(notesig.UnknownKey) {
			reason = "signed by untrusted key " + hints[0].Signer
		}
		c.skipped[sha] = reason
		return nil, nil
	}
	c.notes[sha] = hints
	return hints, nil
}

// sourceLines attributes each line of path in Head: the hint of the pull
// request commit that last changed it, or nil. A line two hints with
// different owners cover stays unexplained.
func (c *Carrier) sourceLines(path string) ([]*interop.Hint, error) {
	if out, ok := c.sources[path]; ok {
		return out, nil
	}
	c.sources[path] = nil
	blamed, err := gitx.BlameRange(c.root, c.opts.Base, c.opts.Head, path)
	if err != nil {
		return nil, err
	}
	out := make([]*interop.Hint, len(blamed))
	// No note line past the highest one blame asks for matters.
	limit := 0
	for _, b := range blamed {
		limit = max(limit, b.Line)
	}
	type location struct{ commit, path string }
	owners := map[location][]*interop.Hint{}
	for i, b := range blamed {
		if b.Commit == "" {
			continue
		}
		at := location{b.Commit, b.Path}
		perLine, seen := owners[at]
		if !seen {
			hints, err := c.noteHints(b.Commit)
			if err != nil {
				return nil, err
			}
			perLine = ownersByLine(hints, b.Path, limit)
			owners[at] = perLine
		}
		if b.Line <= len(perLine) {
			out[i] = perLine[b.Line-1]
		}
	}
	c.sources[path] = out
	return out, nil
}

var conflict = &interop.Hint{}

// ownersByLine lists, per line of path up to limit, the one hint that
// covers it.
func ownersByLine(hints []interop.Hint, path string, limit int) []*interop.Hint {
	last := 0
	for _, h := range hints {
		if h.Path == path && h.EndLine > last {
			last = h.EndLine
		}
	}
	last = min(last, limit)
	out := make([]*interop.Hint, last)
	for i := range hints {
		h := &hints[i]
		if h.Path != path {
			continue
		}
		for line := h.StartLine; line <= h.EndLine && line <= last; line++ {
			switch prev := out[line-1]; {
			case prev == nil:
				out[line-1] = h
			case prev != conflict && !sameOwner(prev, h):
				out[line-1] = conflict
			}
		}
	}
	for i, h := range out {
		if h == conflict {
			out[i] = nil
		}
	}
	return out
}

func sameOwner(a, b *interop.Hint) bool {
	return a.Contributor == b.Contributor && a.Tool == b.Tool && a.Model == b.Model && a.Session == b.Session && a.Evidence == b.Evidence
}

// Carry writes target's note from the pull request's notes.
func (c *Carrier) Carry(target string) (CarryResult, error) {
	res := CarryResult{Commit: target}
	if !gitx.ValidSHA(target) {
		return res, fmt.Errorf("invalid commit %q", target)
	}
	if gitx.IsAncestor(c.root, target, c.opts.Head) || gitx.IsAncestor(c.root, c.opts.Head, target) {
		res.Status = Reachable
		return res, nil
	}
	parents, err := gitx.Parents(c.root, target)
	if err != nil {
		return res, err
	}
	if len(parents) > 1 {
		res.Status = MergeCommit
		return res, nil
	}
	if !c.opts.Force {
		if _, exists, err := gitx.ReadNote(c.root, target); err != nil {
			return res, err
		} else if exists {
			res.Status = Exists
			return res, nil
		}
	}
	rec, used, unverified, lines, err := c.build(target)
	if err != nil {
		return res, err
	}
	res.Lines, res.Sources = lines, used
	if !hasAI(rec) {
		res.Status = NoAgent
		return res, nil
	}
	body, err := Encode(rec)
	if err != nil {
		return res, err
	}
	if !withinLimits(rec) || len(body) > gitx.MaxNoteBytes {
		res.Status = TooLarge
		return res, nil
	}
	if !unverified {
		var sig *notesig.Signature
		if body, sig, err = sign(body, c.opts.DryRun); err != nil {
			return res, err
		}
		if sig != nil {
			res.KeyID = sig.KeyID
			rec.Metadata["dev.usetrace"].(map[string]any)["signature"] = *sig
		}
		if len(body) > gitx.MaxNoteBytes {
			res.Status = TooLarge
			return res, nil
		}
	}
	res.Record, res.Body = &rec, body
	if c.opts.DryRun {
		res.Status = WouldWrite
		return res, nil
	}
	if err := gitx.WriteNote(c.root, target, body, c.opts.Force); err != nil {
		return res, fmt.Errorf("commit %s: %w", target, err)
	}
	res.Status = Written
	return res, nil
}

func hasAI(rec export.Record) bool {
	for _, f := range rec.Files {
		for _, c := range f.Conversations {
			if c.Contributor != nil && c.Contributor.Type == "ai" {
				return true
			}
		}
	}
	return false
}

type carriedOwner struct {
	contributor, tool, model, session, from, evidence string
}

// build maps every line target added to the pull request head and takes
// the attribution of the commit that wrote it there.
func (c *Carrier) build(target string) (rec export.Record, used []string, unverified bool, total int, err error) {
	at, err := export.CommitTime(c.root, target)
	if err != nil {
		return rec, nil, false, 0, err
	}
	changes, err := gitx.ChangedPaths(c.root, target)
	if err != nil {
		return rec, nil, false, 0, err
	}
	turns := map[string]map[string]any{}
	sources := map[string]bool{}
	var files []export.File
	for _, ch := range changes {
		if ch.Status == 'D' || !export.Exportable(c.root, ch.Path) {
			continue
		}
		added, err := export.AddedLines(c.root, target, ch.OldPath, ch.Path)
		if err != nil || len(added) == 0 {
			if err != nil {
				return rec, nil, false, 0, err
			}
			continue
		}
		headBlob, ok, err := gitx.BlobAt(c.root, c.opts.Head, ch.Path)
		if err != nil {
			return rec, nil, false, 0, err
		}
		if !ok {
			continue
		}
		targetBlob, ok, err := gitx.BlobAt(c.root, target, ch.Path)
		if err != nil || !ok {
			if err == nil {
				err = fmt.Errorf("%s has no %s", short(target), ch.Path)
			}
			return rec, nil, false, 0, err
		}
		n, err := gitx.CountLines(c.root, targetBlob)
		if err != nil {
			return rec, nil, false, 0, err
		}
		toHead, err := gitx.LineMap(c.root, headBlob, targetBlob, n)
		if err != nil {
			return rec, nil, false, 0, err
		}
		src, err := c.sourceLines(ch.Path)
		if err != nil {
			return rec, nil, false, 0, err
		}
		file := export.File{Path: ch.Path}
		index := map[carriedOwner]int{}
		for _, line := range added {
			if line < 1 || line > n {
				continue
			}
			h := toHead[line-1]
			if h < 1 || h > len(src) || src[h-1] == nil {
				continue
			}
			hint := src[h-1]
			key := carriedOwner{hint.Contributor, hint.Tool, hint.Model, hint.Session, hint.Commit, hint.Evidence}
			i, seen := index[key]
			if !seen {
				file.Conversations = append(file.Conversations, conversation(key))
				i = len(file.Conversations) - 1
				index[key] = i
				if strings.HasPrefix(key.session, "trace://turn/") && key.tool != "" {
					turns[key.session] = map[string]any{"agent": key.tool}
					// An intent the source note published travels with it.
					if hint.Intent != "" {
						turns[key.session]["intent"] = hint.Intent
					}
				}
			}
			conv := &file.Conversations[i]
			if k := len(conv.Ranges); k > 0 && conv.Ranges[k-1].EndLine == line-1 {
				conv.Ranges[k-1].EndLine = line
			} else {
				conv.Ranges = append(conv.Ranges, export.Range{StartLine: line, EndLine: line})
			}
			sources[hint.Commit] = true
			if hint.Signature != string(notesig.Valid) {
				unverified = true
			}
			total++
		}
		if len(file.Conversations) > 0 {
			files = append(files, file)
		}
	}
	for sha := range sources {
		used = append(used, sha)
	}
	sort.Strings(used)
	meta := map[string]any{"schema": Schema, "scope": "carry",
		"carried": map[string]any{"base": c.opts.Base, "head": c.opts.Head, "sources": used, "confidence": Confidence}}
	if len(turns) > 0 {
		meta["turns"] = turns
	}
	rec, err = export.NewRecord(target, at, files, meta)
	return rec, used, unverified, total, err
}

func conversation(k carriedOwner) export.Conversation {
	c := export.Conversation{Contributor: &export.Contributor{Type: k.contributor, ModelID: k.model}, Ranges: []export.Range{}}
	switch {
	case k.contributor == "human":
	case strings.HasPrefix(k.session, "trace://turn/"):
		c.URL = k.session
	case k.session != "":
		c.Related = append(c.Related, export.Related{Type: "git-ai.session", URL: k.session})
	}
	c.Related = append(c.Related, export.Related{Type: interop.CarriedFromType, URL: interop.CarriedFromPrefix + k.from})
	if k.evidence != "" {
		c.Related = append(c.Related, export.Related{Type: interop.EvidenceType, URL: interop.EvidencePrefix + k.evidence})
	}
	return c
}
