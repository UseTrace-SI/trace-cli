// Package notes writes Trace attribution to Git notes so that it travels
// with the repository. See docs/notes-design.md.
package notes

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/UseTrace-SI/trace-cli/internal/attribution"
	"github.com/UseTrace-SI/trace-cli/internal/blob"
	"github.com/UseTrace-SI/trace-cli/internal/export"
	"github.com/UseTrace-SI/trace-cli/internal/gitx"
	"github.com/UseTrace-SI/trace-cli/internal/interop"
	"github.com/UseTrace-SI/trace-cli/internal/notesig"
	"github.com/UseTrace-SI/trace-cli/internal/redact"
	"github.com/UseTrace-SI/trace-cli/internal/textutil"
)

// Schema names the note format inside metadata["dev.usetrace"].
const Schema = interop.TraceNotesSchema

// Range limits per note, the same as the git-ai notes reader accepts.
const (
	MaxRanges        = 20000
	MaxRangesPerPath = 2000
)

// Status says what happened to one commit's note.
type Status string

const (
	Written    Status = "written"
	WouldWrite Status = "would-write"
	Exists     Status = "exists"
	NoAgent    Status = "no-agent-lines"
	TooLarge   Status = "too-large"
)

// Result is the outcome for one commit.
type Result struct {
	Commit string         `json:"commit"`
	Status Status         `json:"status"`
	Record *export.Record `json:"record,omitempty"`
	// Body is the signed note as written, or as it would be written.
	Body []byte `json:"-"`
	// KeyID names the key that signed the note.
	KeyID string `json:"key_id,omitempty"`
}

// WriteOptions configures how WriteWithOptions builds and attaches a note.
type WriteOptions struct {
	Force        bool
	DryRun       bool
	IncludeHuman bool
}

// Build returns the note record for commit sha: the Agent Trace record of
// the lines the commit introduced. ok is false when no line came from an
// agent; such commits get no note. The record carries line ranges,
// contributor types, models, turn IDs and agent names, never prompt or
// response text.
func Build(db attribution.Querier, blobs *blob.Store, root, sha string) (rec export.Record, ok bool, err error) {
	return build(db, blobs, root, sha, false)
}

func build(db attribution.Querier, blobs *blob.Store, root, sha string, includeHuman bool) (rec export.Record, ok bool, err error) {
	rec, err = export.CommitRecord(db, blobs, root, sha)
	if err != nil {
		return export.Record{}, false, err
	}
	for _, f := range rec.Files {
		for _, c := range f.Conversations {
			if c.Contributor == nil || len(c.Ranges) == 0 {
				continue
			}
			if c.Contributor.Type == "ai" || c.Contributor.Type == "mixed" {
				ok = true
			} else if includeHuman {
				ok = true
			}
		}
	}
	if rec.Metadata == nil {
		rec.Metadata = map[string]any{}
	}
	meta, _ := rec.Metadata["dev.usetrace"].(map[string]any)
	if meta == nil {
		meta = map[string]any{}
	}
	meta["schema"] = Schema
	rec.Metadata["dev.usetrace"] = meta
	if err := addUsage(db, meta); err != nil {
		return export.Record{}, false, err
	}
	if IntentEnabled(root) {
		if err := addIntents(db, meta); err != nil {
			return export.Record{}, false, err
		}
	}
	return rec, ok, nil
}

// intentMarker opts a repository in to intents in notes.
const intentMarker = "notes-intent"

// IntentEnabled reports whether notes carry each turn's one-line intent.
func IntentEnabled(root string) bool {
	_, err := os.Stat(filepath.Join(root, ".trace", intentMarker))
	return err == nil
}

// SetIntent turns intents in notes on or off. Notes already written keep
// what they carry.
func SetIntent(root string, on bool) error {
	p := filepath.Join(root, ".trace", intentMarker)
	if !on {
		if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
		return err
	}
	return os.WriteFile(p, []byte("1\n"), 0600)
}

// addIntents adds the one-line intent (textutil.Intent of the redacted
// prompt) to each recorded turn the note names.
func addIntents(db attribution.Querier, meta map[string]any) error {
	turns, _ := meta["turns"].(map[string]map[string]any)
	for url, turn := range turns {
		id, ok := strings.CutPrefix(url, "trace://turn/")
		if !ok {
			continue
		}
		var prompt string
		err := db.QueryRow(`SELECT COALESCE(prompt,'') FROM turns WHERE id=?`, id).Scan(&prompt)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return fmt.Errorf("reading the intent of turn %s: %w", id, err)
		}
		if intent := textutil.Intent(redact.Redactor{}.Text(prompt)); intent != "" {
			turn["intent"] = intent
		}
	}
	return nil
}

