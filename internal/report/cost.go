package report

import (
	"errors"
	"fmt"
	"io"
	"math"
	"slices"
	"strings"
	"time"
)

// CostSummary keeps two questions apart: what the turns that wrote the
// range's lines cost (Linked), and what every turn recorded in the same
// period cost (the other fields). Only Linked is the cost of the change.
type CostSummary struct {
	// Turns through TotalUSD cover all recorded work from a week before the
	// first commit to the last, whether or not it is in the range.
	Turns            int     `json:"turns"`
	TokensIn         int64   `json:"tokens_in"`
	TokensOut        int64   `json:"tokens_out"`
	CacheReadTokens  int64   `json:"cache_read_tokens,omitempty"`
	CacheWriteTokens int64   `json:"cache_write_tokens,omitempty"`
	ReasoningTokens  int64   `json:"reasoning_tokens,omitempty"`
	TotalUSD         float64 `json:"total_usd"`
	// UnpricedTurns used tokens but have no known price; TotalUSD leaves
	// them out.
	UnpricedTurns int `json:"unpriced_turns"`
	// Linked is the cost of the turns that wrote the range's lines.
	Linked LinkedCost `json:"linked"`
	// OtherTurns and OtherUSD are the period's turns that wrote none of them.
	OtherTurns int     `json:"other_turns"`
	OtherUSD   float64 `json:"other_usd"`
	// USDPerCommit and USDPerAILine divide Linked.TotalUSD.
	USDPerCommit float64 `json:"usd_per_commit,omitempty"`
	USDPerAILine float64 `json:"usd_per_ai_line,omitempty"`
}

// LinkedCost adds up the distinct turns that wrote the range's AI lines. A
// turn counts once however many commits its lines are in.
type LinkedCost struct {
	Turns    int     `json:"turns"`
	TotalUSD float64 `json:"total_usd"`
	// ReportedUSD came from the agent or its provider. EstimatedUSD was
	// worked out from tokens at API prices, which is not what a subscription
	// is charged.
	ReportedUSD  float64 `json:"reported_usd"`
	EstimatedUSD float64 `json:"estimated_usd"`
	// UnpricedTurns used tokens but have no known price.
	UnpricedTurns int `json:"unpriced_turns"`
	// NoUsageTurns are in local history without any token count.
	NoUsageTurns int `json:"no_usage_turns"`
	// RemoteTurns are named by a note but recorded on another machine.
	RemoteTurns int `json:"remote_turns"`
	// SharedTurns wrote lines in more than one of the range's commits.
	SharedTurns int `json:"shared_turns"`
	// BroaderTurns also edited files outside the range's lines, so part of
	// their cost paid for other work.
	BroaderTurns int `json:"broader_turns"`
	// UnlinkedLines are AI lines no turn could be named for.
	UnlinkedLines int `json:"unlinked_lines"`
}

// turnUse is where a turn's lines are in the range.
type turnUse struct{ commits, paths map[string]bool }

func (r *Report) useTurn(id, commit, path string) {
	if id == "" {
		r.unlinkedLines++
		return
	}
	use := r.turns[id]
	if use == nil {
		use = &turnUse{commits: map[string]bool{}, paths: map[string]bool{}}
		r.turns[id] = use
	}
	use.commits[commit], use.paths[path] = true, true
}

type turnCost struct {
	in, out, cacheRead, cacheWrite, reasoning, startedAt int64
	usd                                                  float64
	source                                               string
}

func (t turnCost) used() bool {
	return t.in > 0 || t.out > 0 || t.cacheRead > 0 || t.cacheWrite > 0 || t.usd > 0
}

// unpriced is true for tokens without a price. A known price of zero is not.
func (t turnCost) unpriced() bool { return t.usd == 0 && t.source == "" }

