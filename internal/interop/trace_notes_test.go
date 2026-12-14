package interop

import (
	"encoding/json"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/UseTrace-SI/trace-cli/internal/store"
)

func traceNoteFor(commit string) string {
	return `{"version":"0.1","id":"x","timestamp":"2026-12-13T00:00:00Z","vcs":{"type":"git","revision":"` + commit + `"},` +
		`"files":[{"path":"f.txt","conversations":[` +
		`{"url":"trace://turn/t1","contributor":{"type":"ai","model_id":"anthropic/claude-opus-5-5"},"ranges":[{"start_line":2,"end_line":3}]},` +
		`{"contributor":{"type":"human"},"ranges":[{"start_line":1,"end_line":1}]},` +
		`{"contributor":{"type":"unknown"},"ranges":[{"start_line":4,"end_line":4}]},` +
		`{"contributor":{"type":"ai","model_id":"openai/gpt-5"},"ranges":[{"start_line":5,"end_line":5}],"related":[{"type":"git-ai.session","url":"urn:git-ai:session:s_1"}]}]}],` +
		`"metadata":{"dev.usetrace":{"schema":"trace.notes/v1","scope":"commit","turns":{"trace://turn/t1":{"agent":"claude-code","step":7}}}}}` + "\n"
}

func TestParseTraceNote(t *testing.T) {
	const commit = "0123456789abcdef0123456789abcdef01234567"
	hints, err := ParseTraceNote(commit, []byte(traceNoteFor(commit)))
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, h := range hints {
		got = append(got, strings.Join([]string{h.Source, h.Path, h.Contributor, h.Tool, h.Model, h.Session}, "|")+" "+strconv.Itoa(h.StartLine)+"-"+strconv.Itoa(h.EndLine))
	}
	want := []string{
		"trace-notes|f.txt|ai|claude-code|anthropic/claude-opus-5-5|trace://turn/t1 2-3",
		"trace-notes|f.txt|human|||human 1-1",
		"trace-notes|f.txt|ai||openai/gpt-5|urn:git-ai:session:s_1 5-5",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("got\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	other := "fedcba9876543210fedcba9876543210fedcba98"
	for name, bad := range map[string]string{
		"another commit": traceNoteFor(other),
		"wrong schema":   strings.Replace(traceNoteFor(commit), "trace.notes/v1", "trace.notes/v9", 1),
		"trailing data":  traceNoteFor(commit) + "{}",
		"not json":       "not json",
	} {
		if _, err := ParseTraceNote(commit, []byte(bad)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestRefreshTraceNotesReadsOnlyAfterTheRefMoves(t *testing.T) {
	root := t.TempDir()
	git(t, root, "init", "-q", "-b", "main")
	git(t, root, "commit", "-q", "--allow-empty", "-m", "annotated commit")
	target := strings.TrimSpace(git(t, root, "rev-parse", "HEAD"))
	db, err := store.Open(filepath.Join(t.TempDir(), "trace.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	if _, any, err := RefreshTraceNotes(t.Context(), db.DB, root); err != nil || any {
		t.Fatalf("refresh without notes: any=%v %v", any, err)
	}
	git(t, root, "notes", "--ref=trace", "add", "-m", traceNoteFor(target), target)
	if report, any, err := RefreshTraceNotes(t.Context(), db.DB, root); err != nil || !any || report.Notes != 1 {
		t.Fatalf("refresh after a note: %+v any=%v %v", report, any, err)
	}
	if _, read, err := importNotes(t.Context(), db.DB, root, traceNotesFor(root), true); err != nil || read {
		t.Fatalf("an unchanged ref was read again: read=%v %v", read, err)
	}
	hints, err := SourceHintsFor(db, SourceTraceNotes, target, "f.txt")
	if err != nil || len(hints) != 3 || hints[1].Tool != "claude-code" {
		t.Fatalf("hints: %+v %v", hints, err)
	}
	if gitAI, err := HintsFor(db, target, "f.txt"); err != nil || len(gitAI) != 0 {
		t.Fatalf("Trace notes leaked into git-ai hints: %+v %v", gitAI, err)
	}

	git(t, root, "notes", "--ref=trace", "remove", target)
	if _, any, err := RefreshTraceNotes(t.Context(), db.DB, root); err != nil || any {
		t.Fatalf("refresh after removing the note: any=%v %v", any, err)
	}
}

func TestRefreshTraceNotesReadsFetchedNotesAfterLocalOnes(t *testing.T) {
	root := t.TempDir()
	git(t, root, "init", "-q", "-b", "main")
	git(t, root, "commit", "-q", "--allow-empty", "-m", "first")
	first := strings.TrimSpace(git(t, root, "rev-parse", "HEAD"))
	git(t, root, "commit", "-q", "--allow-empty", "-m", "second")
	second := strings.TrimSpace(git(t, root, "rev-parse", "HEAD"))
	fetched := "refs/notes/remotes/origin/trace"
	other := strings.Replace(traceNoteFor(first), `"agent":"claude-code"`, `"agent":"codex"`, 1)
	git(t, root, "notes", "--ref="+fetched, "add", "-m", other, first)
	git(t, root, "notes", "--ref="+fetched, "add", "-m", traceNoteFor(second), second)
	git(t, root, "notes", "--ref=trace", "add", "-m", traceNoteFor(first), first)
	git(t, root, "notes", "--ref=refs/notes/remotes/origin/other", "add", "-m", traceNoteFor(second), first)
	db, err := store.Open(filepath.Join(t.TempDir(), "trace.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	report, any, err := RefreshTraceNotes(t.Context(), db.DB, root)
	if err != nil || !any || report.Notes != 2 {
		t.Fatalf("refresh: %+v any=%v %v", report, any, err)
	}
	if hints, err := SourceHintsFor(db, SourceTraceNotes, first, "f.txt"); err != nil || len(hints) != 3 || hints[1].Tool != "claude-code" {
		t.Fatalf("the local note did not win over the fetched copy: %+v %v", hints, err)
	}
	if hints, err := SourceHintsFor(db, SourceTraceNotes, second, "f.txt"); err != nil || len(hints) != 3 {
		t.Fatalf("a fetched-only note was not read: %+v %v", hints, err)
	}
	git(t, root, "update-ref", "-d", fetched)
	if report, _, err := RefreshTraceNotes(t.Context(), db.DB, root); err != nil || report.Notes != 1 {
		t.Fatalf("deleting the fetched ref was not noticed: %+v %v", report, err)
	}
}

func TestParseCarriedTraceNote(t *testing.T) {
	const commit = "0123456789abcdef0123456789abcdef01234567"
	const source = "1111111111111111111111111111111111111111"
	note := `{"version":"0.1","id":"x","timestamp":"2026-12-13T00:00:00Z","vcs":{"type":"git","revision":"` + commit + `"},` +
		`"files":[{"path":"f.txt","conversations":[` +
		`{"url":"trace://turn/t1","contributor":{"type":"ai"},"ranges":[{"start_line":2,"end_line":3}],"related":[{"type":"trace.carried-from","url":"trace://commit/` + source + `"}]},` +
		`{"contributor":{"type":"human"},"ranges":[{"start_line":1,"end_line":1}],"related":[{"type":"trace.carried-from","url":"trace://commit/HEAD"}]},` +
		`{"url":"trace://turn/t2","contributor":{"type":"ai"},"ranges":[{"start_line":4,"end_line":4}],"related":[{"type":"other","url":"trace://commit/` + source + `"}]}]}],` +
		`"metadata":{"dev.usetrace":{"schema":"trace.notes/v1","scope":"carry"}}}` + "\n"
	hints, err := ParseTraceNote(commit, []byte(note))
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, h := range hints {
		got = append(got, h.Session+"="+h.CarriedFrom)
	}
	// Only a well-formed carried-from link of the right type counts.
	if want := "trace://turn/t1=" + source + ",human=,trace://turn/t2="; strings.Join(got, ",") != want {
		t.Fatalf("got %s\nwant %s", strings.Join(got, ","), want)
	}
}

// A note's intent is untrusted text: it comes back as one bounded line.
func TestParseTraceNoteIntent(t *testing.T) {
	commit := strings.Repeat("c", 40)
	note := func(intent string) []byte {
		b, _ := json.Marshal(map[string]any{"version": "0.1.0", "id": "x", "timestamp": "2026-12-14T00:00:00Z",
			"vcs": map[string]any{"type": "git", "revision": commit},
			"files": []any{map[string]any{"path": "a.go", "conversations": []any{map[string]any{"url": "trace://turn/t1",
				"contributor": map[string]any{"type": "ai"}, "ranges": []any{map[string]any{"start_line": 1, "end_line": 2}}}}}},
			"metadata": map[string]any{"dev.usetrace": map[string]any{"schema": TraceNotesSchema,
				"turns": map[string]any{"trace://turn/t1": map[string]any{"agent": "codex", "intent": intent}}}}})
		return b
	}
	for intent, want := range map[string]string{
		"Fix the cache.":                      "Fix the cache.",
		"line one\x1b[2J\nline two\n\nhidden": "line one [2J line two",
		strings.Repeat("x", 500):              strings.Repeat("x", 99) + "…",
		"":                                    "",
	} {
		hints, err := ParseTraceNote(commit, note(intent))
		if err != nil || len(hints) != 1 || hints[0].Intent != want || hints[0].Tool != "codex" {
			t.Errorf("intent %q: %+v %v", intent, hints, err)
		}
	}
}
