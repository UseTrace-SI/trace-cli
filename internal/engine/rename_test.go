package engine

import (
	"fmt"
	"strings"
	"testing"

	"github.com/UseTrace-SI/trace-cli/internal/attribution"
	"github.com/UseTrace-SI/trace-cli/internal/event"
)

// named returns what is said about each line of a file: who wrote it, and the
// file's name then if it was another one.
func (r *revertRepo) named(name string) []string {
	r.t.Helper()
	text := r.read(name)
	lines := make([]int, strings.Count(text, "\n"))
	for i := range lines {
		lines[i] = i + 1
	}
	origins, err := attribution.ExplainLines(r.e.DB, r.e.Blobs, r.root, name, text, lines, false)
	if err != nil {
		r.t.Fatal(err)
	}
	var out []string
	for _, o := range origins {
		said := fmt.Sprintf("%s %s %s", o[0].Agent, o[0].Confidence, o[0].Evidence)
		if o[0].Path != "" {
			said += " in " + o[0].Path
		}
		out = append(out, strings.TrimSpace(said))
	}
	return out
}

func TestWhoWroteARenamedFile(t *testing.T) {
	const four = "one\ntwo\nthree\nfour\n"
	write := func(r *revertRepo) {
		r.play(prompt(0, "codex", "write"), saved(100, "old.go", four), edit(200, "codex", "old.go"), done(1_000, "codex"))
	}
	moves := func(at int64, changed map[string]string) []step {
		return []step{prompt(at, "claude-code", "move"), {at: at + 5_000, changed: changed}, command(at+5_100, 400, "claude-code"), done(at+6_000, "claude-code")}
	}
	same := func(n int, s string) []string {
		out := make([]string, n)
		for i := range out {
			out[i] = s
		}
		return out
	}
	const wrote = "codex exact tool in old.go"
	for _, tc := range []struct {
		name  string
		steps [][]step
		file  string
		want  []string
	}{
		{"by another agent", [][]step{moves(60_000, map[string]string{"old.go": "", "new.go": four})}, "new.go", same(4, wrote)},
		{"by a person", [][]step{{{at: 60_000, changed: map[string]string{"old.go": "", "new.go": four}}}}, "new.go", same(4, wrote)},
		{"twice", [][]step{
			{{at: 60_000, changed: map[string]string{"old.go": "", "new.go": four}}},
			moves(120_000, map[string]string{"new.go": "", "newer.go": four})}, "newer.go", same(4, wrote)},
		{"and edited later", [][]step{
			{{at: 60_000, changed: map[string]string{"old.go": "", "new.go": four}}},
			moves(120_000, map[string]string{"new.go": four + "five\n"})}, "new.go",
			append(same(4, wrote), "claude-code inferred command")},
		{"and changed at once", [][]step{moves(60_000, map[string]string{"old.go": "", "new.go": four + "five\n"})}, "new.go",
			append(same(4, "codex inferred tool in old.go"), "claude-code inferred command")},
		{"and mostly written again", [][]step{moves(60_000, map[string]string{"old.go": "", "new.go": "one\n2\n3\n4\n"})}, "new.go",
			same(4, "claude-code inferred command")},
		{"while the old one stays", [][]step{moves(60_000, map[string]string{"new.go": four})}, "new.go",
			same(4, "claude-code inferred command")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRevertRepo(t, map[string]string{"a.txt": "a\n"})
			write(r)
			for _, steps := range tc.steps {
				r.play(steps...)
			}
			check := func(when string) {
				t.Helper()
				if got := r.named(tc.file); strings.Join(got, "\n") != strings.Join(tc.want, "\n") {
					t.Errorf("%s:\n%s\nwant\n%s", when, strings.Join(got, "\n"), strings.Join(tc.want, "\n"))
				}
			}
			check("before the commit")
			r.git("add", "-A")
			r.git("commit", "-q", "-m", "work")
			r.play(step{at: 200_000, agent: "git", ev: event.Event{Kind: event.GitCommit, GitSHA: strings.TrimSpace(r.git("rev-parse", "HEAD")), GitAction: "commit"}})
			check("after it")
		})
	}
	t.Run("from an excluded one", func(t *testing.T) {
		r := newRevertRepo(t, map[string]string{"a.txt": "a\n"})
		write(r)
		r.play(step{at: 60_000, changed: map[string]string{"old.go": "", "new.go": four}})
		r.write(map[string]string{".traceignore": "old.go\n"})
		if got := r.named("new.go"); strings.Join(got, "\n") != strings.Join(same(4, "unknown uncertain"), "\n") {
			t.Errorf("%q", got)
		}
	})
}
