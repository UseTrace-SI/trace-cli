// Package policy checks the lines a range of commits added against the
// rules in a repository's committed .trace-policy file.
package policy

import (
	"bufio"
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/UseTrace-SI/trace-cli/internal/companions"
	"github.com/UseTrace-SI/trace-cli/internal/gitx"
	"github.com/UseTrace-SI/trace-cli/internal/interop"
	"github.com/UseTrace-SI/trace-cli/internal/notesig"
	"github.com/UseTrace-SI/trace-cli/internal/relevant"
	"github.com/UseTrace-SI/trace-cli/internal/report"
	"github.com/UseTrace-SI/trace-cli/internal/verify"
)

// File is the policy file at the repository root.
const File = ".trace-policy"

// MaxBytes bounds a policy file.
const MaxBytes = 64 << 10

// Rule kinds.
const (
	RequireSignedNotes     = "require-signed-notes"
	MaxAIShare             = "max-ai-share"
	ForbidAgent            = "forbid-agent"
	ForbidModel            = "forbid-model"
	RequireReview          = "require-review"
	MaxUnreviewedAICallers = "max-unreviewed-ai-callers"
	RequireTestsOnAIImpact = "require-tests-on-ai-impact"
	ProtectAgentConfigs    = "protect-agent-configs"
	// RequireCheck names a check that must have passed on the range's last
	// commit.
	RequireCheck = "require-check"
	// RequireRelevantTests asks for each changed piece of code that a test
	// which uses it passed on the range's last commit.
	RequireRelevantTests = "require-relevant-tests"
	// NoShare keeps evidence about matching files out of what `trace evidence`
	// sends and accepts. It breaks nothing by itself.
	NoShare = "no-share"
)

// GraphImpactSymbol describes the transitive caller blast radius of one
// modified symbol (produced by trace-graph impact or --graph-impact JSON).
type GraphImpactSymbol struct {
	Path      string `json:"path"`
	Symbol    string `json:"symbol"`
	StartLine int    `json:"start_line,omitempty"`
	EndLine   int    `json:"end_line,omitempty"`
	Callers   int    `json:"callers"`
}

// LoadGraphImpact reads a JSON array of GraphImpactSymbol (or an object with a
// "symbols" array) from file.
func LoadGraphImpact(file string) ([]GraphImpactSymbol, error) {
	b, err := os.ReadFile(file)
	if err != nil {
		return nil, fmt.Errorf("reading graph impact %s: %w", file, err)
	}
	var list []GraphImpactSymbol
	if err := json.Unmarshal(b, &list); err == nil {
		return list, nil
	}
	var wrapped struct {
		Symbols []GraphImpactSymbol `json:"symbols"`
	}
	if err := json.Unmarshal(b, &wrapped); err != nil {
		return nil, fmt.Errorf("parsing graph impact %s: %w", file, err)
	}
	return wrapped.Symbols, nil
}

// ReviewTrailer is the commit trailer that records a human review.
const ReviewTrailer = "Reviewed-by"

// ErrNoRules is what reading a policy without any rule gives.
var ErrNoRules = errors.New(File + " has no rules")

// Rule is one line of a policy file.
type Rule struct {
	// Line is the rule's line in the policy file.
	Line int    `json:"line"`
	Kind string `json:"kind"`
	// Glob limits the rule to matching paths; empty matches every path.
	Glob string `json:"glob,omitempty"`
	// Percent is max-ai-share's limit.
	Percent float64 `json:"percent,omitempty"`
	// Count is max-unreviewed-ai-callers's transitive caller threshold.
	Count int `json:"count,omitempty"`
	// Name is forbid-agent's agent, forbid-model's model pattern or
	// require-check's check.
	Name string `json:"name,omitempty"`
}

func (r Rule) String() string {
	parts := []string{r.Kind}
	switch r.Kind {
	case MaxAIShare:
		parts = append(parts, strconv.FormatFloat(r.Percent, 'f', -1, 64)+"%")
	case MaxUnreviewedAICallers:
		parts = append(parts, strconv.Itoa(r.Count))
	case ForbidAgent, ForbidModel, RequireCheck:
		parts = append(parts, r.Name)
	}
	if r.Glob != "" {
		parts = append(parts, r.Glob)
	}
	return strings.Join(parts, " ")
}

