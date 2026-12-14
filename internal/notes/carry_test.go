package notes

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/UseTrace-SI/trace-cli/internal/export"
	"github.com/UseTrace-SI/trace-cli/internal/gitx"
	"github.com/UseTrace-SI/trace-cli/internal/interop"
	"github.com/UseTrace-SI/trace-cli/internal/notesig"
)

type carryRepo struct {
	root, base, c1, c2, head, squash string
	key                              ed25519.PrivateKey
}

func setIdentity(t *testing.T) {
	for _, kv := range [][2]string{{"GIT_AUTHOR_NAME", "t"}, {"GIT_AUTHOR_EMAIL", "t@example.invalid"},
		{"GIT_COMMITTER_NAME", "t"}, {"GIT_COMMITTER_EMAIL", "t@example.invalid"}, {"GIT_CONFIG_GLOBAL", os.DevNull}} {
		t.Setenv(kv[0], kv[1])
	}
}

func writeFile(t *testing.T, root, path, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(root, path), []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
}

type noteRange struct {
	path, contributor, turn, agent string
	start, end                     int
}

// sourceNote signs and attaches a Trace note to sha with the given ranges.
func sourceNote(t *testing.T, root, sha string, key ed25519.PrivateKey, ranges ...noteRange) {
	t.Helper()
	var files []export.File
	turns := map[string]map[string]any{}
	for _, r := range ranges {
		c := export.Conversation{Contributor: &export.Contributor{Type: r.contributor}, Ranges: []export.Range{{StartLine: r.start, EndLine: r.end}}}
		if r.contributor == "ai" {
			c.URL, c.Contributor.ModelID = export.TurnURL(r.turn), "anthropic/claude-opus-5-5"
			turns[c.URL] = map[string]any{"agent": r.agent, "intent": "intent of " + r.turn}
		}
		files = append(files, export.File{Path: r.path, Conversations: []export.Conversation{c}})
	}
	rec, err := export.NewRecord(sha, time.Unix(1, 0), files, map[string]any{"schema": Schema, "scope": "commit", "turns": turns})
	if err != nil {
		t.Fatal(err)
	}
	body, err := Encode(rec)
	if err != nil {
		t.Fatal(err)
	}
	if key != nil {
		if body, _, err = notesig.Sign(body, key); err != nil {
			t.Fatal(err)
		}
	}
	if err := gitx.WriteNote(root, sha, body, true); err != nil {
		t.Fatal(err)
	}
}

// newCarryRepo makes a pull request of two commits with notes, moves main,
// and squash-merges the pull request onto it. edit, when set, changes the
// squash commit's files before it is committed.
func newCarryRepo(t *testing.T, edit func(root string)) carryRepo {
	t.Helper()
	setIdentity(t)
	r := carryRepo{root: t.TempDir()}
	_, r.key, _ = ed25519.GenerateKey(rand.Reader)
	g := func(args ...string) string { return git(t, r.root, args...) }
	g("init", "-q", "-b", "main")
	writeFile(t, r.root, "f.txt", "a\nb\nc\n")
	g("add", "f.txt")
	g("commit", "-q", "-m", "base")
	r.base = g("rev-parse", "HEAD")
	g("checkout", "-q", "-b", "pr")
	writeFile(t, r.root, "f.txt", "a\nb\nc\nai one\nai two\n")
	g("commit", "-q", "-am", "agent")
	r.c1 = g("rev-parse", "HEAD")
	sourceNote(t, r.root, r.c1, r.key, noteRange{"f.txt", "ai", "t1", "claude-code", 4, 5})
	writeFile(t, r.root, "g.txt", "human\nai three\n")
	g("add", "g.txt")
	g("commit", "-q", "-m", "mixed")
	r.c2 = g("rev-parse", "HEAD")
	sourceNote(t, r.root, r.c2, r.key, noteRange{"g.txt", "human", "", "", 1, 1}, noteRange{"g.txt", "ai", "t2", "codex", 2, 2})
	r.head = r.c2
	g("checkout", "-q", "main")
	writeFile(t, r.root, "f.txt", "main\na\nb\nc\n")
	g("commit", "-q", "-am", "main moves")
	g("merge", "-q", "--squash", "pr")
	if edit != nil {
		edit(r.root)
		g("add", "-A")
	}
	g("commit", "-q", "-m", "squash")
	r.squash = g("rev-parse", "HEAD")
	return r
}

