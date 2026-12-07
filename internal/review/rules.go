package review

import (
	"fmt"
	"path"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Bounds for repository-supplied review rules. They are untrusted text, so
// every part is validated and capped before it reaches a prompt.
const (
	MaxRuleGlobBytes = 512
	MaxRuleSections  = 256
)

// RuleSection is one block of review rules and the repository path glob it
// applies to. Glob "" is never produced; a section without an explicit scope
// inherits the document's default.
type RuleSection struct {
	Glob string `json:"glob"`
	Text string `json:"-"`
}

// SplitRuleSections splits a rules document on marker lines of the form
//
//	[trace-rules applies=GLOB]
//
// Text before the first marker (or the whole document when there is none)
// belongs to defaultGlob. A marker without applies= resets to defaultGlob.
// The glob may be double-quoted when it contains spaces. Markers are an
// explicit syntax: prose that merely mentions "trace-rules" is left alone.
func SplitRuleSections(document, defaultGlob string) ([]RuleSection, error) {
	if defaultGlob == "" {
		defaultGlob = "**"
	}
	sections := make([]RuleSection, 0, 4)
	glob := defaultGlob
	var body strings.Builder
	flush := func() {
		text := strings.Trim(body.String(), "\n")
		body.Reset()
		if strings.TrimSpace(text) == "" {
			return
		}
		sections = append(sections, RuleSection{Glob: glob, Text: text})
	}
	lines := strings.Split(document, "\n")
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if !strings.HasPrefix(trimmed, "[trace-rules") {
			body.WriteString(line)
			if i < len(lines)-1 {
				body.WriteByte('\n')
			}
			continue
		}
		if !strings.HasSuffix(trimmed, "]") {
			return nil, fmt.Errorf("line %d: a trace-rules marker must end with ]", i+1)
		}
		inner := strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(trimmed, "[trace-rules"), "]"))
		next := defaultGlob
		switch {
		case inner == "":
		case strings.HasPrefix(inner, "applies="):
			value := strings.TrimSpace(strings.TrimPrefix(inner, "applies="))
			if len(value) >= 2 && value[0] == '"' && value[len(value)-1] == '"' {
				value = value[1 : len(value)-1]
			}
			if value == "" {
				return nil, fmt.Errorf("line %d: the applies= glob is empty", i+1)
			}
			if err := validateRuleGlob(value); err != nil {
				return nil, fmt.Errorf("line %d: %w", i+1, err)
			}
			next = value
		default:
			return nil, fmt.Errorf("line %d: a trace-rules marker takes applies=GLOB", i+1)
		}
		flush()
		glob = next
		if len(sections) > MaxRuleSections {
			return nil, fmt.Errorf("review rules have more than %d sections", MaxRuleSections)
		}
	}
	flush()
	if len(sections) > MaxRuleSections {
		return nil, fmt.Errorf("review rules have more than %d sections", MaxRuleSections)
	}
	return sections, nil
}

func validateRuleGlob(glob string) error {
	if len(glob) > MaxRuleGlobBytes || !utf8.ValidString(glob) ||
		strings.ContainsFunc(glob, func(r rune) bool { return r == 0 || unicode.IsControl(r) }) {
		return fmt.Errorf("an applies= glob must be UTF-8 text of at most %d bytes", MaxRuleGlobBytes)
	}
	if strings.Contains(glob, "//") || strings.HasPrefix(glob, "/") {
		return fmt.Errorf("an applies= glob must be a repository-relative path pattern")
	}
	for _, segment := range strings.Split(glob, "/") {
		if segment == "." || segment == ".." {
			return fmt.Errorf("an applies= glob must be a repository-relative path pattern")
		}
	}
	return nil
}

// MatchRulePath reports whether a repository-relative slash path matches a
// rule glob. "*" and "?" stay within one path segment, "**" matches zero or
// more segments, and character classes follow path.Match. Matching is
// case-sensitive, like Git paths.
func MatchRulePath(pattern, name string) bool {
	if pattern == "" || name == "" {
		return false
	}
	pattern = strings.Trim(pattern, "/")
	name = strings.Trim(name, "/")
	if pattern == "" || name == "" {
		return false
	}
	pat, seg := strings.Split(pattern, "/"), strings.Split(name, "/")
	type state struct{ i, j int }
	memo := make(map[state]bool)
	seen := make(map[state]bool)
	var match func(i, j int) bool
	match = func(i, j int) bool {
		key := state{i, j}
		if seen[key] {
			return memo[key]
		}
		seen[key] = true
		result := false
		switch {
		case i == len(pat):
			result = j == len(seg)
		case pat[i] == "**":
			// Zero segments, or consume one and stay on **.
			result = match(i+1, j) || (j < len(seg) && match(i, j+1))
		case j < len(seg):
			ok, err := path.Match(pat[i], seg[j])
			result = err == nil && ok && match(i+1, j+1)
		}
		memo[key] = result
		return result
	}
	return match(0, 0)
}