// Parse reads a policy file: one rule per line, # starts a comment.
//
//	require-signed-notes
//	max-ai-share PERCENT% [GLOB]
//	forbid-agent AGENT [GLOB]
//	forbid-model MODEL-PATTERN [GLOB]
//	require-review GLOB
//	require-check NAME (the rest of the line; names may contain spaces)
//	require-relevant-tests [GLOB]
//	no-share GLOB
func Parse(data []byte) ([]Rule, error) {
	if len(data) > MaxBytes {
		return nil, fmt.Errorf("%s is larger than %d bytes", File, MaxBytes)
	}
	var rules []Rule
	sc := bufio.NewScanner(bytes.NewReader(data))
	for n := 1; sc.Scan(); n++ {
		text := sc.Text()
		if i := strings.IndexByte(text, '#'); i >= 0 {
			text = text[:i]
		}
		f := strings.Fields(text)
		if len(f) == 0 {
			continue
		}
		bad := func(format string, args ...any) error {
			return fmt.Errorf("%s line %d: %s", File, n, fmt.Sprintf(format, args...))
		}
		r := Rule{Line: n, Kind: f[0]}
		args := f[1:]
		switch r.Kind {
		case RequireSignedNotes:
			if len(args) != 0 {
				return nil, bad("%s takes no arguments", r.Kind)
			}
		case MaxAIShare:
			if len(args) < 1 || len(args) > 2 {
				return nil, bad("use: %s PERCENT%% [GLOB]", r.Kind)
			}
			p, err := strconv.ParseFloat(strings.TrimSuffix(args[0], "%"), 64)
			if err != nil || !strings.HasSuffix(args[0], "%") || p < 0 || p > 100 {
				return nil, bad("%q is not a percentage such as 60%%", args[0])
			}
			r.Percent = p
			args = args[1:]
		case ForbidAgent, ForbidModel:
			if len(args) < 1 || len(args) > 2 {
				return nil, bad("use: %s NAME [GLOB]", r.Kind)
			}
			r.Name = args[0]
			if _, err := path.Match(r.Name, ""); err != nil {
				return nil, bad("invalid pattern %q", r.Name)
			}
			args = args[1:]
		case RequireReview, NoShare:
			if len(args) != 1 {
				return nil, bad("use: %s GLOB", r.Kind)
			}
		case MaxUnreviewedAICallers:
			if len(args) < 1 || len(args) > 2 {
				return nil, bad("use: %s COUNT [GLOB]", r.Kind)
			}
			n, err := strconv.Atoi(args[0])
			if err != nil || n < 0 {
				return nil, bad("%q is not a non-negative caller count", args[0])
			}
			r.Count = n
			args = args[1:]
		case RequireTestsOnAIImpact, RequireRelevantTests:
			if len(args) > 1 {
				return nil, bad("use: %s [GLOB]", r.Kind)
			}
		case ProtectAgentConfigs:
			if len(args) != 0 {
				return nil, bad("%s takes no arguments", r.Kind)
			}
		case RequireCheck:
			if len(args) == 0 {
				return nil, bad("use: %s NAME", r.Kind)
			}
			r.Name, args = strings.Join(args, " "), nil
		default:
			return nil, bad("unknown rule %q", r.Kind)
		}
		if len(args) == 1 {
			if err := validGlob(args[0]); err != nil {
				return nil, bad("%v", err)
			}
			r.Glob = args[0]
		}
		rules = append(rules, r)
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	if len(rules) == 0 {
		return nil, ErrNoRules
	}
	return rules, nil
}

func validGlob(g string) error {
	if strings.HasPrefix(g, "/") || strings.Contains(g, "\\") {
		return fmt.Errorf("glob %q must be a relative path with / separators", g)
	}
	for _, seg := range strings.Split(g, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return fmt.Errorf("glob %q has an empty, . or .. segment", g)
		}
		if seg == "**" {
			continue
		}
		if strings.Contains(seg, "**") {
			return fmt.Errorf("glob %q: ** must be a whole segment", g)
		}
		if _, err := path.Match(seg, ""); err != nil {
			return fmt.Errorf("invalid glob %q", g)
		}
	}
	return nil
}

// Match reports whether a repository-relative path matches glob: segments
// match with path.Match, and a ** segment matches any number of segments.
// An empty glob matches everything.
func Match(glob, p string) bool {
	if glob == "" {
		return true
	}
	return matchSegments(strings.Split(glob, "/"), strings.Split(p, "/"))
}

