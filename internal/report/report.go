// Package report summarizes who wrote the lines committed over a range of
// commits: the AI share by agent, model and path, how long AI lines last,
// and how many lines agents wrote compared with how many were committed.
// Everything is computed locally from Git, Trace notes and .trace/.
package report

import (
	"database/sql"
	"errors"
	"fmt"
	"io"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/UseTrace-SI/trace-cli/internal/attribution"
	"github.com/UseTrace-SI/trace-cli/internal/blob"
	"github.com/UseTrace-SI/trace-cli/internal/export"
	"github.com/UseTrace-SI/trace-cli/internal/gitx"
	"github.com/UseTrace-SI/trace-cli/internal/interop"
	"github.com/UseTrace-SI/trace-cli/internal/manifest"
	"github.com/UseTrace-SI/trace-cli/internal/why"
)

// MaxCommits bounds the commits one report reads; older ones are left out
// and the report says it was truncated.
const MaxCommits = 1000

// DurabilityDays are the ages at which AI lines are checked for survival.
var DurabilityDays = []int{7, 30, 90}

// Contributor classes.
const (
	AI      = "ai"
	Human   = "human"
	Unknown = "unknown"
)

// Explainer attributes lines a commit added, as `trace blame` would.
type Explainer func(sha, path string, lines []int) ([]attribution.Origin, error)

// Options selects what a report covers.
type Options struct {
	// Rev is a commit (its history is read), an A..B range, or C^! for the
	// commit C alone.
	Rev string
	// Since, when set, leaves out commits older than it.
	Since time.Time
	// Path, when set, keeps only files under this repository-relative prefix.
	Path string
	// Depth is the number of directory levels by_path groups by (default 1).
	Depth int
	// Now is the time durability ages are measured from.
	Now time.Time
	// Visit, when set, is called for every attributed line.
	Visit func(Line)
	// NoDurability skips the durability check, which blames files at the tip.
	NoDurability bool
}

// Line is one line a commit added, as Build attributed it.
type Line struct {
	Commit, Path string
	Line         int
	// Class is AI, Human or Unknown; Agent and Model are set for AI lines.
	Class, Agent, Model string
	// Verified is set for a line from recorded history or from a Trace note
	// signed by a trusted key.
	Verified bool
}

// Range describes the commits a report read.
type Range struct {
	Rev       string `json:"rev"`
	Since     string `json:"since,omitempty"`
	Tip       string `json:"tip"`
	Commits   int    `json:"commits"`
	Truncated bool   `json:"truncated"`
	First     string `json:"first_commit_at,omitempty"`
	Last      string `json:"last_commit_at,omitempty"`
}

// Share counts lines by contributor class.
type Share struct {
	Total   int `json:"total"`
	AI      int `json:"ai"`
	Human   int `json:"human"`
	Unknown int `json:"unknown"`
	// AIPercent is AI lines over all lines, to one decimal.
	AIPercent float64 `json:"ai_percent"`
}

func (s *Share) add(class string, n int) {
	s.Total += n
	switch class {
	case AI:
		s.AI += n
	case Human:
		s.Human += n
	default:
		s.Unknown += n
	}
	s.AIPercent = percent(s.AI, s.Total)
}

// Named is a line count for one agent or model.
type Named struct {
	Name    string  `json:"name"`
	Lines   int     `json:"lines"`
	Percent float64 `json:"percent_of_ai"`
}

// PathShare is the share of one directory.
type PathShare struct {
	Path string `json:"path"`
	Share
}

// Evidence says what explained the AI lines.
type Evidence struct {
	// Recorded lines came from this machine's own turns.
	Recorded int `json:"recorded"`
	// VerifiedNotes came from Trace notes signed by trusted keys.
	VerifiedNotes int `json:"verified_notes"`
	// UnverifiedNotes came from unsigned or untrusted Trace notes, or git-ai
	// notes, which are not signed.
	UnverifiedNotes int `json:"unverified_notes"`
	// Inferred lines were matched by content (inferred confidence, or a note
	// carried across a squash or rebase merge).
	Inferred int `json:"inferred"`
}

// Durability is the survival of AI lines committed at least Days ago.
type Durability struct {
	Days      int     `json:"days"`
	Commits   int     `json:"commits"`
	AILines   int     `json:"ai_lines"`
	Surviving int     `json:"surviving"`
	Percent   float64 `json:"percent"`
}

