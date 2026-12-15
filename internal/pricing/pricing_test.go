package pricing

import (
	"math"
	"os"
	"path/filepath"
	"testing"
)

func TestEstimateBuiltinModelsAndCachePricing(t *testing.T) {
	u := Usage{
		InputTokens:      100_000,
		OutputTokens:     20_000,
		CacheReadTokens:  500_000,
		CacheWriteTokens: 50_000,
	}
	// claude-sonnet-4-5-20250929: in=3, out=15, cache_read=0.30, cache_write=3.75 per 1M
	// = 0.30 + 0.30 + 0.15 + 0.1875 = 0.9375 USD
	cost, src, ok := Estimate("", "anthropic/claude-sonnet-4-5-20250929", u)
	if !ok || src != SourceCatalog {
		t.Fatalf("ok=%v src=%q", ok, src)
	}
	if math.Abs(cost-0.9375) > 1e-6 {
		t.Fatalf("cost = %.6f, want 0.9375", cost)
	}

	// Dotted Claude version alias + Codex model
	if c, s, ok := Estimate("", "claude-sonnet-4.5", Usage{InputTokens: 1_000_000}); !ok || s != SourceCatalog || math.Abs(c-3.0) > 1e-6 {
		t.Fatalf("claude-sonnet-4.5: cost=%.6f src=%q ok=%v", c, s, ok)
	}
	if c, s, ok := Estimate("", "gpt-5.2-codex", Usage{InputTokens: 1_000_000, OutputTokens: 1_000_000, CacheReadTokens: 1_000_000}); !ok || s != SourceCatalog || math.Abs(c-15.925) > 1e-6 {
		t.Fatalf("gpt-5.2-codex: cost=%.6f src=%q ok=%v", c, s, ok)
	}

	// Unknown model never fabricates a cost.
	if c, s, ok := Estimate("", "local/my-custom-llama", u); ok || c != 0 || s != "" {
		t.Fatalf("unknown model fabricated cost: c=%f s=%q ok=%v", c, s, ok)
	}
}

func TestEstimateOverridesFromTracePricingJSON(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, ".trace"), 0700); err != nil {
		t.Fatal(err)
	}
	cfg := `{
		"claude-sonnet-4-5": {"input_per_million": 2.0, "output_per_million": 10.0, "cache_read_per_million": 0.2},
		"local-qwen": {"input_per_million": 0.0, "output_per_million": 0.0}
	}`
	if err := os.WriteFile(filepath.Join(root, ".trace", "pricing.json"), []byte(cfg), 0600); err != nil {
		t.Fatal(err)
	}
	cost, src, ok := Estimate(root, "claude-sonnet-4-5-20250929", Usage{InputTokens: 500_000, OutputTokens: 100_000})
	if !ok || src != SourceOverride || math.Abs(cost-2.0) > 1e-6 {
		t.Fatalf("override failed: cost=%.6f src=%q ok=%v", cost, src, ok)
	}
	// Local $0 override is recognized cleanly with SourceOverride.
	cost, src, ok = Estimate(root, "local-qwen", Usage{InputTokens: 10_000, OutputTokens: 5_000})
	if !ok || src != SourceOverride || cost != 0 {
		t.Fatalf("zero-cost override failed: cost=%.6f src=%q ok=%v", cost, src, ok)
	}
}