func (r carryRepo) carry(t *testing.T, opts CarryOptions, target string) (CarryResult, *Carrier) {
	t.Helper()
	opts.Base, opts.Head = r.base, r.head
	c, err := NewCarrier(r.root, opts)
	if err != nil {
		t.Fatal(err)
	}
	res, err := c.Carry(target)
	if err != nil {
		t.Fatal(err)
	}
	return res, c
}

func trusting(keys ...ed25519.PrivateKey) notesig.Trust {
	var tr notesig.Trust
	for _, k := range keys {
		tr.Add(k.Public().(ed25519.PublicKey))
	}
	return tr
}

func hintsOf(t *testing.T, root, sha string) []interop.Hint {
	t.Helper()
	body, ok, err := gitx.ReadNote(root, sha)
	if err != nil || !ok {
		t.Fatalf("no note on %s: %v", sha, err)
	}
	hints, err := interop.ParseTraceNote(sha, body)
	if err != nil {
		t.Fatal(err)
	}
	return hints
}

func TestCarrySquashMerge(t *testing.T) {
	r := newCarryRepo(t, nil)
	res, c := r.carry(t, CarryOptions{Trust: trusting(r.key)}, r.squash)
	if res.Status != Written || res.Lines != 4 || res.KeyID == "" || !reflect.DeepEqual(res.Sources, sortedPair(r.c1, r.c2)) {
		t.Fatalf("carry: %+v", res)
	}
	if len(c.Skipped()) != 0 {
		t.Fatalf("skipped: %v", c.Skipped())
	}
	type got struct {
		path, contributor, tool string
		start, end              int
		from                    string
	}
	var hints []got
	for _, h := range hintsOf(t, r.root, r.squash) {
		hints = append(hints, got{h.Path, h.Contributor, h.Tool, h.StartLine, h.EndLine, h.CarriedFrom})
	}
	// main's new first line moves the pull request's lines in f.txt down one.
	want := []got{{"f.txt", "ai", "claude-code", 5, 6, r.c1}, {"g.txt", "human", "", 1, 1, r.c2}, {"g.txt", "ai", "codex", 2, 2, r.c2}}
	if !reflect.DeepEqual(hints, want) {
		t.Fatalf("carried hints:\n got %+v\nwant %+v", hints, want)
	}
	// Intents the pull request's notes published travel with the lines.
	for _, h := range hintsOf(t, r.root, r.squash) {
		want := ""
		if h.Contributor == "ai" {
			want = "intent of " + strings.TrimPrefix(h.Session, "trace://turn/")
		}
		if h.Intent != want {
			t.Errorf("carried intent of %s:%d = %q, want %q", h.Path, h.StartLine, h.Intent, want)
		}
	}
	body, _, _ := gitx.ReadNote(r.root, r.squash)
	if v := notesig.Verify(body, trusting()); v.Status != notesig.UnknownKey || v.KeyID != res.KeyID {
		t.Fatalf("carried note signature: %+v", v)
	}
	for _, s := range []string{`"confidence":"inferred"`, `"scope":"carry"`, `"base":"` + r.base + `"`, `"head":"` + r.head + `"`} {
		if !bytes.Contains(body, []byte(s)) {
			t.Errorf("carried note lacks %s", s)
		}
	}
	if again, _ := r.carry(t, CarryOptions{Trust: trusting(r.key)}, r.squash); again.Status != Exists {
		t.Fatalf("second carry: %s", again.Status)
	}
	if forced, _ := r.carry(t, CarryOptions{Trust: trusting(r.key), Force: true}, r.squash); forced.Status != Written {
		t.Fatalf("forced carry: %s", forced.Status)
	}
}

func sortedPair(a, b string) []string {
	if a > b {
		a, b = b, a
	}
	return []string{a, b}
}

func TestCarrySkipsLinesTheMergeChanged(t *testing.T) {
	r := newCarryRepo(t, func(root string) {
		writeFile(t, root, "f.txt", "main\na\nb\nc\nai one, edited while merging\nai two\n")
	})
	if res, _ := r.carry(t, CarryOptions{Trust: trusting(r.key)}, r.squash); res.Status != Written {
		t.Fatalf("carry: %+v", res)
	}
	for _, h := range hintsOf(t, r.root, r.squash) {
		if h.Path == "f.txt" && (h.StartLine != 6 || h.EndLine != 6) {
			t.Fatalf("an edited line was carried: %+v", h)
		}
	}
}