// Acceptance compares lines agents wrote with AI lines committed.
type Acceptance struct {
	// Generated counts lines recorded turns added or changed in files while
	// the range's commits were made, including lines rewritten again later.
	Generated int `json:"generated_lines"`
	// Committed is the range's committed AI lines.
	Committed int     `json:"committed_ai_lines"`
	Percent   float64 `json:"percent"`
}

// CommitShare is one commit's share.
type CommitShare struct {
	Commit string `json:"commit"`
	Time   string `json:"time"`
	Share
}

// CostSummary aggregates token usage and USD cost of recorded turns during
// the report's commit window, plus derived unit costs per commit and per AI line.
type CostSummary struct {
	Turns            int     `json:"turns"`
	TokensIn         int64   `json:"tokens_in"`
	TokensOut        int64   `json:"tokens_out"`
	CacheReadTokens  int64   `json:"cache_read_tokens,omitempty"`
	CacheWriteTokens int64   `json:"cache_write_tokens,omitempty"`
	ReasoningTokens  int64   `json:"reasoning_tokens,omitempty"`
	TotalUSD         float64 `json:"total_usd"`
	USDPerCommit     float64 `json:"usd_per_commit,omitempty"`
	USDPerAILine     float64 `json:"usd_per_ai_line,omitempty"`
}

// Report is the result.
type Report struct {
	Range      Range        `json:"range"`
	Lines      Share        `json:"lines"`
	Evidence   Evidence     `json:"ai_evidence"`
	ByAgent    []Named      `json:"by_agent"`
	ByModel    []Named      `json:"by_model"`
	ByPath     []PathShare  `json:"by_path"`
	Durability []Durability `json:"durability"`
	// Acceptance is nil without local history.
	Acceptance *Acceptance `json:"acceptance,omitempty"`
	// Cost is nil without local turns that recorded tokens or cost.
	Cost    *CostSummary    `json:"cost,omitempty"`
	Commits []CommitShare   `json:"commits"`
	Notes   []string        `json:"notes,omitempty"`
	aiLines map[aiKey][]int `json:"-"`
}

type aiKey struct{ commit, path string }

func percent(n, total int) float64 {
	if total == 0 {
		return 0
	}
	return math.Round(float64(n)*1000/float64(total)) / 10
}

// ParseSince reads a --since value: a number of days ("30d"), or a date
// (2006-01-02).
func ParseSince(v string, now time.Time) (time.Time, error) {
	if days, ok := strings.CutSuffix(v, "d"); ok {
		n, err := strconv.Atoi(days)
		if err != nil || n < 1 || n > 36500 {
			return time.Time{}, fmt.Errorf("invalid --since %q", v)
		}
		return now.AddDate(0, 0, -n), nil
	}
	t, err := time.ParseInLocation("2006-01-02", v, time.Local)
	if err != nil {
		return time.Time{}, fmt.Errorf("invalid --since %q: use a number of days such as 30d, or a date such as 2026-11-01", v)
	}
	return t, nil
}

// classify maps an origin to a contributor class, agent and model.
func classify(o attribution.Origin) (class, agent, model string) {
	if h := o.Imported; h != nil {
		switch h.Contributor {
		case "ai":
			agent = h.Tool
			if agent == "" {
				agent = "unknown agent"
			}
			return AI, agent, h.Model
		case "human":
			return Human, "", ""
		}
		return Unknown, "", ""
	}
	switch o.Agent {
	case "human":
		return Human, "", ""
	case "", "baseline", "unknown":
		return Unknown, "", ""
	}
	return AI, o.Agent, export.ModelID(o.Model)
}

func evidence(e *Evidence, o attribution.Origin) {
	switch h := o.Imported; {
	case h == nil:
		e.Recorded++
	case h.Source == interop.SourceTraceNotes && h.Signature == "valid":
		e.VerifiedNotes++
	default:
		e.UnverifiedNotes++
	}
	if o.Confidence == attribution.Inferred || (o.Imported != nil && o.Imported.CarriedFrom != "") {
		e.Inferred++
	}
}

func group(path string, depth int) string {
	parts := strings.Split(path, "/")
	if len(parts) <= 1 {
		return "."
	}
	if depth < 1 {
		depth = 1
	}
	if depth > len(parts)-1 {
		depth = len(parts) - 1
	}
	return strings.Join(parts[:depth], "/") + "/"
}

