package interop

import (
	"encoding/json"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/UseTrace-SI/trace-cli/internal/store"
)

func TestDecodeAgentTrace(t *testing.T) {
	one := `{"version":"0.1.0","id":"a","timestamp":"2026-01-01T00:00:00Z","files":[]}`
	indented := "{\n  \"version\": \"0.1.0\",\n  \"files\": []\n}\n"
	for name, tc := range map[string]struct {
		in      string
		want    int
		skipped []string
		bad     bool
	}{
		"json lines":      {one + "\n" + one + "\n\n", 2, nil, false},
		"one record":      {"\n  " + one, 1, nil, false},
		"indented record": {indented, 1, nil, false},
		"array":           {"[" + one + "," + one + "," + one + "]", 3, nil, false},
		"byte order mark": {"\xef\xbb\xbf" + one, 1, nil, false},
		"empty":           {"  \n", 0, nil, false},
		"cut last line":   {one + "\n" + one + "\n{\"version\":\"0.1", 2, []string{"line 3: not JSON"}, false},
		"bad middle line": {one + "\nnot json\n" + one, 2, []string{"line 2: not JSON"}, false},
		"not json":        {"hello\nworld\n", 0, []string{"line 1: not JSON", "line 2: not JSON"}, true},
		"broken array":    {"[" + one + ",", 0, nil, true},
	} {
		got, skipped, err := decodeAgentTrace([]byte(tc.in))
		if (err != nil) != tc.bad || len(got) != tc.want || !reflect.DeepEqual(skipped, tc.skipped) {
			t.Errorf("%s: %d records, skipped %q, err %v", name, len(got), skipped, err)
		}
	}
}