// addUsage attaches non-zero token and USD cost totals from recorded turns to
// metadata["dev.usetrace"] while keeping trace.notes/v1 backward-compatible.
// When turns have zero recorded tokens and cost, nothing is added.
func addUsage(db attribution.Querier, meta map[string]any) error {
	turns, _ := meta["turns"].(map[string]map[string]any)
	if len(turns) == 0 {
		return nil
	}
	var totalIn, totalOut, totalCacheRead, totalCacheWrite, totalReasoning int64
	var totalCost float64
	for url, turn := range turns {
		id, ok := strings.CutPrefix(url, "trace://turn/")
		if !ok {
			continue
		}
		var tIn, tOut, cRead, cWrite, rTok int64
		var cost float64
		var pricingSource string
		err := db.QueryRow(`SELECT COALESCE(tokens_in,0), COALESCE(tokens_out,0),
			COALESCE(cache_read_tokens,0), COALESCE(cache_write_tokens,0),
			COALESCE(reasoning_tokens,0), COALESCE(cost_usd,0), COALESCE(pricing_source,'')
			FROM turns WHERE id=?`, id).Scan(&tIn, &tOut, &cRead, &cWrite, &rTok, &cost, &pricingSource)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return fmt.Errorf("reading usage for turn %s: %w", id, err)
		}
		if tIn == 0 && tOut == 0 && cRead == 0 && cWrite == 0 && rTok == 0 && cost == 0 {
			continue
		}
		usage := map[string]any{}
		if tIn > 0 {
			usage["tokens_in"] = tIn
			totalIn += tIn
		}
		if tOut > 0 {
			usage["tokens_out"] = tOut
			totalOut += tOut
		}
		if cRead > 0 {
			usage["cache_read_tokens"] = cRead
			totalCacheRead += cRead
		}
		if cWrite > 0 {
			usage["cache_write_tokens"] = cWrite
			totalCacheWrite += cWrite
		}
		if rTok > 0 {
			usage["reasoning_tokens"] = rTok
			totalReasoning += rTok
		}
		if cost > 0 {
			usage["cost_usd"] = cost
			totalCost += cost
		}
		if pricingSource != "" {
			usage["pricing_source"] = pricingSource
		}
		turn["usage"] = usage
	}
	if totalIn > 0 || totalOut > 0 || totalCacheRead > 0 || totalCacheWrite > 0 || totalReasoning > 0 || totalCost > 0 {
		agg := map[string]any{}
		if totalIn > 0 {
			agg["tokens_in"] = totalIn
		}
		if totalOut > 0 {
			agg["tokens_out"] = totalOut
		}
		if totalCacheRead > 0 {
			agg["cache_read_tokens"] = totalCacheRead
		}
		if totalCacheWrite > 0 {
			agg["cache_write_tokens"] = totalCacheWrite
		}
		if totalReasoning > 0 {
			agg["reasoning_tokens"] = totalReasoning
		}
		if totalCost > 0 {
			agg["cost_usd"] = totalCost
		}
		meta["usage"] = agg
	}
	return nil
}

// withinLimits reports whether a record fits the range limits.
func withinLimits(rec export.Record) bool {
	total := 0
	for _, f := range rec.Files {
		perPath := 0
		for _, c := range f.Conversations {
			perPath += len(c.Ranges)
		}
		if perPath > MaxRangesPerPath {
			return false
		}
		total += perPath
	}
	return total <= MaxRanges
}

// sign signs body with this install's key, creating the key unless dryRun.
func sign(body []byte, dryRun bool) ([]byte, *notesig.Signature, error) {
	key, ok, err := notesig.LoadKey()
	if err == nil && !ok && !dryRun {
		key, err = notesig.LoadOrCreateKey()
		ok = err == nil
	}
	if err != nil {
		return nil, nil, fmt.Errorf("loading the note signing key: %w", err)
	}
	if !ok {
		return body, nil, nil
	}
	signed, sig, err := notesig.Sign(body, key)
	if err != nil {
		return nil, nil, err
	}
	return signed, &sig, nil
}