func matchSegments(g, p []string) bool {
	// Iterative dynamic programming guarantees O(|g| * |p|) worst-case time
	// even for globs containing many consecutive or alternating ** segments.
	dp := make([]bool, len(p)+1)
	dp[0] = true
	next := make([]bool, len(p)+1)
	for _, seg := range g {
		if seg == "**" {
			for j := 1; j <= len(p); j++ {
				if dp[j-1] {
					dp[j] = true
				}
			}
			continue
		}
		clear(next)
		any := false
		for j := 1; j <= len(p); j++ {
			if dp[j-1] {
				if ok, _ := path.Match(seg, p[j-1]); ok {
					next[j] = true
					any = true
				}
			}
		}
		if !any {
			return false
		}
		dp, next = next, dp
	}
	return dp[len(p)]
}

// Load reads the policy committed at rev.
func Load(root, rev string) ([]Rule, error) {
	blob, ok, err := gitx.BlobAt(root, rev, File)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, fmt.Errorf("no %s at %s", File, rev[:min(12, len(rev))])
	}
	out, err := gitx.Output(root, "cat-file", "-s", blob)
	if err != nil {
		return nil, err
	}
	if size, err := strconv.Atoi(strings.TrimSpace(out)); err != nil || size > MaxBytes {
		return nil, fmt.Errorf("%s is larger than %d bytes", File, MaxBytes)
	}
	data, err := gitx.Output(root, "cat-file", "blob", blob)
	if err != nil {
		return nil, err
	}
	return Parse([]byte(data))
}

// Has reports whether rules include one of this kind.
func Has(rules []Rule, kind string) bool {
	return slices.ContainsFunc(rules, func(r Rule) bool { return r.Kind == kind })
}

// RequiredChecks lists the checks require-check rules name, in file order.
func RequiredChecks(rules []Rule) []string {
	var names []string
	for _, r := range rules {
		if r.Kind == RequireCheck {
			names = append(names, r.Name)
		}
	}
	return names
}

// Violation is one rule a range broke.
type Violation struct {
	Rule       string `json:"rule"`
	PolicyLine int    `json:"policy_line"`
	Message    string `json:"message"`
	Commit     string `json:"commit,omitempty"`
	Path       string `json:"path,omitempty"`
	StartLine  int    `json:"start_line,omitempty"`
	EndLine    int    `json:"end_line,omitempty"`
	// Action says what would satisfy the rule, when one step is known.
	Action string `json:"action,omitempty"`
}

// Input is what a check reads.
type Input struct {
	Root    string
	Commits []string
	Lines   []report.Line
	Trust   notesig.Trust
	// Approved records a verified review given outside Git, such as an
	// approved pull request; it satisfies require-review.
	Approved bool
	// TrustReviewTrailers opts into treating Reviewed-by commit trailers as
	// satisfying require-review. Off by default because commit authors control
	// their own commit messages.
	TrustReviewTrailers bool
	// Tip is the range's last commit; when TrustReviewTrailers is true, its
	// Reviewed-by trailer covers the whole range.
	Tip string
	// GraphImpact carries transitive caller counts for modified symbols (from
	// trace-graph or --graph-impact) used by max-unreviewed-ai-callers.
	GraphImpact       []GraphImpactSymbol
	GraphImpactLoaded bool
	// Checks are the recorded check runs require-check rules are judged by.
	// ChecksLoaded is false when nobody supplied any.
	Checks       []verify.Run
	ChecksLoaded bool
	CheckOptions verify.Options
	// Tests says for the changed code which of its tests ran, as
	// require-relevant-tests rules need it. Without it, TestsProblem says
	// why it is not known.
	Tests        *relevant.Report
	TestsProblem string
}

// Result is the outcome of a check.
type Result struct {
	Rules      []Rule      `json:"rules"`
	Commits    int         `json:"commits"`
	Lines      int         `json:"lines"`
	Violations []Violation `json:"violations"`
	Passed     bool        `json:"passed"`
}

