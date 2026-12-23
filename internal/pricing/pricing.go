// Package pricing estimates turn USD cost offline from normalized token usage
// and model identifiers. It makes zero network calls. Repositories can override
// or add rates in .trace/pricing.json.
package pricing

import (
	"encoding/json"
	"io"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/UseTrace-SI/trace-cli/internal/repo"
)

const (
	SourceCatalog  = "catalog"
	SourceOverride = "override"
	SourceReported = "reported"

	maxOverrideBytes = 256 << 10
)

// Usage holds normalized token counts for one turn.
// InputTokens is non-cached input tokens; CacheReadTokens and CacheWriteTokens
// are billed at their respective cache rates. OutputTokens is total billable
// output tokens (including reasoning tokens when a provider bills them as
// output); ReasoningTokens is tracked for observability and only billed
// separately when Rate.ReasoningPerMillion > 0.
type Usage struct {
	InputTokens      int64
	OutputTokens     int64
	CacheReadTokens  int64
	CacheWriteTokens int64
	ReasoningTokens  int64
}

// NonZero reports whether any token count is positive.
func (u Usage) NonZero() bool {
	return u.InputTokens > 0 || u.OutputTokens > 0 || u.CacheReadTokens > 0 || u.CacheWriteTokens > 0 || u.ReasoningTokens > 0
}

// Rate defines USD prices per 1,000,000 tokens for a model.
type Rate struct {
	InputPerMillion      float64 `json:"input_per_million"`
	OutputPerMillion     float64 `json:"output_per_million"`
	CacheReadPerMillion  float64 `json:"cache_read_per_million,omitempty"`
	CacheWritePerMillion float64 `json:"cache_write_per_million,omitempty"`
	ReasoningPerMillion  float64 `json:"reasoning_per_million,omitempty"`
}

// Cost calculates USD cost for u using r, rounded to 6 decimal places.
func (r Rate) Cost(u Usage) float64 {
	var total float64
	if u.InputTokens > 0 && r.InputPerMillion > 0 {
		total += float64(u.InputTokens) * r.InputPerMillion
	}
	if u.OutputTokens > 0 && r.OutputPerMillion > 0 {
		total += float64(u.OutputTokens) * r.OutputPerMillion
	}
	if u.CacheReadTokens > 0 && r.CacheReadPerMillion > 0 {
		total += float64(u.CacheReadTokens) * r.CacheReadPerMillion
	}
	if u.CacheWriteTokens > 0 && r.CacheWritePerMillion > 0 {
		total += float64(u.CacheWriteTokens) * r.CacheWritePerMillion
	}
	if u.ReasoningTokens > 0 && r.ReasoningPerMillion > 0 {
		total += float64(u.ReasoningTokens) * r.ReasoningPerMillion
	}
	return math.Round(total) / 1_000_000.0
}

type catalogEntry struct {
	prefix string
	rate   Rate
}