// Encode returns the note body: one line of JSON.
func Encode(rec export.Record) ([]byte, error) {
	b, err := json.Marshal(rec)
	if err != nil {
		return nil, err
	}
	return append(b, '\n'), nil
}

// Write builds, signs and attaches the note for commit sha. An existing note
// is left alone unless force is set. With dryRun nothing is written, the
// record is returned with status WouldWrite, and it is signed only if this
// install already has a signing key, so a dry run creates no files.
func Write(db attribution.Querier, blobs *blob.Store, root, sha string, force, dryRun bool) (Result, error) {
	return WriteWithOptions(db, blobs, root, sha, WriteOptions{Force: force, DryRun: dryRun})
}

// WriteWithOptions is Write with explicit options, including IncludeHuman to
// also sign attestation notes for commits without agent-authored lines.
func WriteWithOptions(db attribution.Querier, blobs *blob.Store, root, sha string, opts WriteOptions) (Result, error) {
	res := Result{Commit: sha}
	rec, ok, err := build(db, blobs, root, sha, opts.IncludeHuman)
	if err != nil {
		return res, err
	}
	if !ok {
		res.Status = NoAgent
		return res, nil
	}
	body, err := Encode(rec)
	if err != nil {
		return res, err
	}
	if withinLimits(rec) && len(body) <= gitx.MaxNoteBytes {
		var sig *notesig.Signature
		if body, sig, err = sign(body, opts.DryRun); err != nil {
			return res, err
		}
		if sig != nil {
			res.KeyID = sig.KeyID
			rec.Metadata["dev.usetrace"].(map[string]any)["signature"] = *sig
		}
	}
	if !withinLimits(rec) || len(body) > gitx.MaxNoteBytes {
		res.Status = TooLarge
		return res, nil
	}
	if !opts.Force {
		_, exists, err := gitx.ReadNote(root, sha)
		if err != nil {
			return res, err
		}
		if exists {
			res.Status = Exists
			return res, nil
		}
	}
	res.Record, res.Body = &rec, body
	if opts.DryRun {
		res.Status = WouldWrite
		return res, nil
	}
	if err := gitx.WriteNote(root, sha, body, opts.Force); err != nil {
		return res, fmt.Errorf("commit %s: %w", sha, err)
	}
	res.Status = Written
	return res, nil
}

// RefreshRewritten recomputes and replaces the Trace note for a commit
// created by amend or rebase. If the rewritten commit no longer warrants a
// note (NoAgent) or exceeds note limits (TooLarge), any stale Trace note that
// Git copied from an earlier commit (via notes.rewriteRef) or that was written
// before commit_rewrites existed is removed so the commit does not retain an
// outdated or wrong-commit note.
func RefreshRewritten(db attribution.Querier, blobs *blob.Store, root, sha string, includeHuman bool) (Result, error) {
	res, err := WriteWithOptions(db, blobs, root, sha, WriteOptions{Force: true, IncludeHuman: includeHuman})
	if err != nil {
		return res, err
	}
	if res.Status == NoAgent || res.Status == TooLarge {
		body, exists, rerr := gitx.ReadNote(root, sha)
		if rerr != nil {
			return res, rerr
		}
		if exists && isTraceNote(body) {
			if rerr := gitx.RemoveNote(root, sha); rerr != nil {
				return res, fmt.Errorf("removing stale note on %s: %w", sha, rerr)
			}
		}
	}
	return res, nil
}

// Refresh writes the note of a commit again after its authorship was
// corrected. It leaves a note that Trace did not write.
func Refresh(db attribution.Querier, blobs *blob.Store, root, sha string, includeHuman bool) (Result, error) {
	body, exists, err := gitx.ReadNote(root, sha)
	if err != nil {
		return Result{Commit: sha}, err
	}
	if exists && !isTraceNote(body) {
		return Result{Commit: sha, Status: Exists}, nil
	}
	return RefreshRewritten(db, blobs, root, sha, includeHuman)
}

// isTraceNote reports whether body is a JSON Trace note (schema trace.notes/v1).
func isTraceNote(body []byte) bool {
	var envelope struct {
		Metadata struct {
			Trace struct {
				Schema string `json:"schema"`
			} `json:"dev.usetrace"`
		} `json:"metadata"`
	}
	return json.Unmarshal(body, &envelope) == nil && envelope.Metadata.Trace.Schema == Schema
}