// Check evaluates rules.
func Check(rules []Rule, in Input) (Result, error) {
	res := Result{Rules: rules, Commits: len(in.Commits), Lines: len(in.Lines), Violations: []Violation{}}
	reviewed := map[string]bool{}
	isReviewed := func(commit string) (bool, error) {
		if v, ok := reviewed[commit]; ok {
			return v, nil
		}
		out, err := gitx.Output(in.Root, "log", "-1", "--format=%(trailers:key="+ReviewTrailer+",valueonly)", commit, "--")
		if err != nil {
			return false, err
		}
		reviewed[commit] = strings.TrimSpace(out) != ""
		return reviewed[commit], nil
	}
	commitHasLines := make(map[string]bool, len(in.Commits))
	for _, l := range in.Lines {
		if l.Commit != "" {
			commitHasLines[l.Commit] = true
		}
	}
	for _, rule := range rules {
		v := func(msg string) Violation { return Violation{Rule: rule.String(), PolicyLine: rule.Line, Message: msg} }
		switch rule.Kind {
		case RequireSignedNotes:
			for _, sha := range in.Commits {
				body, _, ok, err := gitx.ReadAnyNote(in.Root, sha)
				if err != nil {
					return res, err
				}
				if !ok {
					if !commitHasLines[sha] {
						continue
					}
					x := v("commit has no Trace note")
					x.Commit = sha
					res.Violations = append(res.Violations, x)
					continue
				}
				if r := notesig.Verify(body, in.Trust); r.Status != notesig.Valid {
					x := v("the Trace note is " + string(r.Status))
					if r.KeyID != "" {
						x.Message += " (" + r.KeyID + ")"
					}
					x.Commit = sha
					res.Violations = append(res.Violations, x)
					continue
				}
				// Verify the signed note actually describes this commit and uses
				// Trace's note schema so a validly signed note from another commit
				// cannot be replayed onto this one.
				if _, err := interop.ParseTraceNote(sha, body); err != nil {
					x := v("the Trace note is invalid: " + err.Error())
					x.Commit = sha
					res.Violations = append(res.Violations, x)
				}
			}
		case MaxAIShare:
			total, ai := 0, 0
			for _, l := range in.Lines {
				if Match(rule.Glob, l.Path) {
					total++
					if l.Class == report.AI {
						ai++
					}
				}
			}
			if total > 0 && float64(ai)*100 > rule.Percent*float64(total) {
				scope := "added lines"
				if rule.Glob != "" {
					scope += " under " + rule.Glob
				}
				res.Violations = append(res.Violations, v(fmt.Sprintf("AI wrote %d of %d %s (%.1f%%), above %s%%",
					ai, total, scope, float64(ai)*100/float64(total), strconv.FormatFloat(rule.Percent, 'f', -1, 64))))
			}
		case ForbidAgent, ForbidModel, RequireReview:
			var hits []report.Line
			for _, l := range in.Lines {
				if l.Class != report.AI || !Match(rule.Glob, l.Path) {
					continue
				}
				switch rule.Kind {
				case ForbidAgent:
					if !strings.EqualFold(l.Agent, rule.Name) {
						continue
					}
				case ForbidModel:
					if !modelMatches(rule.Name, l.Model) {
						continue
					}
				case RequireReview:
					if in.Approved {
						continue
					}
					if in.TrustReviewTrailers {
						ok, err := isReviewed(l.Commit)
						if err != nil {
							return res, err
						}
						if !ok && in.Tip != "" {
							if ok, err = isReviewed(in.Tip); err != nil {
								return res, err
							}
						}
						if ok {
							continue
						}
					}
				}
				hits = append(hits, l)
			}
			for _, run := range runs(hits) {
				x := v(message(rule, run[0], in.TrustReviewTrailers))
				x.Commit, x.Path, x.StartLine, x.EndLine = run[0].Commit, run[0].Path, run[0].Line, run[len(run)-1].Line
				res.Violations = append(res.Violations, x)
			}
		case MaxUnreviewedAICallers:
			if in.Approved {
				continue
			}
			aiByPath := map[string][]report.Line{}
			for _, l := range in.Lines {
				if l.Class == report.AI && Match(rule.Glob, l.Path) {
					aiByPath[l.Path] = append(aiByPath[l.Path], l)
				}
			}
			if len(aiByPath) == 0 {
				continue
			}
			if !in.GraphImpactLoaded {
				res.Violations = append(res.Violations, v("graph impact unavailable for AI-modified files (pass --graph-impact or install trace-graph)"))
				continue
			}
			for _, sym := range in.GraphImpact {
				if sym.Callers <= rule.Count || !Match(rule.Glob, sym.Path) {
					continue
				}
				lines := aiByPath[sym.Path]
				if len(lines) == 0 {
					continue
				}
				// If symbol line bounds are provided, check overlap with AI lines.
				matchedLine := lines[0]
				if sym.StartLine > 0 {
					end := sym.EndLine
					if end < sym.StartLine {
						end = sym.StartLine
					}
					found := false
					for _, l := range lines {
						if l.Line >= sym.StartLine && l.Line <= end {
							matchedLine = l
							found = true
							break
						}
					}
					if !found {
						continue
					}
				}
				x := v(fmt.Sprintf("unreviewed AI change to %s has %d transitive callers (limit %d)", sym.Symbol, sym.Callers, rule.Count))
				x.Commit = matchedLine.Commit
				x.Path = sym.Path
				if sym.StartLine > 0 {
					x.StartLine = sym.StartLine
					x.EndLine = max(sym.StartLine, sym.EndLine)
				} else {
					x.StartLine = matchedLine.Line
					x.EndLine = matchedLine.Line
				}
				res.Violations = append(res.Violations, x)
			}
		case RequireTestsOnAIImpact:
			if in.Approved {
				continue
			}
			hasTestChange := false
			for _, l := range in.Lines {
				if isTestPath(l.Path) {
					hasTestChange = true
					break
				}
			}
			if hasTestChange {
				continue
			}
			var prodAI []report.Line
			for _, l := range in.Lines {
				if l.Class == report.AI && !isTestPath(l.Path) && Match(rule.Glob, l.Path) {
					prodAI = append(prodAI, l)
				}
			}
			if len(prodAI) > 0 {
				runList := runs(prodAI)
				first := runList[0]
				x := v("AI modified production code without matching test changes in the range (add tests or pass --approved)")
				x.Commit = first[0].Commit
				x.Path = first[0].Path
				x.StartLine = first[0].Line
				x.EndLine = first[len(first)-1].Line
				res.Violations = append(res.Violations, x)
			}
		case RequireCheck:
			// An approval is not a test result, so Approved does not count.
			if !in.ChecksLoaded {
				res.Violations = append(res.Violations, v("no check results were given (pass --checks FILE)"))
				continue
			}
			check := verify.Evaluate([]string{rule.Name}, in.Checks, in.Tip, in.CheckOptions).Checks[0]
			if check.State != verify.Passed {
				x := v(string(check.State) + ": " + check.Reason)
				x.Commit = in.Tip
				res.Violations = append(res.Violations, x)
			}
		case RequireRelevantTests:
			// An approval is not a test result, so Approved does not count.
			res.Violations = append(res.Violations, untested(rule, in, v)...)
		case ProtectAgentConfigs:
			if in.Approved {
				continue
			}
			var hits []report.Line
			for _, l := range in.Lines {
				if l.Class == report.AI && isProtectedAgentConfig(l.Path) {
					hits = append(hits, l)
				}
			}
			for _, run := range runs(hits) {
				x := v("unreviewed AI edit to protected agent/policy configuration (rules-file backdoor protection; pass --approved)")
				x.Commit, x.Path, x.StartLine, x.EndLine = run[0].Commit, run[0].Path, run[0].Line, run[len(run)-1].Line
				res.Violations = append(res.Violations, x)
			}
		}
	}
	res.Passed = len(res.Violations) == 0
	return res, nil
}

