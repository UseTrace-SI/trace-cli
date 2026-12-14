package policy

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/UseTrace-SI/trace-cli/internal/gitx"
	"github.com/UseTrace-SI/trace-cli/internal/notesig"
	"github.com/UseTrace-SI/trace-cli/internal/report"
)

func TestParse(t *testing.T) {
	rules, err := Parse([]byte(`# team policy
require-signed-notes
max-ai-share 60%          # everywhere
max-ai-share 12.5% src/payments/**
forbid-agent cursor
forbid-model openai/* vendor/**
require-review crypto/**
`))
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, r := range rules {
		got = append(got, r.String())
	}
	want := "require-signed-notes|max-ai-share 60%|max-ai-share 12.5% src/payments/**|forbid-agent cursor|forbid-model openai/* vendor/**|require-review crypto/**"
	if strings.Join(got, "|") != want || rules[2].Line != 4 || rules[2].Percent != 12.5 {
		t.Fatalf("rules: %s", strings.Join(got, "|"))
	}
	for _, bad := range []string{"", "# only a comment\n", "allow-everything\n", "require-signed-notes now\n", "max-ai-share 60\n",
		"max-ai-share 160%\n", "max-ai-share x%\n", "require-review\n", "require-review a b\n", "forbid-agent\n",
		"forbid-model [\n", "require-review /abs/**\n", "require-review ../up\n", "require-review a**b\n", "require-review a//b\n",
		strings.Repeat("#", MaxBytes+1)} {
		if _, err := Parse([]byte(bad)); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	if _, err := Parse([]byte("require-review\n")); err == nil || !strings.Contains(err.Error(), "line 1") {
		t.Fatalf("error names no line: %v", err)
	}
}

func TestMatch(t *testing.T) {
	for _, c := range []struct {
		glob, path string
		want       bool
	}{
		{"", "any/thing.go", true},
		{"crypto/**", "crypto/aes.go", true},
		{"crypto/**", "crypto/a/b/c.go", true},
		{"crypto/**", "cryptography/x.go", false},
		{"crypto/**", "crypto", true},
		{"**/*.go", "main.go", true},
		{"**/*.go", "a/b/main.go", true},
		{"**/*.go", "a/b/main.rs", false},
		{"*.md", "README.md", true},
		{"*.md", "docs/README.md", false},
		{"src/*/api.go", "src/x/api.go", true},
		{"src/*/api.go", "src/x/y/api.go", false},
		{"src/**/api.go", "src/api.go", true},
	} {
		if got := Match(c.glob, c.path); got != c.want {
			t.Errorf("Match(%q, %q) = %v", c.glob, c.path, got)
		}
	}
}

// Adversarial glob with many ** segments must complete in linear/polynomial
// time instead of backtracking exponentially.
func TestMatchNoReDoS(t *testing.T) {
	glob := strings.Repeat("**/", 25) + "target.go"
	p := strings.Repeat("a/", 40) + "other.go"
	start := time.Now()
	if Match(glob, p) {
		t.Fatal("path should not match")
	}
	if elapsed := time.Since(start); elapsed > 200*time.Millisecond {
		t.Fatalf("Match took %v on adversarial glob", elapsed)
	}
	if !Match(glob, strings.Repeat("a/", 40)+"target.go") {
		t.Fatal("matching deep path failed")
	}
}

func gitIn(t *testing.T, root string, args ...string) string {
	t.Helper()
	out, err := exec.Command("git", append([]string{"-C", root}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %s: %v", args, out, err)
	}
	return strings.TrimSpace(string(out))
}

func TestCheck(t *testing.T) {
	for _, kv := range [][2]string{{"GIT_AUTHOR_NAME", "t"}, {"GIT_AUTHOR_EMAIL", "t@example.invalid"},
		{"GIT_COMMITTER_NAME", "t"}, {"GIT_COMMITTER_EMAIL", "t@example.invalid"}, {"GIT_CONFIG_GLOBAL", os.DevNull}} {
		t.Setenv(kv[0], kv[1])
	}
	root := t.TempDir()
	gitIn(t, root, "init", "-q", "-b", "main")
	if err := os.WriteFile(filepath.Join(root, "f"), []byte("x\n"), 0600); err != nil {
		t.Fatal(err)
	}
	gitIn(t, root, "add", "f")
	gitIn(t, root, "commit", "-q", "-m", "plain")
	plain := gitIn(t, root, "rev-parse", "HEAD")
	gitIn(t, root, "commit", "-q", "--allow-empty", "-m", "reviewed\n\nReviewed-by: Ada <ada@example.invalid>")
	reviewed := gitIn(t, root, "rev-parse", "HEAD")

	// An unsigned note on plain, and a validly signed one on reviewed.
	if err := gitx.WriteNote(root, plain, []byte(`{"vcs":{"type":"git","revision":"`+plain+`"},"metadata":{"dev.usetrace":{"schema":"trace.notes/v1"}}}`+"\n"), false); err != nil {
		t.Fatal(err)
	}
	_, key, _ := ed25519.GenerateKey(rand.Reader)
	signed, _, err := notesig.Sign([]byte(`{"vcs":{"type":"git","revision":"`+reviewed+`"},"metadata":{"dev.usetrace":{"schema":"trace.notes/v1"}}}`+"\n"), key)
	if err != nil {
		t.Fatal(err)
	}
	if err := gitx.WriteNote(root, reviewed, signed, false); err != nil {
		t.Fatal(err)
	}
	var trust notesig.Trust
	trust.Add(key.Public().(ed25519.PublicKey))

	ai := func(commit, path string, line int, agent, model string) report.Line {
		return report.Line{Commit: commit, Path: path, Line: line, Class: report.AI, Agent: agent, Model: model}
	}
	lines := []report.Line{
		ai(plain, "crypto/aes.go", 1, "claude-code", "anthropic/claude-opus-5-5"),
		ai(plain, "crypto/aes.go", 2, "claude-code", "anthropic/claude-opus-5-5"),
		ai(plain, "crypto/aes.go", 4, "codex", "openai/gpt-5"),
		ai(reviewed, "crypto/rsa.go", 1, "codex", "openai/gpt-5"),
		{Commit: plain, Path: "docs/a.md", Line: 1, Class: report.Human},
		{Commit: plain, Path: "docs/a.md", Line: 2, Class: report.Unknown},
	}
	rules, err := Parse([]byte("require-signed-notes\nmax-ai-share 50%\nmax-ai-share 100% crypto/**\nforbid-agent CODEX docs/**\nforbid-model gpt-5\nrequire-review crypto/**\n"))
	if err != nil {
		t.Fatal(err)
	}
	// By default, self-asserted Reviewed-by commit trailers do NOT satisfy
	// require-review, so reviewed's AI line also triggers a violation.
	in := Input{Root: root, Commits: []string{reviewed, plain}, Lines: lines, Trust: trust}
	res, err := Check(rules, in)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, v := range res.Violations {
		got = append(got, strings.Join([]string{v.Rule, v.Path, itoa(v.StartLine) + "-" + itoa(v.EndLine), short(v.Commit, plain, reviewed), v.Message}, " | "))
	}
	want := []string{
		"require-signed-notes |  | 0-0 | plain | the Trace note is unsigned",
		"max-ai-share 50% |  | 0-0 |  | AI wrote 4 of 6 added lines (66.7%), above 50%",
		"forbid-model gpt-5 | crypto/aes.go | 4-4 | plain | lines written with openai/gpt-5",
		"forbid-model gpt-5 | crypto/rsa.go | 1-1 | reviewed | lines written with openai/gpt-5",
		"require-review crypto/** | crypto/aes.go | 1-2 | plain | AI lines without a verified human review (pass --approved)",
		"require-review crypto/** | crypto/aes.go | 4-4 | plain | AI lines without a verified human review (pass --approved)",
		"require-review crypto/** | crypto/rsa.go | 1-1 | reviewed | AI lines without a verified human review (pass --approved)",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") || res.Passed {
		t.Fatalf("violations:\n%s", strings.Join(got, "\n"))
	}

	// Self-asserted Reviewed-by on the tip commit fails by default; --approved
	// satisfies require-review, and TrustReviewTrailers opts trailers back in.
	review, _ := Parse([]byte("require-review crypto/**\n"))
	if res, err := Check(review, Input{Root: root, Lines: lines, Tip: reviewed}); err != nil || res.Passed {
		t.Fatalf("untrusted tip trailer bypassed require-review: %+v %v", res, err)
	}
	for name, in := range map[string]Input{
		"opt-in tip trailer": {Root: root, Lines: lines, Tip: reviewed, TrustReviewTrailers: true},
		"approved":           {Root: root, Lines: lines, Approved: true},
	} {
		if res, err := Check(review, in); err != nil || !res.Passed {
			t.Errorf("%s: %+v %v", name, res.Violations, err)
		}
	}

	b, err := SARIF(res)
	if err != nil {
		t.Fatal(err)
	}
	var log struct {
		Runs []struct {
			Results []struct {
				RuleID    string `json:"ruleId"`
				RuleIndex int    `json:"ruleIndex"`
			} `json:"results"`
		} `json:"runs"`
	}
	if err := json.Unmarshal(b, &log); err != nil || len(log.Runs[0].Results) != len(want) ||
		log.Runs[0].Results[0].RuleID != "trace-policy/require-signed-notes" || log.Runs[0].Results[6].RuleIndex != 4 {
		t.Fatalf("sarif: %v\n%s", err, b)
	}
}

func TestRequireSignedNotesFailsClosedOnMissingAndReplayedNotes(t *testing.T) {
	for _, kv := range [][2]string{{"GIT_AUTHOR_NAME", "t"}, {"GIT_AUTHOR_EMAIL", "t@example.invalid"},
		{"GIT_COMMITTER_NAME", "t"}, {"GIT_COMMITTER_EMAIL", "t@example.invalid"}, {"GIT_CONFIG_GLOBAL", os.DevNull}} {
		t.Setenv(kv[0], kv[1])
	}
	root := t.TempDir()
	gitIn(t, root, "init", "-q", "-b", "main")
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("one\n"), 0600); err != nil {
		t.Fatal(err)
	}
	gitIn(t, root, "add", "a.txt")
	gitIn(t, root, "commit", "-q", "-m", "first")
	first := gitIn(t, root, "rev-parse", "HEAD")

	if err := os.WriteFile(filepath.Join(root, "b.txt"), []byte("two\n"), 0600); err != nil {
		t.Fatal(err)
	}
	gitIn(t, root, "add", "b.txt")
	gitIn(t, root, "commit", "-q", "-m", "second")
	second := gitIn(t, root, "rev-parse", "HEAD")

	gitIn(t, root, "commit", "-q", "--allow-empty", "-m", "empty")
	empty := gitIn(t, root, "rev-parse", "HEAD")

	_, key, _ := ed25519.GenerateKey(rand.Reader)
	var trust notesig.Trust
	trust.Add(key.Public().(ed25519.PublicKey))

	// Sign a valid note for `first`, then replay that exact signed note onto `second`.
	noteForFirst := []byte(`{"vcs":{"type":"git","revision":"` + first + `"},"metadata":{"dev.usetrace":{"schema":"trace.notes/v1"}}}` + "\n")
	signedFirst, _, err := notesig.Sign(noteForFirst, key)
	if err != nil {
		t.Fatal(err)
	}
	if err := gitx.WriteNote(root, second, signedFirst, false); err != nil {
		t.Fatal(err)
	}

	rules, err := Parse([]byte("require-signed-notes\n"))
	if err != nil {
		t.Fatal(err)
	}
	// `first` has no note (and added a line) -> must fail closed.
	// `second` has a validly signed note copied from `first` -> must fail closed.
	// `empty` added no lines -> allowed without a note.
	res, err := Check(rules, Input{
		Root:    root,
		Commits: []string{empty, second, first},
		Lines: []report.Line{
			{Commit: first, Path: "a.txt", Line: 1, Class: report.Unknown},
			{Commit: second, Path: "b.txt", Line: 1, Class: report.Unknown},
		},
		Trust: trust,
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Passed || len(res.Violations) != 2 {
		t.Fatalf("expected 2 violations (replayed + missing), got passed=%v: %+v", res.Passed, res.Violations)
	}
	if res.Violations[0].Commit != second || !strings.Contains(res.Violations[0].Message, "note describes another commit") {
		t.Fatalf("expected cross-commit replay rejection for second, got %+v", res.Violations[0])
	}
	if res.Violations[1].Commit != first || !strings.Contains(res.Violations[1].Message, "no Trace note") {
		t.Fatalf("expected missing note rejection for first, got %+v", res.Violations[1])
	}
}

func itoa(n int) string { return strconv.Itoa(n) }

func short(sha, plain, reviewed string) string {
	switch sha {
	case plain:
		return "plain"
	case reviewed:
		return "reviewed"
	}
	return ""
}