func agentTraceRecordJSON(t *testing.T, version, vcs, revision string, files ...map[string]any) string {
	t.Helper()
	rec := map[string]any{"version": version, "id": "rec-" + version, "timestamp": "2026-01-01T00:00:00Z",
		"tool": map[string]any{"name": "cursor", "version": "2.0"}, "files": files}
	if vcs != "" {
		rec["vcs"] = map[string]any{"type": vcs, "revision": revision}
	}
	b, err := json.Marshal(rec)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func atFile(path string, conversations ...map[string]any) map[string]any {
	return map[string]any{"path": path, "conversations": conversations}
}

func atConv(url, kind, model string, ranges ...map[string]any) map[string]any {
	c := map[string]any{"ranges": ranges}
	if url != "" {
		c["url"] = url
	}
	if kind != "" {
		c["contributor"] = map[string]any{"type": kind, "model_id": model}
	}
	return c
}

func atRange(start, end int, override ...string) map[string]any {
	r := map[string]any{"start_line": start, "end_line": end}
	if len(override) == 1 {
		r["contributor"] = map[string]any{"type": override[0]}
	}
	return r
}

func TestImportAgentTrace(t *testing.T) {
	root := t.TempDir()
	git(t, root, "init", "-q", "-b", "main")
	git(t, root, "commit", "-q", "--allow-empty", "-m", "one")
	commit := strings.TrimSpace(git(t, root, "rev-parse", "HEAD"))
	db, err := store.Open(filepath.Join(t.TempDir(), "trace.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	good := agentTraceRecordJSON(t, "0.1.0", "git", strings.ToUpper(commit),
		atFile("src/app.ts",
			atConv("https://example.invalid/conversations/1", "ai", "anthropic/claude-opus-4-5",
				atRange(1, 4), atRange(6, 6, "human"), atRange(8, 9, "mixed")),
			atConv("", "unknown", "", atRange(20, 21))),
		atFile(".env", atConv("", "ai", "", atRange(1, 1))),
		atFile("../outside.txt", atConv("", "ai", "", atRange(1, 1))))
	records := strings.Join([]string{
		good,
		agentTraceRecordJSON(t, "2.0", "git", commit, atFile("a.go", atConv("", "ai", "", atRange(1, 1)))),
		agentTraceRecordJSON(t, "0.1.0", "", "", atFile("a.go", atConv("", "ai", "", atRange(1, 1)))),
		agentTraceRecordJSON(t, "0.1.0", "jj", "abc", atFile("a.go", atConv("", "ai", "", atRange(1, 1)))),
		agentTraceRecordJSON(t, "0.1.0", "git", strings.Repeat("e", 40), atFile("a.go", atConv("", "ai", "", atRange(1, 1)))),
		`{"version":"0.1.0","files":"not a list"}`,
		`{}`,
	}, "\n")
	report, err := ImportAgentTrace(t.Context(), db.DB, root, "traces.jsonl", []byte(records))
	if err != nil {
		t.Fatal(err)
	}
	if report.Source != SourceAgentTrace || report.Notes != 7 || report.Imported != 2 || report.Removed != 0 {
		t.Fatalf("report: %+v", report)
	}
	wantSkipped := []string{
		"record 6: not an Agent Trace record",
		"record 1 (rec-0.1.0): 2 mixed or unknown ranges not imported",
		`record 2 (rec-2.0): unsupported version "2.0"`,
		"record 3 (rec-0.1.0): no Git revision",
		"record 4 (rec-0.1.0): no Git revision",
		"record 5 (rec-0.1.0): revision is not a commit in this repository",
		`record 7: unsupported version ""`,
	}
	if len(report.Skipped) != len(wantSkipped) {
		t.Fatalf("skipped %d: %q", len(report.Skipped), report.Skipped)
	}
	for i, want := range wantSkipped {
		if !strings.HasPrefix(report.Skipped[i], want) {
			t.Errorf("skipped[%d] = %q, want prefix %q", i, report.Skipped[i], want)
		}
	}
	hints, err := SourceHintsFor(db, SourceAgentTrace, commit, "src/app.ts")
	if err != nil {
		t.Fatal(err)
	}
	want := []Hint{
		{Source: SourceAgentTrace, Commit: commit, Path: "src/app.ts", StartLine: 1, EndLine: 4, Contributor: "ai",
			Tool: "cursor", Model: "anthropic/claude-opus-4-5", Session: "https://example.invalid/conversations/1"},
		{Source: SourceAgentTrace, Commit: commit, Path: "src/app.ts", StartLine: 6, EndLine: 6, Contributor: "human", Session: HumanSession},
	}
	if !reflect.DeepEqual(hints, want) {
		t.Fatalf("hints:\n got %+v\nwant %+v", hints, want)
	}
	for _, p := range []string{".env", "../outside.txt"} {
		if h, err := SourceHintsFor(db, SourceAgentTrace, commit, p); err != nil || len(h) != 0 {
			t.Fatalf("%s imported: %+v %v", p, h, err)
		}
	}
	for _, other := range []string{SourceGitAI, SourceTraceNotes} {
		if h, err := SourceHintsFor(db, other, commit, "src/app.ts"); err != nil || len(h) != 0 {
			t.Fatalf("records leaked into %s: %+v", other, h)
		}
	}

	// Importing again replaces the hints: unchanged ones stay, gone ones go.
	again, err := ImportAgentTrace(t.Context(), db.DB, root, "traces.jsonl", []byte(agentTraceRecordJSON(t, "0.1.0", "git", commit,
		atFile("src/app.ts", atConv("https://example.invalid/conversations/1", "ai", "anthropic/claude-opus-4-5", atRange(1, 4))))))
	if err != nil || again.Imported != 0 || again.Existing != 1 || again.Removed != 1 {
		t.Fatalf("second import: %+v %v", again, err)
	}

	// A record Trace exported names the agent of each turn in its metadata.
	own := `{"version":"0.1","id":"x","timestamp":"2026-01-01T00:00:00Z","vcs":{"type":"git","revision":"` + commit + `"},` +
		`"tool":{"name":"trace"},"files":[{"path":"b.go","conversations":[{"url":"trace://turn/t9","contributor":{"type":"ai"},` +
		`"ranges":[{"start_line":1,"end_line":1}]}]}],"metadata":{"dev.usetrace":{"turns":{"trace://turn/t9":{"agent":"codex"}}}}}`
	if _, err := ImportAgentTrace(t.Context(), db.DB, root, "own.json", []byte(own)); err != nil {
		t.Fatal(err)
	}
	if h, err := SourceHintsFor(db, SourceAgentTrace, commit, "b.go"); err != nil || len(h) != 1 || h[0].Tool != "codex" {
		t.Fatalf("Trace record agent: %+v %v", h, err)
	}
}