// untested lists the changed code under rule's glob without a test that uses
// it and passed. What could not be analyzed counts as such, except files in
// which there is nothing to call, such as documents.
func untested(rule Rule, in Input, v func(string) Violation) []Violation {
	if in.Tests == nil {
		return []Violation{v("which tests use the changed code is not known: " + cmp.Or(in.TestsProblem, "nothing was analyzed"))}
	}
	var out []Violation
	add := func(file string, lines []companions.CodeLines, message, action string) {
		x := v(message)
		x.Commit, x.Path, x.Action = in.Tip, file, action
		if len(lines) > 0 {
			x.StartLine, x.EndLine = lines[0].Start, max(lines[0].Start, lines[0].End)
		}
		out = append(out, x)
	}
	for _, c := range in.Tests.Code {
		if !c.State.Proven() && Match(rule.Glob, c.File) {
			add(c.File, c.ChangedLines, c.Title()+" is not tested on this commit: "+c.Reason, c.Action)
		}
	}
	for _, s := range in.Tests.NotAnalyzed {
		if s.Reason == "unsupported_language" && !sourceCode(s.File) {
			continue
		}
		if Match(rule.Glob, s.File) {
			add(s.File, s.Lines, "its tests are not known: "+s.Why(), "check the tests of "+s.File+" yourself, or leave it out of the rule's path")
		}
	}
	return out
}