// builtinCatalog lists well-known models. Rates are USD per 1M tokens, and a
// cache write is priced as one of five minutes. Teams with custom or
// negotiated rates can override any prefix in .trace/pricing.json.
//
// Claude rates: https://platform.claude.com/docs/en/about-claude/pricing, read
// on 2026-12-23. Claude Haiku 5.5 is left out: its rate depends on the length
// of each prompt, and Trace knows only the sum of a turn.
var builtinCatalog = []catalogEntry{
	// Anthropic Claude
	{"claude-fable-5-2", Rate{InputPerMillion: 8.00, OutputPerMillion: 40.00, CacheReadPerMillion: 0.20, CacheWritePerMillion: 10.00}},
	{"claude-mythos-5-2", Rate{InputPerMillion: 8.00, OutputPerMillion: 40.00, CacheReadPerMillion: 0.20, CacheWritePerMillion: 10.00}},
	{"claude-fable-5-1", Rate{InputPerMillion: 10.00, OutputPerMillion: 50.00, CacheReadPerMillion: 0.25, CacheWritePerMillion: 12.50}},
	{"claude-mythos-5-1", Rate{InputPerMillion: 10.00, OutputPerMillion: 50.00, CacheReadPerMillion: 0.25, CacheWritePerMillion: 12.50}},
	{"claude-fable-5", Rate{InputPerMillion: 10.00, OutputPerMillion: 50.00, CacheReadPerMillion: 1.00, CacheWritePerMillion: 12.50}},
	{"claude-mythos-5", Rate{InputPerMillion: 10.00, OutputPerMillion: 50.00, CacheReadPerMillion: 1.00, CacheWritePerMillion: 12.50}},
	{"claude-opus-5-6", Rate{InputPerMillion: 4.00, OutputPerMillion: 20.00, CacheReadPerMillion: 0.20, CacheWritePerMillion: 5.00}},
	{"claude-opus-5-5", Rate{InputPerMillion: 4.00, OutputPerMillion: 20.00, CacheReadPerMillion: 0.20, CacheWritePerMillion: 5.00}},
	{"claude-opus-5", Rate{InputPerMillion: 5.00, OutputPerMillion: 25.00, CacheReadPerMillion: 0.50, CacheWritePerMillion: 6.25}},
	{"claude-opus-4-8", Rate{InputPerMillion: 5.00, OutputPerMillion: 25.00, CacheReadPerMillion: 0.50, CacheWritePerMillion: 6.25}},
	{"claude-opus-4-7", Rate{InputPerMillion: 5.00, OutputPerMillion: 25.00, CacheReadPerMillion: 0.50, CacheWritePerMillion: 6.25}},
	{"claude-opus-4-6", Rate{InputPerMillion: 5.00, OutputPerMillion: 25.00, CacheReadPerMillion: 0.50, CacheWritePerMillion: 6.25}},
	{"claude-opus-4-5", Rate{InputPerMillion: 5.00, OutputPerMillion: 25.00, CacheReadPerMillion: 0.50, CacheWritePerMillion: 6.25}},
	{"claude-opus-4-1", Rate{InputPerMillion: 15.00, OutputPerMillion: 75.00, CacheReadPerMillion: 1.50, CacheWritePerMillion: 18.75}},
	{"claude-opus-4-0", Rate{InputPerMillion: 15.00, OutputPerMillion: 75.00, CacheReadPerMillion: 1.50, CacheWritePerMillion: 18.75}},
	{"claude-opus-4", Rate{InputPerMillion: 15.00, OutputPerMillion: 75.00, CacheReadPerMillion: 1.50, CacheWritePerMillion: 18.75}},
	{"claude-sonnet-5-6", Rate{InputPerMillion: 2.00, OutputPerMillion: 10.00, CacheReadPerMillion: 0.10, CacheWritePerMillion: 2.50}},
	{"claude-sonnet-5-5", Rate{InputPerMillion: 2.00, OutputPerMillion: 10.00, CacheReadPerMillion: 0.10, CacheWritePerMillion: 2.50}},
	{"claude-sonnet-5", Rate{InputPerMillion: 2.00, OutputPerMillion: 10.00, CacheReadPerMillion: 0.20, CacheWritePerMillion: 2.50}},
	{"claude-sonnet-4-6", Rate{InputPerMillion: 3.00, OutputPerMillion: 15.00, CacheReadPerMillion: 0.30, CacheWritePerMillion: 3.75}},
	{"claude-sonnet-4-5", Rate{InputPerMillion: 3.00, OutputPerMillion: 15.00, CacheReadPerMillion: 0.30, CacheWritePerMillion: 3.75}},
	{"claude-sonnet-4-0", Rate{InputPerMillion: 3.00, OutputPerMillion: 15.00, CacheReadPerMillion: 0.30, CacheWritePerMillion: 3.75}},
	{"claude-sonnet-4", Rate{InputPerMillion: 3.00, OutputPerMillion: 15.00, CacheReadPerMillion: 0.30, CacheWritePerMillion: 3.75}},
	{"claude-3-7-sonnet", Rate{InputPerMillion: 3.00, OutputPerMillion: 15.00, CacheReadPerMillion: 0.30, CacheWritePerMillion: 3.75}},
	{"claude-3-5-sonnet", Rate{InputPerMillion: 3.00, OutputPerMillion: 15.00, CacheReadPerMillion: 0.30, CacheWritePerMillion: 3.75}},
	{"claude-haiku-4-5", Rate{InputPerMillion: 1.00, OutputPerMillion: 5.00, CacheReadPerMillion: 0.10, CacheWritePerMillion: 1.25}},
	{"claude-3-5-haiku", Rate{InputPerMillion: 0.80, OutputPerMillion: 4.00, CacheReadPerMillion: 0.08, CacheWritePerMillion: 1.00}},
	// OpenAI GPT / Codex / o-series
	{"gpt-5.2-codex", Rate{InputPerMillion: 1.75, OutputPerMillion: 14.00, CacheReadPerMillion: 0.175}},
	{"gpt-5-codex", Rate{InputPerMillion: 1.25, OutputPerMillion: 10.00, CacheReadPerMillion: 0.125}},
	{"gpt-5.2", Rate{InputPerMillion: 1.75, OutputPerMillion: 14.00, CacheReadPerMillion: 0.175}},
	{"gpt-5-mini", Rate{InputPerMillion: 0.25, OutputPerMillion: 2.00, CacheReadPerMillion: 0.025}},
	{"gpt-5", Rate{InputPerMillion: 1.25, OutputPerMillion: 10.00, CacheReadPerMillion: 0.125}},
	{"gpt-4.1-mini", Rate{InputPerMillion: 0.40, OutputPerMillion: 1.60, CacheReadPerMillion: 0.10}},
	{"gpt-4.1-nano", Rate{InputPerMillion: 0.10, OutputPerMillion: 0.40, CacheReadPerMillion: 0.025}},
	{"gpt-4.1", Rate{InputPerMillion: 2.00, OutputPerMillion: 8.00, CacheReadPerMillion: 0.50}},
	{"gpt-4o-mini", Rate{InputPerMillion: 0.15, OutputPerMillion: 0.60, CacheReadPerMillion: 0.075}},
	{"gpt-4o", Rate{InputPerMillion: 2.50, OutputPerMillion: 10.00, CacheReadPerMillion: 1.25}},
	{"codex-mini", Rate{InputPerMillion: 1.50, OutputPerMillion: 6.00, CacheReadPerMillion: 0.375}},
	{"o4-mini", Rate{InputPerMillion: 1.10, OutputPerMillion: 4.40, CacheReadPerMillion: 0.275}},
	{"o3-mini", Rate{InputPerMillion: 1.10, OutputPerMillion: 4.40, CacheReadPerMillion: 0.55}},
	{"o3", Rate{InputPerMillion: 2.00, OutputPerMillion: 8.00, CacheReadPerMillion: 0.50}},
	// Google Gemini
	{"gemini-2.5-pro", Rate{InputPerMillion: 1.25, OutputPerMillion: 10.00, CacheReadPerMillion: 0.3125}},
	{"gemini-2.5-flash", Rate{InputPerMillion: 0.30, OutputPerMillion: 2.50, CacheReadPerMillion: 0.075}},
	{"gemini-2.0-flash", Rate{InputPerMillion: 0.10, OutputPerMillion: 0.40, CacheReadPerMillion: 0.025}},
	// DeepSeek
	{"deepseek-reasoner", Rate{InputPerMillion: 0.55, OutputPerMillion: 2.19, CacheReadPerMillion: 0.14}},
	{"deepseek-chat", Rate{InputPerMillion: 0.27, OutputPerMillion: 1.10, CacheReadPerMillion: 0.07}},
}