func underPath(path, prefix string) bool {
	if prefix == "" || prefix == "." {
		return true
	}
	prefix = strings.TrimSuffix(prefix, "/")
	return path == prefix || strings.HasPrefix(path, prefix+"/")
}

// commits lists the report's commits, newest first, and the tip.
func commits(root string, opts Options) (shas []string, tip string, truncated bool, err error) {
	if strings.HasPrefix(opts.Rev, "-") || opts.Rev == "" {
		return nil, "", false, fmt.Errorf("invalid revision %q", opts.Rev)
	}
	tipRev := opts.Rev
	if c, ok := strings.CutSuffix(opts.Rev, "^!"); ok {
		tipRev = c
	} else if _, b, ok := strings.Cut(opts.Rev, ".."); ok {
		tipRev = b
		if tipRev == "" {
			tipRev = "HEAD"
		}
	}
	out, err := gitx.Output(root, "rev-parse", "--verify", "--end-of-options", tipRev+"^{commit}")
	if err != nil {
		return nil, "", false, fmt.Errorf("resolving %q: %w", tipRev, err)
	}
	tip = strings.TrimSpace(out)
	args := []string{"rev-list", "--no-merges", "--max-count=" + strconv.Itoa(MaxCommits+1)}
	if !opts.Since.IsZero() {
		args = append(args, "--since="+strconv.FormatInt(opts.Since.Unix(), 10))
	}
	out, err = gitx.Output(root, append(args, "--end-of-options", opts.Rev, "--")...)
	if err != nil {
		return nil, "", false, fmt.Errorf("listing commits: %w", err)
	}
	shas = strings.Fields(out)
	if len(shas) > MaxCommits {
		shas, truncated = shas[:MaxCommits], true
	}
	return shas, tip, truncated, nil
}

// Build computes the report.
func Build(root string, explain Explainer, opts Options) (*Report, error) {
	if opts.Now.IsZero() {
		opts.Now = time.Now()
	}
	shas, tip, truncated, err := commits(root, opts)
	if err != nil {
		return nil, err
	}
	r := &Report{Range: Range{Rev: opts.Rev, Tip: tip, Commits: len(shas), Truncated: truncated},
		ByAgent: []Named{}, ByModel: []Named{}, ByPath: []PathShare{}, Durability: []Durability{},
		Commits: []CommitShare{}, aiLines: map[aiKey][]int{}}
	if !opts.Since.IsZero() {
		r.Range.Since = opts.Since.UTC().Format(time.RFC3339)
	}
	if truncated {
		r.Notes = append(r.Notes, fmt.Sprintf("only the newest %d commits were read", MaxCommits))
	}
	agents, models, paths := map[string]int{}, map[string]int{}, map[string]*PathShare{}
	times := map[string]time.Time{}
	for _, sha := range shas {
		at, err := export.CommitTime(root, sha)
		if err != nil {
			return nil, err
		}
		times[sha] = at
		cs := CommitShare{Commit: sha, Time: at.UTC().Format(time.RFC3339)}
		changes, err := gitx.ChangedPaths(root, sha)
		if err != nil {
			return nil, err
		}
		for _, ch := range changes {
			if ch.Status == 'D' || !underPath(ch.Path, opts.Path) || !export.Exportable(root, ch.Path) {
				continue
			}
			added, err := export.AddedLines(root, sha, ch.OldPath, ch.Path)
			if err != nil {
				return nil, err
			}
			if len(added) == 0 {
				continue
			}
			origins, err := explain(sha, ch.Path, added)
			if err != nil {
				return nil, fmt.Errorf("%s %s: %w", sha[:min(12, len(sha))], ch.Path, err)
			}
			g := group(ch.Path, opts.Depth)
			ps := paths[g]
			if ps == nil {
				ps = &PathShare{Path: g}
				paths[g] = ps
			}
			for i, o := range origins {
				class, agent, model := classify(o)
				if opts.Visit != nil && i < len(added) {
					opts.Visit(Line{Commit: sha, Path: ch.Path, Line: added[i], Class: class, Agent: agent, Model: model,
						Verified: o.Imported == nil || (o.Imported.Source == interop.SourceTraceNotes && o.Imported.Signature == "valid")})
				}
				r.Lines.add(class, 1)
				cs.add(class, 1)
				ps.add(class, 1)
				if class != AI {
					continue
				}
				agents[agent]++
				if model == "" {
					model = "unknown model"
				}
				models[model]++
				evidence(&r.Evidence, o)
				if i < len(added) {
					k := aiKey{sha, ch.Path}
					r.aiLines[k] = append(r.aiLines[k], added[i])
				}
			}
		}
		r.Commits = append(r.Commits, cs)
	}
	if len(shas) > 0 {
		r.Range.Last = times[shas[0]].UTC().Format(time.RFC3339)
		r.Range.First = times[shas[len(shas)-1]].UTC().Format(time.RFC3339)
	}
	r.ByAgent, r.ByModel = named(agents, r.Lines.AI), named(models, r.Lines.AI)
	for _, ps := range paths {
		r.ByPath = append(r.ByPath, *ps)
	}
	sort.Slice(r.ByPath, func(i, j int) bool {
		if r.ByPath[i].Total != r.ByPath[j].Total {
			return r.ByPath[i].Total > r.ByPath[j].Total
		}
		return r.ByPath[i].Path < r.ByPath[j].Path
	})
	if !opts.NoDurability {
		if err := r.durability(root, tip, times, opts.Now); err != nil {
			return nil, err
		}
	}
	return r, nil
}