// sourceExtensions are the files of programming languages, whether or not
// Trace Graph reads them.
var sourceExtensions = map[string]bool{}

func init() {
	for _, ext := range strings.Fields(`ada adb ads asm bas bash c cc cjs clj cljc cljs cls coffee cpp cr cs cu cxx d dart
		el elm erl ex exs f f90 f95 for fs fsx gd gleam go gradle groovy h hh hpp hs hx hxx inc ino java jl js jsx kt kts lisp lua
		m mjs ml mli mm mts cts nim nix nu odin pas php pl pm proto ps1 psm1 py pyi pyx r rb rkt rs s sbt scala scm sh sol sql
		sv svelte swift tcl ts tsx v vb vhd vhdl vue wat zig zsh`) {
		sourceExtensions[ext] = true
	}
}

func sourceCode(file string) bool {
	return sourceExtensions[strings.ToLower(strings.TrimPrefix(path.Ext(file), "."))]
}

var protectedAgentConfigGlobs = []string{
	".cursorrules",
	".cursor/**",
	"CLAUDE.md",
	"**/CLAUDE.md",
	".claude/**",
	"AGENTS.md",
	"**/AGENTS.md",
	".windsurfrules",
	".windsurf/**",
	".gemini/**",
	".codex/**",
	".factory/**",
	".opencode/**",
	".kiro/**",
	".clinerules",
	".clinerules/**",
	".github/copilot-instructions.md",
	".github/instructions/**",
	".mcp.json",
	".trace-policy",
	".trace-keys",
}

func isProtectedAgentConfig(p string) bool {
	for _, g := range protectedAgentConfigGlobs {
		if Match(g, p) {
			return true
		}
	}
	return false
}

func isTestPath(p string) bool {
	lower := strings.ToLower(p)
	base := path.Base(lower)
	if strings.HasSuffix(base, "_test.go") ||
		strings.Contains(base, ".test.") ||
		strings.Contains(base, ".spec.") ||
		strings.HasPrefix(base, "test_") ||
		strings.HasSuffix(base, "_test.py") ||
		strings.HasSuffix(base, "_test.rs") {
		return true
	}
	for _, seg := range strings.Split(lower, "/") {
		if seg == "test" || seg == "tests" || seg == "__tests__" || seg == "spec" {
			return true
		}
	}
	return false
}

func message(rule Rule, l report.Line, trustTrailers bool) string {
	switch rule.Kind {
	case ForbidAgent:
		return "lines written by " + l.Agent
	case ForbidModel:
		return "lines written with " + l.Model
	}
	if trustTrailers {
		return "AI lines without a human review (a " + ReviewTrailer + " trailer or --approved)"
	}
	return "AI lines without a verified human review (pass --approved)"
}

func modelMatches(pattern, model string) bool {
	if model == "" {
		return false
	}
	if ok, _ := path.Match(pattern, model); ok {
		return true
	}
	if _, name, found := strings.Cut(model, "/"); found && !strings.Contains(pattern, "/") {
		ok, _ := path.Match(pattern, name)
		return ok
	}
	return false
}

// runs groups lines into contiguous ranges per path and commit, in path
// order.
func runs(lines []report.Line) [][]report.Line {
	sort.Slice(lines, func(i, j int) bool {
		a, b := lines[i], lines[j]
		if a.Path != b.Path {
			return a.Path < b.Path
		}
		if a.Commit != b.Commit {
			return a.Commit < b.Commit
		}
		return a.Line < b.Line
	})
	var out [][]report.Line
	for _, l := range lines {
		if n := len(out); n > 0 {
			last := out[n-1][len(out[n-1])-1]
			if last.Commit == l.Commit && last.Path == l.Path && last.Line+1 == l.Line {
				out[n-1] = append(out[n-1], l)
				continue
			}
		}
		out = append(out, []report.Line{l})
	}
	return out
}