// NormalizeModel strips provider routing prefixes (e.g. "anthropic/",
// "openrouter/anthropic/") and normalizes case and dots/underscores for
// catalog lookup.
func NormalizeModel(model string) string {
	s := strings.ToLower(strings.TrimSpace(model))
	if s == "" {
		return ""
	}
	if idx := strings.LastIndexByte(s, '/'); idx >= 0 && idx+1 < len(s) {
		s = s[idx+1:]
	}
	if idx := strings.IndexByte(s, ':'); idx > 0 {
		s = s[:idx]
	}
	return s
}

func lookupMap(rates map[string]Rate, model string) (Rate, bool) {
	if len(rates) == 0 {
		return Rate{}, false
	}
	raw := strings.ToLower(strings.TrimSpace(model))
	norm := NormalizeModel(model)
	// Exact match (full or normalized) takes precedence.
	if r, ok := rates[raw]; ok {
		return r, true
	}
	if r, ok := rates[norm]; ok {
		return r, true
	}
	// Longest prefix match against normalized keys.
	var bestLen int
	var best Rate
	for k, r := range rates {
		kn := NormalizeModel(k)
		if kn == "" {
			continue
		}
		if strings.HasPrefix(norm, kn) && len(kn) > bestLen {
			if len(norm) == len(kn) || norm[len(kn)] == '-' || norm[len(kn)] == '.' || norm[len(kn)] == '@' {
				bestLen = len(kn)
				best = r
			}
		}
	}
	if bestLen > 0 {
		return best, true
	}
	return Rate{}, false
}