func readTurnCosts(db Querier, where string, args ...any) (map[string]turnCost, error) {
	rows, err := db.Query(`SELECT id,COALESCE(tokens_in,0),COALESCE(tokens_out,0),COALESCE(cache_read_tokens,0),
		COALESCE(cache_write_tokens,0),COALESCE(reasoning_tokens,0),COALESCE(cost_usd,0),COALESCE(pricing_source,''),started_at
		FROM turns WHERE `+where, args...)
	if err != nil {
		return nil, fmt.Errorf("reading turn costs: %w", err)
	}
	out := map[string]turnCost{}
	for rows.Next() {
		var id string
		var t turnCost
		if err := rows.Scan(&id, &t.in, &t.out, &t.cacheRead, &t.cacheWrite, &t.reasoning, &t.usd, &t.source, &t.startedAt); err != nil {
			return nil, errors.Join(err, rows.Close())
		}
		out[id] = t
	}
	return out, errors.Join(rows.Err(), rows.Close())
}

func micros(usd float64) float64 { return math.Round(usd*1_000_000) / 1_000_000 }

// AddCost attaches what the turns behind the range's lines cost, next to what
// all recorded work in the same period did.
func (r *Report) AddCost(db Querier) error {
	if r.Range.First == "" {
		return nil
	}
	first, err1 := time.Parse(time.RFC3339, r.Range.First)
	last, err2 := time.Parse(time.RFC3339, r.Range.Last)
	if err := errors.Join(err1, err2); err != nil {
		return err
	}
	period, err := readTurnCosts(db, "started_at>=? AND started_at<=?",
		first.Add(-7*24*time.Hour).UnixMilli(), last.Add(time.Second).UnixMilli())
	if err != nil {
		return err
	}
	c := CostSummary{}
	for id, t := range period {
		if !t.used() {
			continue
		}
		c.Turns++
		c.TokensIn += t.in
		c.TokensOut += t.out
		c.CacheReadTokens += t.cacheRead
		c.CacheWriteTokens += t.cacheWrite
		c.ReasoningTokens += t.reasoning
		c.TotalUSD += t.usd
		if t.unpriced() {
			c.UnpricedTurns++
		}
		if r.turns[id] == nil {
			c.OtherTurns++
			c.OtherUSD += t.usd
		}
	}
	if c.Linked, err = r.linkedCost(db); err != nil {
		return err
	}
	if c.Turns == 0 && c.Linked.Turns-c.Linked.RemoteTurns-c.Linked.NoUsageTurns <= 0 {
		return nil
	}
	c.TotalUSD, c.OtherUSD = micros(c.TotalUSD), micros(c.OtherUSD)
	if usd := c.Linked.TotalUSD; usd > 0 {
		c.USDPerCommit = micros(usd / float64(max(1, r.Range.Commits)))
		c.USDPerAILine = micros(usd / float64(max(1, r.Lines.AI)))
	}
	r.Cost = &c
	return nil
}

func (r *Report) linkedCost(db Querier) (LinkedCost, error) {
	l := LinkedCost{Turns: len(r.turns), UnlinkedLines: r.unlinkedLines}
	ids := make([]string, 0, len(r.turns))
	for id, use := range r.turns {
		ids = append(ids, id)
		if len(use.commits) > 1 {
			l.SharedTurns++
		}
	}
	slices.Sort(ids)
	for chunk := range slices.Chunk(ids, 500) {
		marks := strings.TrimSuffix(strings.Repeat("?,", len(chunk)), ",")
		args := make([]any, len(chunk))
		for i, id := range chunk {
			args[i] = id
		}
		costs, err := readTurnCosts(db, "id IN ("+marks+")", args...)
		if err != nil {
			return l, err
		}
		for _, id := range chunk {
			t, ok := costs[id]
			switch {
			case !ok:
				l.RemoteTurns++
			case !t.used():
				l.NoUsageTurns++
			case t.unpriced():
				l.UnpricedTurns++
			case t.source == "catalog" || t.source == "override":
				l.EstimatedUSD += t.usd
			default:
				l.ReportedUSD += t.usd
			}
		}
		broader, err := r.broaderTurns(db, marks, args)
		if err != nil {
			return l, err
		}
		l.BroaderTurns += broader
	}
	l.TotalUSD = micros(l.ReportedUSD + l.EstimatedUSD)
	l.ReportedUSD, l.EstimatedUSD = micros(l.ReportedUSD), micros(l.EstimatedUSD)
	return l, nil
}

