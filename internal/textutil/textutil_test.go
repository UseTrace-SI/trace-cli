package textutil

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestTruncate(t *testing.T) {
	for _, tc := range []struct {
		name string
		in   string
		max  int
		want string
	}{
		{"empty", "", 5, ""},
		{"shorter than limit", "abc", 5, "abc"},
		{"exact limit", "abcde", 5, "abcde"},
		{"cuts ascii", "abcdef", 3, "abc"},
		{"zero limit", "abc", 0, ""},
		{"negative limit", "abc", -1, ""},
		{"multibyte", "héllo", 2, "hé"},
		{"emoji", "🙂🙂🙂", 2, "🙂🙂"},
		{"combining marks are separate runes", "e\u0301x", 1, "e"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := Truncate(tc.in, tc.max); got != tc.want {
				t.Fatalf("Truncate(%q, %d) = %q, want %q", tc.in, tc.max, got, tc.want)
			}
		})
	}
}

func TestTruncateBytes(t *testing.T) {
	for _, tc := range []struct {
		name string
		in   string
		max  int
		want string
	}{
		{"empty", "", 5, ""},
		{"fits", "abc", 5, "abc"},
		{"ascii cut", "abcdef", 3, "abc"},
		{"zero limit", "abc", 0, ""},
		{"whole multibyte", "héllo", 3, "hé"},
		{"partial multibyte trimmed", "héllo", 2, "h"},
		{"emoji trimmed", "🙂", 3, ""},
		{"emoji fits", "🙂", 4, "🙂"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := TruncateBytes(tc.in, tc.max)
			if got != tc.want {
				t.Fatalf("TruncateBytes(%q, %d) = %q, want %q", tc.in, tc.max, got, tc.want)
			}
			if !utf8.ValidString(got) {
				t.Fatalf("TruncateBytes(%q, %d) = invalid UTF-8 %q", tc.in, tc.max, got)
			}
			if len(got) > tc.max {
				t.Fatalf("TruncateBytes(%q, %d) returned %d bytes", tc.in, tc.max, len(got))
			}
		})
	}
}

func TestTruncateBytesLargeMultibyteInput(t *testing.T) {
	in := strings.Repeat("🙂", 2000)
	got := TruncateBytes(in, 4001)
	if len(got) != 4000 || !utf8.ValidString(got) {
		t.Fatalf("got %d bytes, valid=%t", len(got), utf8.ValidString(got))
	}
	if !strings.HasPrefix(in, got) {
		t.Fatal("truncation did not preserve a prefix of the input")
	}
}

func TestIntent(t *testing.T) {
	long := strings.Repeat("word ", 30)
	for _, tc := range []struct{ prompt, want string }{
		{"", ""},
		{"   \n\t ", ""},
		{"Fix the parser in internal/x.go so it accepts tabs. Then run the tests.", "Fix the parser in internal/x.go so it accepts tabs."},
		{"Hi. Please rename the helper", "Hi. Please rename the helper"},
		{"Why does the build fail? It worked yesterday.", "Why does the build fail?"},
		{"Add retries\nto the client\n\nDetails: use backoff.", "Add retries to the client"},
		{"Windows\r\nline\r\n\r\nnext", "Windows line"},
		{"tab\tand\x00control\x1b[31m", "tab and control [31m"},
		{"Version 1.2.3 of the tool is released", "Version 1.2.3 of the tool is released"},
		{"Ends with a stop at the very end.", "Ends with a stop at the very end."},
		// Characters, not bytes: 14 characters (28 bytes) precede the stop.
		{"Почини разбор. Потом тесты.", "Почини разбор. Потом тесты."},
		{"Почини разбор вкладок. Потом тесты.", "Почини разбор вкладок."},
		{"0123456789012345678. ends early? no", "0123456789012345678. ends early?"},
		// 99 runes are twenty "word"s and the spaces between them.
		{long, strings.TrimSpace(strings.Repeat("word ", 20)) + "…"},
		{strings.Repeat("é", 150), strings.Repeat("é", 99) + "…"},
	} {
		got := Intent(tc.prompt)
		if got != tc.want {
			t.Errorf("Intent(%q) = %q, want %q", tc.prompt, got, tc.want)
		}
		if utf8.RuneCountInString(got) > IntentRunes || !utf8.ValidString(got) {
			t.Errorf("Intent(%q) = %q is too long or invalid", tc.prompt, got)
		}
	}
}

func TestLazyMatcher(t *testing.T) {
	match := LazyMatcher(`^[A-Za-z0-9_-]{1,128}$`)
	for _, s := range []string{"", "a/b", "a\\b", "é", "a\n", strings.Repeat("a", 129)} {
		if match(s) {
			t.Errorf("unexpected match for %q", s)
		}
	}
	if !match("aA-1_") || !match(strings.Repeat("a", 128)) {
		t.Fatal("valid ID rejected")
	}
}
