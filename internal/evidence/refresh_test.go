package evidence

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/UseTrace-SI/trace-cli/internal/gitx"
	"github.com/UseTrace-SI/trace-cli/internal/notesig"
	"github.com/UseTrace-SI/trace-cli/internal/store"
)

// notesRepository makes a repository whose evidence notes hold per statements
// about each of n commits, and returns the commits.
func notesRepository(t testing.TB, c *computer, n, per int) (root string, commits []string) {
	t.Helper()
	for _, kv := range [][2]string{{"GIT_AUTHOR_NAME", "t"}, {"GIT_AUTHOR_EMAIL", "t@example.invalid"}, {"GIT_COMMITTER_NAME", "t"},
		{"GIT_COMMITTER_EMAIL", "t@example.invalid"}, {"GIT_CONFIG_GLOBAL", os.DevNull}, {"GIT_CONFIG_NOSYSTEM", "1"}} {
		t.Setenv(kv[0], kv[1])
	}
	root = t.TempDir()
	git := func(input string, args ...string) string {
		cmd := exec.Command("git", append([]string{"-C", root}, args...)...)
		cmd.Stdin = strings.NewReader(input)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	git("", "init", "-q", "-b", "main")
	var history strings.Builder
	for i := range n {
		fmt.Fprintf(&history, "commit refs/heads/main\nmark :%d\ncommitter t <t@example.invalid> %d +0000\ndata 1\nx\n", i+1, i+1)
	}
	git(history.String(), "fast-import", "--quiet", "--export-marks="+filepath.Join(root, "marks"))
	marks, err := os.ReadFile(filepath.Join(root, "marks"))
	if err != nil {
		t.Fatal(err)
	}
	for line := range strings.Lines(string(marks)) {
		commits = append(commits, strings.Fields(line)[1])
	}
	var notes strings.Builder
	notes.WriteString("commit refs/notes/trace-evidence\ncommitter t <t@example.invalid> 1 +0000\ndata 1\nx\n")
	for i, commit := range commits {
		var body strings.Builder
		for j := range per {
			s, err := Sign(Statement{Kind: Finding, ID: fmt.Sprintf("statement-%d-%d", i, j), Revision: commit, At: int64(i + 1), Audience: ForRepository,
				Finding: &FindingVersion{Trail: "trail-" + fmt.Sprint(i), ID: fmt.Sprint(j), Status: "open", Severity: "low", Title: "an odd name for something that could have a better one", File: "a/b/c.go", Line: j}}, c.key)
			if err != nil {
				t.Fatal(err)
			}
			body.Write(s.Line)
			body.WriteByte('\n')
		}
		fmt.Fprintf(&notes, "N inline %s\ndata %d\n%s\n", commit, body.Len(), body.String())
	}
	git(notes.String(), "fast-import", "--quiet")
	return root, commits
}

func gitIn(t testing.TB, root string, args ...string) string {
	t.Helper()
	out, err := exec.Command("git", append([]string{"-C", root}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v: %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func TestRefresh(t *testing.T) {
	people := friends(t, 2)
	ada, ben := people[0], people[1]
	t.Setenv("TRACE_HOME", t.TempDir()) // no key: ben is somebody else
	root, commits := notesRepository(t, ada, 3, 2)
	asked := 0
	team := func() notesig.Trust { return ben.r.Trust }
	rules := Rules{}
	refresh := func(want Received) {
		t.Helper()
		got, err := Refresh(t.Context(), ben.db.DB, root, team, func(context.Context) (Rules, error) { asked++; return rules, nil })
		if err != nil {
			t.Fatal(err)
		}
		got.Changed = nil
		if !reflect.DeepEqual(got, want) {
			t.Errorf("got %+v, want %+v", got, want)
		}
	}
	note := func(commit string, s Statement) {
		t.Helper()
		s.At, s.Audience, s.Revision = 1, ForRepository, commit
		signed, err := Sign(s, ada.key)
		if err != nil {
			t.Fatal(err)
		}
		gitIn(t, root, "notes", "--ref="+gitx.EvidenceRef, "append", "-m", string(signed.Line), commit)
	}
	closes := func(finding string) Statement {
		return Statement{Kind: Finding, ID: "closes-" + finding, Finding: &FindingVersion{Trail: "trail-0", ID: finding, Status: "resolved", Severity: "low", File: "a/b/c.go", After: []string{"statement-0-" + finding}}}
	}
	status := func(finding string) string {
		t.Helper()
		states, err := ben.r.Findings(t.Context(), Subject("trail-0", finding))
		if err != nil || len(states) != 1 {
			t.Fatalf("%d states, %v", len(states), err)
		}
		return states[0].Shown.Finding.Status
	}
	refresh(Received{Added: 6})
	refresh(Received{})
	if asked != 1 {
		t.Errorf("the rules were asked for %d times", asked)
	}
	// Only the note that changed is read: its two old lines and the new one.
	note(commits[0], closes("0"))
	refresh(Received{Added: 1, Known: 2})
	if status("0") != "resolved" {
		t.Error("ada's closing did not arrive")
	}

	// The trusted branch moves. That alone changes nothing; another rule or
	// another list of keys does.
	gitIn(t, root, "commit", "-q", "--allow-empty", "-m", "next")
	refresh(Received{})
	gitIn(t, root, "commit", "-q", "--allow-empty", "-m", "a rule")
	rules = Rules{ID: "no c.go", Withhold: ByFile(func(string) string { return "no" })}
	refresh(Received{Refused: map[string]int{"no": 7}})
	note(commits[1], closes("1"))
	refresh(Received{Refused: map[string]int{"no": 3}})
	gitIn(t, root, "commit", "-q", "--allow-empty", "-m", "without the rule")
	rules = Rules{}
	refresh(Received{Added: 1, Known: 7})
	if status("1") != "resolved" {
		t.Error("what a rule had kept away does not come back without it")
	}
	gitIn(t, root, "commit", "-q", "--allow-empty", "-m", "ada leaves")
	ben.r.Trust = notesig.Trust{}
	refresh(Received{Known: 8})
	if status("0") != "open" {
		t.Error("ada's closing still counts")
	}

	// The notes can also be replaced by others or go away.
	gitIn(t, root, "update-ref", gitx.EvidenceRef, gitIn(t, root, "commit-tree", "-m", "x", gitx.EvidenceRef+"^{tree}"))
	gitIn(t, root, "reflog", "expire", "--expire=now", "--all")
	gitIn(t, root, "gc", "--quiet", "--prune=now")
	refresh(Received{Known: 8})
	gitIn(t, root, "update-ref", "-d", gitx.EvidenceRef)
	refresh(Received{})
	gitIn(t, root, "commit", "-q", "--allow-empty", "-m", "ada is back")
	ben.r.Trust.Add(ada.r.Key)
	refresh(Received{})
	if status("0") != "resolved" || ben.count("SELECT COUNT(*) FROM evidence") != 8 {
		t.Error("without the notes, what arrived is not judged again")
	}
}

// A file in the notes tree that is no note must not stop the others.
func TestRefreshWithAForeignFileInTheNotes(t *testing.T) {
	ada, ben := newComputer(t, 1), newComputer(t, 2)
	t.Setenv("TRACE_HOME", t.TempDir())
	root, commits := notesRepository(t, ada, 2, 1)
	refresh := func() Received {
		t.Helper()
		got, err := Refresh(t.Context(), ben.db.DB, root, func() notesig.Trust { return notesig.Trust{} }, noRules)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	refresh()
	blob := gitIn(t, root, "rev-parse", gitx.EvidenceRef+":"+strings.TrimSpace(gitIn(t, root, "ls-tree", "-r", "--name-only", gitx.EvidenceRef)[:40]))
	tree := exec.Command("git", "-C", root, "mktree")
	tree.Stdin = strings.NewReader("100644 blob " + blob + "\tREADME\n100644 blob " + blob + "\t" + commits[1] + "\n")
	out, err := tree.Output()
	if err != nil {
		t.Fatal(err)
	}
	gitIn(t, root, "update-ref", gitx.EvidenceRef, gitIn(t, root, "commit-tree", "-p", gitx.EvidenceRef, "-m", "x", strings.TrimSpace(string(out))))
	if got := refresh(); got.Added != 0 || got.Known != 1 {
		t.Errorf("got %+v", got)
	}
}

func noRules(context.Context) (Rules, error) { return Rules{}, nil }

func BenchmarkRefresh(b *testing.B) {
	for _, size := range []int{1000, 10000} {
		b.Run(fmt.Sprint(size), func(b *testing.B) {
			b.Setenv("TRACE_HOME", b.TempDir())
			from := &computer{key: keyOf(1)}
			root, commits := notesRepository(b, from, size/5, 5)
			db, err := store.Open(filepath.Join(b.TempDir(), "trace.db"))
			if err != nil {
				b.Fatal(err)
			}
			defer db.Close()
			team := func() notesig.Trust { return notesig.Trust{} }
			refresh := func(want int) {
				got, err := Refresh(b.Context(), db.DB, root, team, noRules)
				if err != nil || got.Added != want {
					b.Fatalf("%+v, %v; want %d", got, err, want)
				}
			}
			refresh(size)
			b.ResetTimer()
			for i := range b.N {
				b.StopTimer()
				s, err := Sign(Statement{Kind: Decision, ID: fmt.Sprintf("decision-%d", i), Revision: commits[0], At: 1, Audience: ForRepository, Decision: &ReviewDecision{Verdict: "approved"}}, from.key)
				if err != nil {
					b.Fatal(err)
				}
				cmd := exec.Command("git", "-C", root, "notes", "--ref="+gitx.EvidenceRef, "append", "-m", string(s.Line), commits[i%len(commits)])
				if out, err := cmd.CombinedOutput(); err != nil {
					b.Fatalf("%v: %s", err, out)
				}
				b.StartTimer()
				refresh(1)
			}
		})
	}
}
