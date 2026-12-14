package event

import (
	"strings"
	"testing"
)

func TestCleanModel(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"claude-opus-5-5", "claude-opus-5-5"},
		{" gpt-5.2-codex ", "gpt-5.2-codex"},
		{"openrouter/qwen/qwen3:8b", "openrouter/qwen/qwen3:8b"},
		{"models/gemini-3-pro@001", "models/gemini-3-pro@001"},
		{"<synthetic>", ""},
		{"", ""},
		{"claude opus", ""},
		{"model\nwith newline", ""},
		{"sk-" + strings.Repeat("a", 40), ""},
		{strings.Repeat("m", MaxModelLen+1), ""},
	} {
		if got := CleanModel(tc.in); got != tc.want {
			t.Errorf("CleanModel(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestSanitizedCleansModel(t *testing.T) {
	ev := Event{Kind: TurnEnd, Model: "<synthetic>"}
	if got := ev.Sanitized().Model; got != "" {
		t.Fatalf("model = %q", got)
	}
	ev.Model = "claude-sonnet-5-5"
	if got := ev.Sanitized().Model; got != "claude-sonnet-5-5" {
		t.Fatalf("model = %q", got)
	}
}