func named(counts map[string]int, total int) []Named {
	out := make([]Named, 0, len(counts))
	for name, n := range counts {
		out = append(out, Named{Name: name, Lines: n, Percent: percent(n, total)})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Lines != out[j].Lines {
			return out[i].Lines > out[j].Lines
		}
		return out[i].Name < out[j].Name
	})
	return out
}

// durability blames the tip once per path and counts, for each age, the AI
// lines of old enough commits that are still there.
func (r *Report) durability(root, tip string, times map[string]time.Time, now time.Time) error {
	type location struct {
		commit, path string
		line         int
	}
	surviving := map[location]bool{}
	blamed := map[string]bool{}
	oldest := DurabilityDays[0]
	for k := range r.aiLines {
		if now.Sub(times[k.commit]) < time.Duration(oldest)*24*time.Hour || blamed[k.path] {
			continue
		}
		blamed[k.path] = true
		if _, ok, err := gitx.BlobAt(root, tip, k.path); err != nil {
			return err
		} else if !ok {
			continue
		}
		lines, err := gitx.Blame(root, tip, k.path)
		if err != nil {
			return err
		}
		for _, b := range lines {
			if b.Commit != "" {
				surviving[location{b.Commit, b.Path, b.Line}] = true
			}
		}
	}
	for _, days := range DurabilityDays {
		d := Durability{Days: days}
		counted := map[string]bool{}
		for k, lines := range r.aiLines {
			if now.Sub(times[k.commit]) < time.Duration(days)*24*time.Hour {
				continue
			}
			if !counted[k.commit] {
				counted[k.commit] = true
				d.Commits++
			}
			for _, line := range lines {
				d.AILines++
				if surviving[location{k.commit, k.path, line}] {
					d.Surviving++
				}
			}
		}
		if d.AILines > 0 {
			d.Percent = percent(d.Surviving, d.AILines)
			r.Durability = append(r.Durability, d)
		}
	}
	if len(r.Durability) == 0 && r.Lines.AI > 0 {
		r.Notes = append(r.Notes, fmt.Sprintf("durability needs AI lines committed at least %d days ago", oldest))
	}
	if r.Lines.AI > 0 {
		r.Notes = append(r.Notes, "durability counts a line as gone when it was changed, deleted, or its file was renamed")
	}
	return nil
}

// Querier reads local history.
type Querier interface {
	Query(string, ...any) (*sql.Rows, error)
}

