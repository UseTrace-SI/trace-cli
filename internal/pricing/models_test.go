package pricing

import "testing"

func TestBuiltinRatesAreOfTheVeryModel(t *testing.T) {
	for model, input := range map[string]float64{
		"claude-opus-4-8": 5, "claude-opus-4.7": 5, "claude-opus-4-7-20260401": 5, "claude-opus-4-1-20250805": 15, "claude-opus-4-20250514": 15,
		"claude-opus-5-6": 4, "claude-opus-5": 5, "claude-opus-5-6[1m]": 4, "anthropic/claude-sonnet-5-6": 2, "claude-fable-5-2": 8, "claude-fable-5": 10,
		"claude-sonnet-4@20250514": 3, "claude-3-5-haiku-latest": 0.8, "gpt-5-2025-08-07": 1.25, "gpt-5-codex-high": 1.25, "gemini-2.5-pro-preview-05-06": 1.25,
		// Models of their own, whose rates are not listed.
		"claude-opus-4-9": -1, "claude-opus-6": -1, "claude-haiku-5-5": -1, "claude-opus-5-6-fast": -1, "gpt-5-pro": -1, "gpt-5-nano": -1, "gpt-5.1": -1,
		"o3-pro": -1, "gemini-2.5-flash-lite": -1, "gpt-4o-audio-preview": -1,
	} {
		rate, ok := LookupBuiltin(model)
		if ok != (input >= 0) || ok && rate.InputPerMillion != input {
			t.Errorf("%s: %v %v, want %v", model, rate.InputPerMillion, ok, input)
		}
	}
}
