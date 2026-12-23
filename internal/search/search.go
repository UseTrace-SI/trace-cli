// Package search defines the unified search schema shared by `trace search`
// and the MCP `search` tool. History runs in process; memory and code map
// results come from the optional Brain and Graph companions.
package search

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/UseTrace-SI/trace-cli/internal/historysearch"
	"github.com/UseTrace-SI/trace-cli/internal/textutil"
)

// Source names, in the order their result groups are reported.
const (
	History  = "history"
	Memory   = "memory"
	Code     = "code"
	Trails   = "trails"
	Sessions = "sessions"
)

// Per-source status values.
const (
	StatusOK          = "ok"
	StatusUnavailable = "unavailable"
	StatusError       = "error"
)

// CompactTextLimit is the number of runes shown for one compact result.
const CompactTextLimit = 200

// Order is the canonical source order.
var Order = []string{History, Memory, Code, Trails, Sessions}

// Result is one match. Kind and ID are native to the source, so a caller can
// drill in with `trace show <id>` or `trace-graph neighbors <id>`. The history
// fields (step, agent, repo, snippet) stay alongside the documented schema
// fields so existing consumers keep their data.
type Result struct {
	Kind    string   `json:"kind"`
	ID      string   `json:"id,omitempty"`
	Text    string   `json:"text"`
	Score   *float64 `json:"score,omitempty"`
	Path    string   `json:"path,omitempty"`
	Line    int      `json:"line,omitempty"`
	At      int64    `json:"at,omitempty"`
	Step    int64    `json:"step,omitempty"`
	Agent   string   `json:"agent,omitempty"`
	Repo    string   `json:"repo,omitempty"`
	Snippet string   `json:"snippet,omitempty"`
	// Intent is a turn's one-line summary (textutil.Intent).
	Intent string `json:"intent,omitempty"`
}

// Source is one source's status and results. Results is always an array,
// empty when the source has nothing to report.
type Source struct {
	Status  string   `json:"status"`
	Reason  string   `json:"reason,omitempty"`
	Results []Result `json:"results"`
}

// Sources reports only the sources that were requested. The field order is
// the canonical history, memory, code order.
type Sources struct {
	History  *Source `json:"history,omitempty"`
	Memory   *Source `json:"memory,omitempty"`
	Code     *Source `json:"code,omitempty"`
	Trails   *Source `json:"trails,omitempty"`
	Sessions *Source `json:"sessions,omitempty"`
}

// Output is the documented JSON schema of a unified search.
type Output struct {
	Query   string  `json:"query"`
	Sources Sources `json:"sources"`
}

// OK returns a successful source.
func OK(results []Result) Source {
	if results == nil {
		results = []Result{}
	}
	return Source{Status: StatusOK, Results: results}
}

// Unavailable returns a source whose program or index is not installed. It is
// not an error: the other sources still answer.
func Unavailable(reason string) Source {
	return Source{Status: StatusUnavailable, Reason: reason, Results: []Result{}}
}

// Error returns a source that was requested but failed.
func Error(reason string) Source {
	return Source{Status: StatusError, Reason: reason, Results: []Result{}}
}

// Set stores a source under its name.
func (o *Output) Set(name string, source Source) {
	switch name {
	case History:
		o.Sources.History = &source
	case Memory:
		o.Sources.Memory = &source
	case Code:
		o.Sources.Code = &source
	case Trails:
		o.Sources.Trails = &source
	case Sessions:
		o.Sources.Sessions = &source
	}
}

// Get returns a source's result, or nil when it was not requested.
func (o Output) Get(name string) *Source {
	switch name {
	case History:
		return o.Sources.History
	case Memory:
		return o.Sources.Memory
	case Code:
		return o.Sources.Code
	case Trails:
		return o.Sources.Trails
	case Sessions:
		return o.Sources.Sessions
	}
	return nil
}

// Contains reports whether names includes name.
func Contains(names []string, name string) bool {
	for _, candidate := range names {
		if candidate == name {
			return true
		}
	}
	return false
}

// ParseSources turns --source into the canonical source list. The empty
// string and "all" mean every source; otherwise it is a comma-separated set.
func ParseSources(spec string) ([]string, error) {
	spec = strings.ToLower(strings.TrimSpace(spec))
	if spec == "" || spec == "all" {
		return append([]string(nil), Order...), nil
	}
	requested := map[string]bool{}
	for _, part := range strings.Split(spec, ",") {
		name := strings.TrimSpace(part)
		switch name {
		case "":
			return nil, fmt.Errorf("empty source in %q", spec)
		case "all":
			return nil, fmt.Errorf(`source "all" cannot be combined with other sources`)
		case History, Memory, Code, Trails, Sessions:
			requested[name] = true
		default:
			return nil, fmt.Errorf("unknown source %q (use all, history, memory, code, trails or sessions)", name)
		}
	}
	names := make([]string, 0, len(requested))
	for _, name := range Order {
		if requested[name] {
			names = append(names, name)
		}
	}
	return names, nil
}

// FromHistory converts in-process history hits to unified results: a
// recorded turn is kind "turn" with its step as ID; an imported turn is kind
// "imported_turn" with its session ID as ID.
func FromHistory(hits []historysearch.Hit) []Result {
	results := make([]Result, 0, len(hits))
	for _, hit := range hits {
		if hit.Step == 0 && hit.Session != "" {
			// An imported turn has no step; its session opens it.
			results = append(results, Result{Kind: "imported_turn", ID: hit.Session, Text: hit.Prompt,
				Agent: hit.Agent, Repo: hit.Repo, Snippet: hit.Snippet, Intent: hit.Intent})
			continue
		}
		results = append(results, Result{
			Kind:    "turn",
			ID:      strconv.FormatInt(hit.Step, 10),
			Text:    hit.Prompt,
			Step:    hit.Step,
			Agent:   hit.Agent,
			Repo:    hit.Repo,
			Snippet: hit.Snippet,
			Intent:  hit.Intent,
		})
	}
	return results
}

// CompactLine renders one result as `source  location  kind  text`, with the
// text trimmed to CompactTextLimit runes on one line.
func CompactLine(source string, result Result) string {
	location := "-"
	switch {
	case result.Path != "" && result.Line > 0:
		location = fmt.Sprintf("%s:%d", result.Path, result.Line)
	case result.Path != "":
		location = result.Path
	case result.Step > 0:
		location = fmt.Sprintf("step %d", result.Step)
	case result.ID != "":
		location = result.ID
	}
	kind := result.Kind
	if kind == "" {
		kind = source
	}
	text := strings.Join(strings.Fields(result.Text), " ")
	if result.Intent != "" {
		text = result.Intent
	}
	text = textutil.Truncate(text, CompactTextLimit)
	return textutil.Printable(fmt.Sprintf("%s  %s  %s  %s", source, location, kind, text))
}

// CompactLines renders every result of the requested sources in source order.
func CompactLines(out Output, sources []string) []string {
	lines := []string{}
	for _, name := range sources {
		source := out.Get(name)
		if source == nil {
			continue
		}
		for _, result := range source.Results {
			lines = append(lines, CompactLine(name, result))
		}
	}
	return lines
}