// AddAcceptance compares the lines recorded turns wrote while the range's
// commits were made with the range's committed AI lines.
func (r *Report) AddAcceptance(root string, db Querier, blobs *blob.Store, path string) error {
	if r.Range.First == "" {
		return nil
	}
	first, err1 := time.Parse(time.RFC3339, r.Range.First)
	last, err2 := time.Parse(time.RFC3339, r.Range.Last)
	if err := errors.Join(err1, err2); err != nil {
		return err
	}
	// Turns that ended up in the first commit started before it was made.
	from := first.Add(-7 * 24 * time.Hour)
	// A file change is stored as one row per hunk, plus rows for structural
	// changes, all with the same before and after content: count each once.
	rows, err := db.Query(`SELECT DISTINCT o.path, COALESCE(o.before_hash,''), o.after_hash FROM ops o
		JOIN turns t ON t.id=o.turn_id
		WHERE COALESCE(o.after_hash,'')<>'' AND COALESCE(o.before_hash,'')<>o.after_hash AND o.at>=? AND o.at<=?
		ORDER BY o.path, o.before_hash, o.after_hash`, from.UnixMilli(), last.Add(time.Second).UnixMilli())
	if err != nil {
		return fmt.Errorf("reading recorded edits: %w", err)
	}
	type op struct{ path, before, after string }
	var ops []op
	for rows.Next() {
		var o op
		if err := rows.Scan(&o.path, &o.before, &o.after); err != nil {
			rows.Close()
			return err
		}
		ops = append(ops, o)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	a := &Acceptance{Committed: r.Lines.AI}
	for _, o := range ops {
		if !underPath(o.path, path) {
			continue
		}
		if excluded, err := manifest.CaptureExcluded(root, o.path); err != nil || excluded {
			continue
		}
		after, ok := blobText(blobs, o.after)
		if !ok {
			continue
		}
		before := ""
		if o.before != "" {
			if before, ok = blobText(blobs, o.before); !ok {
				continue
			}
		}
		for _, m := range why.MapLines(before, after) {
			if m.Line == 0 {
				a.Generated++
			}
		}
	}
	if a.Generated == 0 {
		r.Notes = append(r.Notes, "acceptance is left out: no recorded turn edited these files while the commits were made")
		return nil
	}
	a.Percent = percent(a.Committed, a.Generated)
	r.Acceptance = a
	r.Notes = append(r.Notes, "acceptance counts lines recorded turns added or changed from a week before the first commit to the last; a line rewritten in several turns counts each time")
	return nil
}

// AddCost summarizes recorded turn tokens and USD cost across the commit
// window (from a week before the first commit through the last), attaching
// cost per commit and cost per committed AI line when data is present.
func (r *Report) AddCost(db Querier) error {
	if r.Range.First == "" {
		return nil
	}
	first, err1 := time.Parse(time.RFC3339, r.Range.First)
	last, err2 := time.Parse(time.RFC3339, r.Range.Last)
	if err := errors.Join(err1, err2); err != nil {
		return err
	}
	from := first.Add(-7 * 24 * time.Hour)
	rows, err := db.Query(`SELECT COUNT(*),
		COALESCE(SUM(tokens_in),0), COALESCE(SUM(tokens_out),0),
		COALESCE(SUM(cache_read_tokens),0), COALESCE(SUM(cache_write_tokens),0),
		COALESCE(SUM(reasoning_tokens),0), COALESCE(SUM(cost_usd),0)
		FROM turns WHERE started_at>=? AND started_at<=?
		AND (COALESCE(tokens_in,0)>0 OR COALESCE(tokens_out,0)>0 OR COALESCE(cache_read_tokens,0)>0 OR COALESCE(cache_write_tokens,0)>0 OR COALESCE(cost_usd,0)>0)`,
		from.UnixMilli(), last.Add(time.Second).UnixMilli())
	if err != nil {
		return fmt.Errorf("reading turn costs: %w", err)
	}
	defer rows.Close()
	if !rows.Next() {
		return rows.Err()
	}
	var c CostSummary
	if err := rows.Scan(&c.Turns, &c.TokensIn, &c.TokensOut, &c.CacheReadTokens, &c.CacheWriteTokens, &c.ReasoningTokens, &c.TotalUSD); err != nil {
		return err
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if c.Turns == 0 {
		return nil
	}
	c.TotalUSD = math.Round(c.TotalUSD*1_000_000) / 1_000_000
	if c.TotalUSD > 0 && r.Range.Commits > 0 {
		c.USDPerCommit = math.Round((c.TotalUSD/float64(r.Range.Commits))*1_000_000) / 1_000_000
	}
	if c.TotalUSD > 0 && r.Lines.AI > 0 {
		c.USDPerAILine = math.Round((c.TotalUSD/float64(r.Lines.AI))*1_000_000) / 1_000_000
	}
	r.Cost = &c
	return nil
}

func blobText(blobs *blob.Store, hash string) (string, bool) {
	rc, err := blobs.Get(blob.Hash(hash))
	if err != nil {
		return "", false
	}
	defer rc.Close()
	b, err := io.ReadAll(io.LimitReader(rc, attribution.MaxTextBytes+1))
	if err != nil || len(b) > attribution.MaxTextBytes {
		return "", false
	}
	return string(b), true
}
