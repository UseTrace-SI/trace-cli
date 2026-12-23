package report

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/UseTrace-SI/trace-cli/internal/attribution"
	"github.com/UseTrace-SI/trace-cli/internal/blob"
	"github.com/UseTrace-SI/trace-cli/internal/store"
)

var now = time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)

type fixture struct {
	t    *testing.T
	root string
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	for _, kv := range [][2]string{{"GIT_AUTHOR_NAME", "t"}, {"GIT_AUTHOR_EMAIL", "t@example.invalid"},
		{"GIT_COMMITTER_NAME", "t"}, {"GIT_COMMITTER_EMAIL", "t@example.invalid"}, {"GIT_CONFIG_GLOBAL", os.DevNull}} {
		t.Setenv(kv[0], kv[1])
	}
	f := &fixture{t: t, root: t.TempDir()}
	f.git(now, "init", "-q", "-b", "main")
	return f
}

func (f *fixture) git(at time.Time, args ...string) string {
	f.t.Helper()
	cmd := exec.Command("git", append([]string{"-C", f.root}, args...)...)
	date := at.Format(time.RFC3339)
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_DATE="+date, "GIT_COMMITTER_DATE="+date)
	out, err := cmd.CombinedOutput()
	if err != nil {
		f.t.Fatalf("git %v: %s: %v", args, out, err)
	}
	return strings.TrimSpace(string(out))
}

// commit writes files and commits them daysAgo days before now.
func (f *fixture) commit(daysAgo int, files map[string]string) string {
	f.t.Helper()
	for p, s := range files {
		full := filepath.Join(f.root, p)
		if err := os.MkdirAll(filepath.Dir(full), 0700); err != nil {
			f.t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(s), 0600); err != nil {
			f.t.Fatal(err)
		}
	}
	at := now.AddDate(0, 0, -daysAgo)
	f.git(at, "add", "-A")
	f.git(at, "commit", "-q", "-m", fmt.Sprintf("%d days ago", daysAgo))
	return f.git(at, "rev-parse", "HEAD")
}

// explainer attributes lines by their text: "ai:AGENT:MODEL ...", "human ..."
// or "note ...", the last as a verified Trace note carried from elsewhere.
func (f *fixture) explainer() Explainer {
	return func(sha, path string, lines []int) ([]attribution.Origin, error) {
		text := f.git(now, "show", sha+":"+path)
		all := strings.Split(text, "\n")
		out := make([]attribution.Origin, len(lines))
		for i, l := range lines {
			s := all[l-1]
			switch {
			case strings.HasPrefix(s, "ai:"):
				parts := strings.SplitN(s, ":", 4)
				out[i] = attribution.Origin{Agent: parts[1], Model: parts[2], Confidence: attribution.Exact}
			case strings.HasPrefix(s, "human"):
				out[i] = attribution.Origin{Agent: "human"}
			case strings.HasPrefix(s, "note"):
				out[i] = attribution.Origin{Agent: "unknown", Imported: &attribution.ImportedOrigin{Source: "trace-notes",
					Contributor: "ai", Tool: "codex", Model: "openai/gpt-5", Signature: "valid", CarriedFrom: strings.Repeat("a", 40)}}
			default:
				out[i] = attribution.Origin{Agent: "unknown"}
			}
		}
		return out, nil
	}
}