func TestCarryNeverRaisesTrust(t *testing.T) {
	r := newCarryRepo(t, nil)
	res, c := r.carry(t, CarryOptions{DryRun: true}, r.squash)
	if res.Status != NoAgent || len(c.Skipped()) != 2 || !strings.Contains(c.Skipped()[0].Reason, "untrusted key") {
		t.Fatalf("untrusted carry: %+v %v", res, c.Skipped())
	}
	res, _ = r.carry(t, CarryOptions{IncludeUnverified: true}, r.squash)
	if res.Status != Written || res.KeyID != "" {
		t.Fatalf("carry with unverified sources must write an unsigned note: %+v", res)
	}
	body, _, _ := gitx.ReadNote(r.root, r.squash)
	if v := notesig.Verify(body, trusting(r.key)); v.Status != notesig.Unsigned {
		t.Fatalf("status %s", v.Status)
	}
	// A source note changed after signing is never carried.
	tampered := bytes.Replace([]byte(noteText(t, r.root, r.c1)), []byte(`"end_line":5`), []byte(`"end_line":4`), 1)
	if err := gitx.WriteNote(r.root, r.c1, tampered, true); err != nil {
		t.Fatal(err)
	}
	res, c = r.carry(t, CarryOptions{Trust: trusting(r.key), IncludeUnverified: true, Force: true}, r.squash)
	if res.Status != Written || res.Lines != 2 || len(c.Skipped()) != 1 || c.Skipped()[0].Commit != r.c1 ||
		!strings.Contains(c.Skipped()[0].Reason, "invalid signature") {
		t.Fatalf("tampered source: %+v %v", res, c.Skipped())
	}
}

func noteText(t *testing.T, root, sha string) string {
	t.Helper()
	b, ok, err := gitx.ReadNote(root, sha)
	if err != nil || !ok {
		t.Fatal("no note")
	}
	return string(b)
}

func TestCarryReachableAndDryRun(t *testing.T) {
	r := newCarryRepo(t, nil)
	trust := trusting(r.key)
	for _, target := range []string{r.c1, r.head} {
		if res, _ := r.carry(t, CarryOptions{Trust: trust}, target); res.Status != Reachable {
			t.Fatalf("%s: %s", target, res.Status)
		}
	}
	git(t, r.root, "reset", "-q", "--hard", "HEAD~1")
	git(t, r.root, "merge", "-q", "--no-ff", "-m", "merge", "pr")
	merge := git(t, r.root, "rev-parse", "HEAD")
	if res, _ := r.carry(t, CarryOptions{Trust: trust}, merge); res.Status != Reachable {
		t.Fatalf("merge commit: %s", res.Status)
	}
	res, _ := r.carry(t, CarryOptions{Trust: trust, DryRun: true}, r.squash)
	if res.Status != WouldWrite || res.Record == nil || len(res.Body) == 0 {
		t.Fatalf("dry run: %+v", res)
	}
	if _, ok, _ := gitx.ReadNote(r.root, r.squash); ok {
		t.Fatal("a dry run wrote a note")
	}
	if _, err := NewCarrier(r.root, CarryOptions{Base: r.squash, Head: r.head}); err == nil {
		t.Fatal("accepted a base that is not an ancestor of head")
	}
}

func TestOwnersByLine(t *testing.T) {
	hints := []interop.Hint{
		{Path: "f", StartLine: 1, EndLine: 3, Contributor: "ai", Session: "a"},
		{Path: "f", StartLine: 3, EndLine: 4, Contributor: "ai", Session: "b"},
		{Path: "f", StartLine: 4, EndLine: 4, Contributor: "ai", Session: "b"},
		{Path: "g", StartLine: 1, EndLine: 9, Contributor: "ai", Session: "c"},
	}
	if got := ownersByLine(hints, "g", 3); len(got) != 3 {
		t.Fatalf("limit ignored: %d lines", len(got))
	}
	got := ownersByLine(hints, "f", 100)
	sessions := make([]string, len(got))
	for i, h := range got {
		if h != nil {
			sessions[i] = h.Session
		}
	}
	if want := []string{"a", "a", "", "b"}; !reflect.DeepEqual(sessions, want) {
		t.Fatalf("owners %v, want %v", sessions, want)
	}
}