// LookupBuiltin returns the built-in offline pricing rate for model, if known.
func LookupBuiltin(model string) (Rate, bool) {
	norm := NormalizeModel(model)
	if norm == "" {
		return Rate{}, false
	}
	// Also normalize dotted Claude versions like claude-sonnet-4.5 -> claude-sonnet-4-5.
	alt := strings.ReplaceAll(norm, ".", "-")
	for _, entry := range builtinCatalog {
		for _, cand := range []string{norm, alt} {
			if rest, ok := strings.CutPrefix(cand, entry.prefix); ok && sameModel.MatchString(rest) {
				return entry.rate, true
			}
		}
	}
	return Rate{}, false
}

// sameModel matches what can follow a model's name without making it another
// model: a release date, an alias, a context size or a reasoning effort. A
// further version number or a word such as mini, pro or fast has its own price.
var sameModel = regexp.MustCompile(`^(?:[-@](?:\d{8}|\d{4}-\d{2}-\d{2}|latest|default))?(?:-v\d+)?(?:-preview(?:-\d{2}-\d{2,4})?)?(?:-(?:thinking|minimal|low|medium|high|xhigh))?(?:\[1m\])?$`)

// LoadOverrides reads optional per-repository model pricing overrides from
// <root>/.trace/pricing.json. Missing or unreadable files return nil.
func LoadOverrides(root string) map[string]Rate {
	if root == "" {
		return nil
	}
	f, err := os.Open(filepath.Join(repo.TraceDir(root), "pricing.json"))
	if err != nil {
		return nil
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxOverrideBytes+1))
	if err != nil || len(b) > maxOverrideBytes {
		return nil
	}
	var raw map[string]Rate
	if err := json.Unmarshal(b, &raw); err != nil {
		return nil
	}
	out := make(map[string]Rate, len(raw))
	for k, r := range raw {
		if k = strings.ToLower(strings.TrimSpace(k)); k != "" && validRate(r) {
			out[k] = r
		}
	}
	return out
}

func validRate(r Rate) bool {
	for _, v := range []float64{r.InputPerMillion, r.OutputPerMillion, r.CacheReadPerMillion, r.CacheWritePerMillion, r.ReasoningPerMillion} {
		if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
			return false
		}
	}
	return true
}

// Estimate computes the USD cost for model and usage using .trace/pricing.json
// overrides first and the built-in offline catalog second. Unknown models or
// zero usage return (0, "", false).
func Estimate(root, model string, u Usage) (costUSD float64, source string, ok bool) {
	if model == "" || !u.NonZero() {
		return 0, "", false
	}
	if overrides := LoadOverrides(root); len(overrides) > 0 {
		if r, found := lookupMap(overrides, model); found {
			return r.Cost(u), SourceOverride, true
		}
	}
	if r, found := LookupBuiltin(model); found {
		return r.Cost(u), SourceCatalog, true
	}
	return 0, "", false
}