func TestBuild(t *testing.T) {
	f := newFixture(t)
	f.commit(100, map[string]string{"README": "old\n"})
	f.commit(40, map[string]string{"src/a/x.go": "ai:claude-code:claude-opus-5-5:1\nai:claude-code:claude-opus-5-5:2\nai:claude-code:claude-opus-5-5:3\nai:claude-code:claude-opus-5-5:4\nhuman 1\n"})
	f.commit(10, map[string]string{"src/a/x.go": "ai:claude-code:claude-opus-5-5:1\nhuman rewrote 2\nai:claude-code:claude-opus-5-5:3\nai:claude-code:claude-opus-5-5:4\nhuman 1\n",
		"docs/d.md": "note 1\nnote 2\nplain\n"})
	f.commit(1, map[string]string{".env": "ai:claude-code:x:secret\n", "README": "old\nhuman 2\n"})

	r, err := Build(f.root, f.explainer(), Options{Rev: "HEAD", Since: now.AddDate(0, 0, -60), Now: now, Depth: 1})
	if err != nil {
		t.Fatal(err)
	}
	if r.Range.Commits != 3 || r.Range.Truncated {
		t.Fatalf("range: %+v", r.Range)
	}
	// 40 days: 4 AI + 1 human; 10 days: 1 human + 2 notes + 1 unknown; 1 day: 1 human (.env is excluded).
	if want := (Share{Total: 10, AI: 6, Human: 3, Unknown: 1, AIPercent: 60}); r.Lines != want {
		t.Fatalf("lines: %+v", r.Lines)
	}
	if want := (Evidence{Recorded: 4, VerifiedNotes: 2, Inferred: 2}); r.Evidence != want {
		t.Fatalf("evidence: %+v", r.Evidence)
	}
	if got := fmt.Sprint(r.ByAgent); got != "[{claude-code 4 66.7} {codex 2 33.3}]" {
		t.Fatalf("agents: %s", got)
	}
	if got := fmt.Sprint(r.ByModel); got != "[{anthropic/claude-opus-5-5 4 66.7} {openai/gpt-5 2 33.3}]" {
		t.Fatalf("models: %s", got)
	}
	var paths []string
	for _, p := range r.ByPath {
		paths = append(paths, fmt.Sprintf("%s=%d/%d", p.Path, p.AI, p.Total))
	}
	if got := strings.Join(paths, " "); got != "src/=4/6 docs/=2/3 .=0/1" {
		t.Fatalf("paths: %s", got)
	}
	// One of the four AI lines committed 40 days ago was rewritten; the notes
	// lines are only 10 days old.
	if got := fmt.Sprint(r.Durability); got != "[{7 2 6 5 83.3} {30 1 4 3 75}]" {
		t.Fatalf("durability: %s", got)
	}

	deeper, err := Build(f.root, f.explainer(), Options{Rev: "HEAD", Since: now.AddDate(0, 0, -60), Now: now, Depth: 3, Path: "src"})
	if err != nil {
		t.Fatal(err)
	}
	if len(deeper.ByPath) != 1 || deeper.ByPath[0].Path != "src/a/" || deeper.Lines.Total != 6 {
		t.Fatalf("path filter and depth: %+v", deeper.ByPath)
	}
	ranged, err := Build(f.root, f.explainer(), Options{Rev: "HEAD~1..HEAD", Now: now})
	if err != nil || ranged.Range.Commits != 1 || ranged.Lines.Total != 1 {
		t.Fatalf("range: %v %+v", err, ranged)
	}
	if _, err := Build(f.root, f.explainer(), Options{Rev: "--all", Now: now}); err == nil {
		t.Fatal("accepted an option as a revision")
	}
}