// broaderTurns counts the turns that edited a file none of their lines in the
// range are in.
func (r *Report) broaderTurns(db Querier, marks string, args []any) (int, error) {
	rows, err := db.Query(`SELECT DISTINCT turn_id,path FROM ops WHERE turn_id IN (`+marks+`)
		AND COALESCE(path,'')<>'' AND COALESCE(before_hash,'')<>COALESCE(after_hash,'')`, args...)
	if err != nil {
		return 0, fmt.Errorf("reading the files turns edited: %w", err)
	}
	broader := map[string]bool{}
	for rows.Next() {
		var id, path string
		if err := rows.Scan(&id, &path); err != nil {
			return 0, errors.Join(err, rows.Close())
		}
		if !r.turns[id].paths[path] {
			broader[id] = true
		}
	}
	return len(broader), errors.Join(rows.Err(), rows.Close())
}

// lines describes the cost for people, one statement per line.
func (c *CostSummary) lines() []string {
	l := c.Linked
	turns := func(n int, one, many string) string {
		if n == 1 {
			return "1 turn " + one
		}
		return fmt.Sprintf("%d turns %s", n, many)
	}
	var out []string
	switch priced := l.Turns - l.RemoteTurns - l.NoUsageTurns - l.UnpricedTurns; {
	case priced > 0:
		s := fmt.Sprintf("Cost of these changes: $%.4f from %s", l.TotalUSD, turns(priced, "that wrote them", "that wrote them"))
		if l.EstimatedUSD > 0 {
			s += fmt.Sprintf("; $%.4f of it is an estimate at API prices, not a charge", l.EstimatedUSD)
		}
		if c.USDPerCommit > 0 {
			s += fmt.Sprintf(" · $%.4f/commit · $%.4f/AI line", c.USDPerCommit, c.USDPerAILine)
		}
		out = append(out, s)
	default:
		out = append(out, "Cost of these changes: unknown")
	}
	var gaps []string
	if l.UnpricedTurns > 0 {
		gaps = append(gaps, turns(l.UnpricedTurns, "has no known price", "have no known price"))
	}
	if l.NoUsageTurns > 0 {
		gaps = append(gaps, turns(l.NoUsageTurns, "has no token count", "have no token count"))
	}
	if l.RemoteTurns > 0 {
		gaps = append(gaps, turns(l.RemoteTurns, "was recorded on another machine", "were recorded on another machine"))
	}
	if l.UnlinkedLines > 0 {
		gaps = append(gaps, fmt.Sprintf("%d AI lines have no known turn", l.UnlinkedLines))
	}
	if len(gaps) > 0 {
		out = append(out, "Not included: "+strings.Join(gaps, "; "))
	}
	if l.BroaderTurns > 0 {
		out = append(out, turns(l.BroaderTurns, "also edited", "also edited")+" files outside these changes, so part of the cost paid for other work")
	}
	if c.OtherTurns > 0 {
		out = append(out, fmt.Sprintf("Other recorded work in the same period, not part of these changes: $%.4f from %s",
			c.OtherUSD, strings.TrimSpace(turns(c.OtherTurns, "", ""))))
	}
	return out
}

func writeCost(w io.Writer, c *CostSummary, prefix, suffix string) {
	for _, line := range c.lines() {
		fmt.Fprintf(w, "%s%s%s", prefix, line, suffix)
	}
}
