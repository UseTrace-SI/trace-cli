package review

import (
	"strings"
	"testing"
)

func TestMatchRulePath(t *testing.T) {
	for _, tc := range []struct {
		pattern, name string
		want          bool
	}{
		{"**", "a.go", true},
		{"**", "dir/a.go", true},
		{"*", "a.go", true},
		{"*", "dir/a.go", false},
		{"*.go", "a.go", true},
		{"*.go", "dir/a.go", false},
		{"**/*.go", "a.go", true},
		{"**/*.go", "dir/a.go", true},
		{"**/*.go", "a/b/c.go", true},
		{"**/*.go", "a/b/c.md", false},
		{"internal/**", "internal/a.go", true},
		{"internal/**", "internal/store/b.go", true},
		{"internal/**", "docs/a.go", false},
		{"internal/**", "internal", true},
		{"internal/**", "internalx/a.go", false},
		{"docs/**/*.md", "docs/a.md", true},
		{"docs/**/*.md", "docs/x/y.md", true},
		{"docs/**/*.md", "docs/x/y.txt", false},
		{"a/**/b", "a/b", true},
		{"a/**/b", "a/x/b", true},
		{"a/**/b", "a/x/y/b", true},
		{"a/**/b", "a/x/y/c", false},
		{"a/**/**/b", "a/x/b", true},
		{"file?.go", "file1.go", true},
		{"file?.go", "file12.go", false},
		{"[ab].go", "a.go", true},
		{"[ab].go", "c.go", false},
		{"[", "a.go", false},
		{"", "a.go", false},
		{"**", "", false},
		{"/a/b", "a/b", true},
		{"a/b/", "a/b", true},
	} {
		if got := MatchRulePath(tc.pattern, tc.name); got != tc.want {
			t.Errorf("MatchRulePath(%q, %q) = %v, want %v", tc.pattern, tc.name, got, tc.want)
		}
	}
}

func TestMatchRulePathIsBoundedForAdversarialPatterns(t *testing.T) {
	// A pattern full of ** must not blow up exponentially.
	pattern := strings.Repeat("**/", 24) + "x"
	if MatchRulePath(pattern, strings.Repeat("a/", 24)+"y") {
		t.Fatal("unexpected match")
	}
	if !MatchRulePath(pattern, strings.Repeat("a/", 40)+"x") {
		t.Fatal("expected a match")
	}
}

func TestSplitRuleSections(t *testing.T) {
	doc := "General rules.\n" +
		"[trace-rules applies=internal/**]\n" +
		"Internal rules.\n\n" +
		"[trace-rules applies=\"docs/**/*.md\"]\n" +
		"Docs rules.\n" +
		"[trace-rules]\n" +
		"Back to the default.\n"
	sections, err := SplitRuleSections(doc, "**")
	if err != nil {
		t.Fatal(err)
	}
	want := []RuleSection{
		{Glob: "**", Text: "General rules."},
		{Glob: "internal/**", Text: "Internal rules."},
		{Glob: "docs/**/*.md", Text: "Docs rules."},
		{Glob: "**", Text: "Back to the default."},
	}
	if len(sections) != len(want) {
		t.Fatalf("sections = %+v", sections)
	}
	for i := range want {
		if sections[i] != want[i] {
			t.Errorf("section %d = %+v, want %+v", i, sections[i], want[i])
		}
	}

	plain, err := SplitRuleSections("Only text.\n", "src/**")
	if err != nil || len(plain) != 1 || plain[0] != (RuleSection{Glob: "src/**", Text: "Only text."}) {
		t.Fatalf("plain document = %+v, %v", plain, err)
	}
	empty, err := SplitRuleSections("\n\n[trace-rules applies=a/**]\n  \n", "**")
	if err != nil || len(empty) != 0 {
		t.Fatalf("empty document = %+v, %v", empty, err)
	}
}

func TestSplitRuleSectionsRejectsMalformedMarkers(t *testing.T) {
	for _, tc := range []struct{ doc, want string }{
		{"[trace-rules applies=a/**\n", "must end with ]"},
		{"[trace-rules applies=]\n", "glob is empty"},
		{"[trace-rules scope=a/**]\n", "takes applies=GLOB"},
		{"[trace-rules applies=/" + strings.Repeat("a", MaxRuleGlobBytes) + "]\n", "at most 512 bytes"},
		{"[trace-rules applies=a/../b]\n", "repository-relative"},
	} {
		_, err := SplitRuleSections(tc.doc, "**")
		if tc.want == "" {
			if err != nil {
				t.Errorf("%q: unexpected error %v", tc.doc, err)
			}
			continue
		}
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%q: error = %v, want %q", tc.doc, err, tc.want)
		}
	}
}

func TestSplitRuleSectionsCapsMarkers(t *testing.T) {
	doc := strings.Repeat("[trace-rules applies=a/**]\ntext\n", MaxRuleSections+1)
	if _, err := SplitRuleSections(doc, "**"); err == nil || !strings.Contains(err.Error(), "sections") {
		t.Fatalf("error = %v", err)
	}
}