func TestParseSince(t *testing.T) {
	if got, err := ParseSince("30d", now); err != nil || !got.Equal(now.AddDate(0, 0, -30)) {
		t.Fatalf("30d: %v %v", got, err)
	}
	if got, err := ParseSince("2026-11-01", now); err != nil || got.Year() != 2026 || got.Month() != 11 {
		t.Fatalf("date: %v %v", got, err)
	}
	for _, bad := range []string{"", "0d", "-3d", "xd", "yesterday", "2026-13-01"} {
		if _, err := ParseSince(bad, now); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestRenderEscapesNames(t *testing.T) {
	r := &Report{Range: Range{Rev: "HEAD", Tip: strings.Repeat("b", 40), Commits: 1}, Lines: Share{Total: 2, AI: 2, AIPercent: 100},
		ByAgent: []Named{{Name: "evil|agent\n<script>", Lines: 2, Percent: 100}}, ByModel: []Named{{Name: "m", Lines: 2, Percent: 100}},
		ByPath: []PathShare{{Path: "a`b/", Share: Share{Total: 2, AI: 2, AIPercent: 100}}}, Notes: []string{strings.Repeat("long note ", 20)}}
	var md bytes.Buffer
	if err := r.WriteMarkdown(&md); err != nil {
		t.Fatal(err)
	}
	out := md.String()
	for _, bad := range []string{"evil|agent", "<script>", "a`b"} {
		if strings.Contains(out, bad) {
			t.Fatalf("markdown kept %q:\n%s", bad, out)
		}
	}
	if !strings.Contains(out, `evil\|agent &lt;script&gt;`) || !strings.Contains(out, strings.TrimSpace(strings.Repeat("long note ", 20))) {
		t.Fatalf("markdown:\n%s", out)
	}
	var text bytes.Buffer
	if err := r.WriteText(&text); err != nil || !strings.Contains(text.String(), "Committed lines: 2 · AI 2 (100.0%)") {
		t.Fatalf("text: %v\n%s", err, text.String())
	}
}

func TestAcceptance(t *testing.T) {
	f := newFixture(t)
	f.commit(1, map[string]string{"x.go": "ai:a:m:1\n"})
	r, err := Build(f.root, f.explainer(), Options{Rev: "HEAD", Now: now})
	if err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(filepath.Join(t.TempDir(), "trace.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	bs, err := blob.Open(filepath.Join(t.TempDir(), "objects"))
	if err != nil {
		t.Fatal(err)
	}
	empty := *r
	if err := empty.AddAcceptance(f.root, db, bs, ""); err != nil || empty.Acceptance != nil ||
		!strings.Contains(strings.Join(empty.Notes, " "), "acceptance is left out") {
		t.Fatalf("no recorded edits: %+v %v", empty.Acceptance, err)
	}
	put := func(s string) string {
		h, err := bs.PutBytes([]byte(s))
		if err != nil {
			t.Fatal(err)
		}
		return string(h)
	}
	at := now.AddDate(0, 0, -1).UnixMilli()
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{"INSERT INTO sessions(id,agent,worktree,started_at) VALUES('s','a','.',1)", nil},
		{"INSERT INTO turns(id,session_id,seq,prompt,started_at) VALUES('t','s',1,'p',1)", nil},
		// Two lines written, then one of them rewritten: three generated lines.
		// The daemon stores an added file with an empty before hash, and one
		// row per hunk plus structural rows for the same change.
		{"INSERT INTO ops(id,turn_id,path,kind,before_hash,after_hash,source,at) VALUES('o1','t','x.go','add','',?,'tool',?)", []any{put("a\nb\n"), at - 1000}},
		{"INSERT INTO ops(id,turn_id,path,kind,before_hash,after_hash,source,at) VALUES('o2','t','x.go','modify',?,?,'tool',?)", []any{put("a\nb\n"), put("a\nc\n"), at - 500}},
		{"INSERT INTO ops(id,turn_id,path,kind,before_hash,after_hash,source,at) VALUES('o2b','t','x.go','contested',?,?,'tool',?)", []any{put("a\nb\n"), put("a\nc\n"), at - 500}},
		{"INSERT INTO ops(id,turn_id,path,kind,detail,before_hash,after_hash,source,at) VALUES('o2c','t','x.go','func','F',?,?,'tool',?)", []any{put("a\nb\n"), put("a\nc\n"), at - 500}},
		{"INSERT INTO ops(id,turn_id,path,kind,before_hash,after_hash,source,at) VALUES('o6','t','x.go','delete',?,'','tool',?)", []any{put("a\nc\n"), at - 400}},
		// Excluded, too old, and not from a turn: not counted.
		{"INSERT INTO ops(id,turn_id,path,kind,before_hash,after_hash,source,at) VALUES('o3','t','.env','create',NULL,?,'tool',?)", []any{put("K=v\n"), at}},
		{"INSERT INTO ops(id,turn_id,path,kind,before_hash,after_hash,source,at) VALUES('o4','t','x.go','create',NULL,?,'tool',?)", []any{put("z\n"), at - 30*24*3600*1000}},
		{"INSERT INTO ops(id,turn_id,path,kind,before_hash,after_hash,source,at) VALUES('o5',NULL,'x.go','create',NULL,?,'watch',?)", []any{put("w\n"), at}},
	} {
		if _, err := db.Exec(q.sql, q.args...); err != nil {
			t.Fatal(err)
		}
	}
	if err := r.AddAcceptance(f.root, db, bs, ""); err != nil {
		t.Fatal(err)
	}
	if want := (Acceptance{Generated: 3, Committed: 1, Percent: 33.3}); r.Acceptance == nil || *r.Acceptance != want {
		t.Fatalf("acceptance: %+v", r.Acceptance)
	}
}

func TestAddCostAndRender(t *testing.T) {
	f := newFixture(t)
	_ = f.commit(2, map[string]string{"a.go": "line1\nline2\n"})
	c2 := f.commit(1, map[string]string{"b.go": "line3\nline4\n"})
	r, err := Build(f.root, func(sha, path string, lines []int) ([]attribution.Origin, error) {
		out := make([]attribution.Origin, len(lines))
		for i := range out {
			out[i] = attribution.Origin{Agent: "claude-code", Model: "claude-sonnet-4-5", Commit: sha, TurnID: map[string]string{"a.go": "t1", "b.go": "t2"}[path]}
		}
		return out, nil
	}, Options{Rev: c2, Now: now, NoDurability: true})
	if err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(filepath.Join(t.TempDir(), "trace.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	t1At := now.AddDate(0, 0, -2).UnixMilli()
	t2At := now.AddDate(0, 0, -1).UnixMilli()
	if _, err := db.Exec("INSERT INTO sessions(id,agent,worktree,started_at) VALUES('s1','claude-code',?,?)", f.root, t1At); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO turns(id,session_id,seq,started_at,tokens_in,tokens_out,cache_read_tokens,cache_write_tokens,cost_usd,pricing_source)
		VALUES('t1','s1',1,?,100000,20000,500000,50000,0.80,'catalog'),
		      ('t2','s1',2,?,50000,10000,100000,0,0.40,'catalog')`, t1At, t2At); err != nil {
		t.Fatal(err)
	}
	if err := r.AddCost(db); err != nil {
		t.Fatal(err)
	}
	if r.Cost == nil || r.Cost.Turns != 2 || r.Cost.TotalUSD != 1.2 || r.Cost.USDPerCommit != 0.6 || r.Cost.USDPerAILine != 0.3 {
		t.Fatalf("cost summary = %+v", r.Cost)
	}
	var text, md strings.Builder
	if err := r.WriteText(&text); err != nil {
		t.Fatal(err)
	}
	if err := r.WriteMarkdown(&md); err != nil {
		t.Fatal(err)
	}
	for _, out := range []string{text.String(), md.String()} {
		for _, want := range []string{"Cost of these changes: $1.2000 from 2 turns", "estimate at API prices", "$0.6000/commit", "$0.3000/AI line"} {
			if !strings.Contains(out, want) {
				t.Fatalf("missing %q in:\n%s", want, out)
			}
		}
	}
}

// costLedger is the review's fixture: A did the target task, B another one, C
// used tokens nobody has a price for, D is too old and E too new.
func costLedger(t *testing.T) (*Report, *store.DB, *fixture) {
	t.Helper()
	f := newFixture(t)
	f.commit(2, map[string]string{"task.go": "a1\na2\n"})
	tip := f.commit(1, map[string]string{"task2.go": "a3\n", "free.go": "c1\n"})
	r, err := Build(f.root, func(sha, path string, lines []int) ([]attribution.Origin, error) {
		out := make([]attribution.Origin, len(lines))
		for i := range out {
			out[i] = attribution.Origin{Agent: "claude-code", Commit: sha, TurnID: map[string]string{"task.go": "A", "task2.go": "A", "free.go": "C"}[path]}
		}
		return out, nil
	}, Options{Rev: tip, Now: now, NoDurability: true})
	if err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(filepath.Join(t.TempDir(), "trace.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	at := func(days int) int64 { return now.AddDate(0, 0, -days).UnixMilli() }
	if _, err := db.Exec("INSERT INTO sessions(id,agent,worktree,started_at) VALUES('s','claude-code','/w',1)"); err != nil {
		t.Fatal(err)
	}
	for i, turn := range []struct {
		id     string
		days   int
		usd    float64
		source any
	}{{"A", 3, 1, "reported"}, {"B", 3, 9, "catalog"}, {"C", 2, 0, nil}, {"D", 40, 12, "catalog"}, {"E", 0, 20, "catalog"}} {
		if _, err := db.Exec("INSERT INTO turns(id,session_id,seq,started_at,tokens_in,cost_usd,pricing_source) VALUES(?,'s',?,?,1000,?,?)",
			turn.id, i+1, at(turn.days), turn.usd, turn.source); err != nil {
			t.Fatal(err)
		}
	}
	return r, db, f
}

func TestCostCountsOnlyLinkedTurns(t *testing.T) {
	r, db, _ := costLedger(t)
	if err := r.AddCost(db); err != nil {
		t.Fatal(err)
	}
	c := r.Cost
	if c == nil {
		t.Fatal("no cost")
	}
	if c.TotalUSD != 10 || c.Turns != 3 || c.UnpricedTurns != 1 {
		t.Fatalf("period = $%v from %d turns, %d unpriced; want $10 from 3, 1 unpriced", c.TotalUSD, c.Turns, c.UnpricedTurns)
	}
	if c.OtherUSD != 9 || c.OtherTurns != 1 {
		t.Fatalf("other work = $%v from %d turns, want $9 from 1", c.OtherUSD, c.OtherTurns)
	}
	// A wrote lines in both commits and is still charged once.
	want := LinkedCost{Turns: 2, TotalUSD: 1, ReportedUSD: 1, UnpricedTurns: 1, SharedTurns: 1}
	if c.Linked != want {
		t.Fatalf("linked = %+v, want %+v", c.Linked, want)
	}
	if c.USDPerCommit != 0.5 || c.USDPerAILine != 0.25 {
		t.Fatalf("unit costs = %v per commit, %v per line", c.USDPerCommit, c.USDPerAILine)
	}
	var text strings.Builder
	if err := r.WriteText(&text); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Cost of these changes: $1.0000 from 1 turn that wrote them", "Not included: 1 turn has no known price",
		"not part of these changes: $9.0000 from 1 turn"} {
		if !strings.Contains(text.String(), want) {
			t.Fatalf("missing %q in:\n%s", want, text.String())
		}
	}
	if strings.Contains(text.String(), "estimate") {
		t.Fatalf("a reported cost is called an estimate:\n%s", text.String())
	}
}

func TestCostNamesWhatItCannotKnow(t *testing.T) {
	r, db, f := costLedger(t)
	// A also edited a file the range has no line of, C came from another
	// machine, and one line has no turn.
	if _, err := db.Exec("INSERT INTO ops(id,turn_id,session_id,path,kind,before_hash,after_hash,source,at) VALUES('o1','A','s','task.go','edit','x','y','hook',1),('o2','A','s','elsewhere.go','edit','x','y','hook',1)"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("DELETE FROM turns WHERE id='C'"); err != nil {
		t.Fatal(err)
	}
	r.useTurn("", "x", "y")
	if err := r.AddCost(db); err != nil {
		t.Fatal(err)
	}
	if l := r.Cost.Linked; l.BroaderTurns != 1 || l.RemoteTurns != 1 || l.UnlinkedLines != 1 || l.TotalUSD != 1 {
		t.Fatalf("linked = %+v", l)
	}
	// With no linked turn on this machine the cost is unknown, never zero.
	if _, err := db.Exec("DELETE FROM ops; DELETE FROM turns WHERE id='A'"); err != nil {
		t.Fatal(err)
	}
	if err := r.AddCost(db); err != nil {
		t.Fatal(err)
	}
	var text strings.Builder
	if err := r.WriteText(&text); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(text.String(), "Cost of these changes: unknown") || !strings.Contains(text.String(), "2 turns were recorded on another machine") {
		t.Fatalf("text:\n%s", text.String())
	}
	_ = f
}
