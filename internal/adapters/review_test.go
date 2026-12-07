package adapters

import (
	"slices"
	"testing"
)

func TestReviewNames(t *testing.T) {
	want := []string{"claude-code", "codex", "continue", "vibe", "crush", "aider"}
	if got := ReviewNames(); !slices.Equal(got, want) {
		t.Fatalf("ReviewNames() = %v, want %v", got, want)
	}
}

func TestReviewLaunchFor(t *testing.T) {
	for _, tc := range []struct {
		name   string
		prompt string
		binary string
		args   []string
		stdin  bool
		ok     bool
	}{
		{"claude-code", "review", "claude", []string{"--print", "--output-format", "text", "--tools", "", "--strict-mcp-config", "--no-session-persistence"}, true, true},
		{"codex", "review", "codex", []string{"exec", "--sandbox", "read-only", "--ephemeral", "--color", "never", "-"}, true, true},
		{"continue", "review this", "cn", []string{"-p", "review this"}, false, true},
		{"vibe", "review this", "vibe", []string{"-p", "review this"}, false, true},
		{"crush", "review this", "crush", []string{"run", "--", "review this"}, false, true},
		{"aider", "review this", "aider", []string{"--no-auto-commits", "--no-dirty-commits", "--message=review this"}, false, true},
		{"cursor", "review", "", nil, false, false},
		{"unknown", "review", "", nil, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := ReviewLaunchFor(tc.name, tc.prompt)
			if ok != tc.ok {
				t.Fatalf("ok = %t, want %t", ok, tc.ok)
			}
			if !ok {
				return
			}
			if got.Binary != tc.binary || got.Stdin != tc.stdin || !slices.Equal(got.Args, tc.args) {
				t.Fatalf("launch = %+v, want %s %v stdin=%t", got, tc.binary, tc.args, tc.stdin)
			}
		})
	}
}
