package search

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/UseTrace-SI/trace-cli/internal/companions"
	"github.com/UseTrace-SI/trace-cli/internal/fakebin"
	"github.com/UseTrace-SI/trace-cli/internal/historysearch"
)

func TestParseSources(t *testing.T) {
	for _, tc := range []struct {
		name string
		spec string
		want []string
		bad  string
	}{
		{"default", "", []string{History, Memory, Code, Trails, Sessions}, ""},
		{"all", "all", []string{History, Memory, Code, Trails, Sessions}, ""},
		{"all uppercase", " ALL ", []string{History, Memory, Code, Trails, Sessions}, ""},
		{"history", "history", []string{History}, ""},
		{"reordered", "code,history", []string{History, Code}, ""},
		{"duplicates", "memory,memory", []string{Memory}, ""},
		{"spaces and case", " Memory , CODE ", []string{Memory, Code}, ""},
		{"unknown", "vectors", nil, "unknown source"},
		{"empty item", "history,", nil, "empty source"},
		{"all combined", "all,memory", nil, `"all" cannot be combined`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ParseSources(tc.spec)
			if tc.bad != "" {
				if err == nil || !strings.Contains(err.Error(), tc.bad) {
					t.Fatalf("ParseSources(%q) = %v, %v; want error containing %q", tc.spec, got, err, tc.bad)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if strings.Join(got, ",") != strings.Join(tc.want, ",") {
				t.Fatalf("ParseSources(%q) = %v, want %v", tc.spec, got, tc.want)
			}
		})
	}
}

func TestOutputJSONSchema(t *testing.T) {
	score := 0.82
	out := Output{Query: "upload retry"}
	out.Set(History, OK([]Result{{Kind: "turn", ID: "7", Text: "retry upload", Score: &score, Path: "upload.go", Line: 42, At: 1765000000000, Step: 7, Agent: "codex"}}))
	out.Set(Memory, Unavailable("trace-brain not installed"))
	out.Set(Code, Error("trace-graph timed out"))
	b, err := json.Marshal(out)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	if got["query"] != "upload retry" {
		t.Fatalf("query = %v", got["query"])
	}
	sources, ok := got["sources"].(map[string]any)
	if !ok {
		t.Fatalf("sources = %v", got["sources"])
	}
	if len(sources) != 3 {
		t.Fatalf("sources = %v", sources)
	}
	for name, wantStatus := range map[string]string{History: StatusOK, Memory: StatusUnavailable, Code: StatusError} {
		source, ok := sources[name].(map[string]any)
		if !ok {
			t.Fatalf("%s = %v", name, sources[name])
		}
		if source["status"] != wantStatus {
			t.Errorf("%s status = %v, want %s", name, source["status"], wantStatus)
		}
		if _, ok := source["results"].([]any); !ok {
			t.Errorf("%s results is not an array: %v", name, source["results"])
		}
		if wantStatus != StatusOK && source["reason"] == "" {
			t.Errorf("%s has no reason", name)
		}
	}
	history := sources[History].(map[string]any)["results"].([]any)[0].(map[string]any)
	for _, field := range []string{"kind", "id", "text", "score", "path", "line", "at", "step", "agent"} {
		if _, ok := history[field]; !ok {
			t.Errorf("history result is missing %q: %v", field, history)
		}
	}
}

func TestEmptyResultsAreArrays(t *testing.T) {
	b, err := json.Marshal(OK(nil))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `"results":[]`) {
		t.Fatalf("empty results = %s", b)
	}
}

func TestFromHistory(t *testing.T) {
	got := FromHistory([]historysearch.Hit{{Step: 3, Agent: "claude-code", Prompt: "fix auth", Snippet: "auth...", Repo: "/repo"}})
	if len(got) != 1 {
		t.Fatalf("results = %+v", got)
	}
	want := Result{Kind: "turn", ID: "3", Text: "fix auth", Step: 3, Agent: "claude-code", Snippet: "auth...", Repo: "/repo"}
	if got[0].Kind != want.Kind || got[0].ID != want.ID || got[0].Text != want.Text || got[0].Step != want.Step ||
		got[0].Agent != want.Agent || got[0].Snippet != want.Snippet || got[0].Repo != want.Repo {
		t.Fatalf("result = %+v, want %+v", got[0], want)
	}
}

func TestCompactLine(t *testing.T) {
	long := strings.Repeat("é", CompactTextLimit+10)
	for _, tc := range []struct {
		name   string
		source string
		result Result
		want   string
	}{
		{"path", Code, Result{Kind: "func", Path: "a.go", Line: 9, Text: "retry"}, "code  a.go:9  func  retry"},
		{"memory id", Memory, Result{Kind: "decision", ID: "01J", Text: "use backoff"}, "memory  01J  decision  use backoff"},
		{"step", History, Result{Kind: "turn", Step: 4, ID: "4", Text: "fixed"}, "history  step 4  turn  fixed"},
		{"newlines", Memory, Result{Text: "a\n b\tc"}, "memory  -  memory  a b c"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := CompactLine(tc.source, tc.result); got != tc.want {
				t.Fatalf("CompactLine = %q, want %q", got, tc.want)
			}
		})
	}
	got := CompactLine(Memory, Result{Text: long})
	if !strings.HasSuffix(got, strings.Repeat("é", CompactTextLimit)) || strings.Contains(got, strings.Repeat("é", CompactTextLimit+1)) {
		t.Fatalf("long text was not cut at %d runes: %q", CompactTextLimit, got)
	}
}

func installCompanion(t *testing.T, dir, name, script string) {
	t.Helper()
	fakebin.Script(t, dir, name, "#!/bin/sh\n"+script+"\n")
}

func companionRoot(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	for _, name := range []string{"brain", "graph"} {
		db := companions.DBPath(root, name)
		if err := os.MkdirAll(filepath.Dir(db), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(db, nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func TestMemorySourceParsesJSON(t *testing.T) {
	root, bin := companionRoot(t), t.TempDir()
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	installCompanion(t, bin, "trace-brain", `test "$1" = --db || exit 2
test "$3" = context || exit 2
test "$4" = "--query=upload retry" || exit 2
test "$5" = --limit || exit 2
test "$6" = 20 || exit 2
cat <<'PAYLOAD'
{"protocol":1,"status":"ready","memories":[{"id":"m1","content":"use exponential backoff ghp_abcdefghijklmnopqrstuvwxyz0123456789","scope":"decision","score":0.71,"created_at":1764000000000}]}
PAYLOAD`)
	got := MemorySource(context.Background(), root, "upload retry", 20)
	if got.Status != StatusOK || len(got.Results) != 1 {
		t.Fatalf("source = %+v", got)
	}
	m := got.Results[0]
	if m.Kind != "memory" || m.ID != "m1" || !strings.Contains(m.Text, "use exponential backoff") || strings.Contains(m.Text, "ghp_abcdefghijklmnopqrstuvwxyz0123456789") || m.Score == nil || *m.Score != 0.71 || m.At != 1764000000000 {
		t.Fatalf("memory = %+v", m)
	}
}

func TestCodeSourceParsesSymbolsAndCaps(t *testing.T) {
	root, bin := companionRoot(t), t.TempDir()
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	installCompanion(t, bin, "trace-graph", `test "$1" = --db || exit 2
test "$3" = --repo || exit 2
test "$4" = "$TRACE_TEST_ROOT" || exit 2
test "$5" = query || exit 2
test "$6" = --json || exit 2
test "$7" = --limit || exit 2
test "$8" = 1 || exit 2
test "$9" = -- || exit 2
shift 9
test "$1" = "-backoff" || exit 2
cat <<'PAYLOAD'
{"protocol":1,"status":"ready","symbols":[{"id":"s1","file":"retry.go","line":42,"name":"retryWithBackoff","kind":"func","signature":"func retryWithBackoff(n int)"},{"id":"s2","file":"retry.go","line":9,"name":"Backoff","kind":"type"}]}
PAYLOAD`)
	t.Setenv("TRACE_TEST_ROOT", root)
	got := CodeSource(context.Background(), root, "-backoff", 1)
	if got.Status != StatusOK || len(got.Results) != 1 {
		t.Fatalf("source = %+v", got)
	}
	s := got.Results[0]
	if s.Kind != "func" || s.ID != "s1" || s.Path != "retry.go" || s.Line != 42 || s.Text != "func retryWithBackoff(n int)" {
		t.Fatalf("symbol = %+v", s)
	}
}

func TestCompanionTextFallback(t *testing.T) {
	root, bin := companionRoot(t), t.TempDir()
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	installCompanion(t, bin, "trace-graph", `printf 'retry.go:42: func retryWithBackoff\n\n  backoff helper  \n'`)
	got := CodeSource(context.Background(), root, "backoff", 20)
	if got.Status != StatusOK || len(got.Results) != 2 {
		t.Fatalf("source = %+v", got)
	}
	if got.Results[0].Kind != "symbol" || got.Results[0].Text != "retry.go:42: func retryWithBackoff" || got.Results[1].Text != "backoff helper" {
		t.Fatalf("results = %+v", got.Results)
	}
}

func TestCompanionUnavailableAndErrors(t *testing.T) {
	root := companionRoot(t)
	for _, tc := range []struct {
		name      string
		program   string
		script    string
		wantState string
		wantText  string
	}{
		{"missing index", "trace-brain", `echo '{"protocol":1,"status":"missing_index"}'`, StatusUnavailable, "index not built yet"},
		{"needs refresh", "trace-brain", `echo '{"protocol":1,"status":"needs_refresh"}'`, StatusUnavailable, "needs refresh"},
		{"invalid status", "trace-brain", `echo '{"status":"surprise"}'`, StatusError, "invalid response"},
		{"exit failure", "trace-brain", `exit 3`, StatusError, "failed"},
		{"empty output", "trace-brain", `exit 0`, StatusOK, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bin := t.TempDir()
			t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
			installCompanion(t, bin, tc.program, tc.script)
			got := MemorySource(context.Background(), root, "q", 20)
			if got.Status != tc.wantState || !strings.Contains(got.Reason, tc.wantText) {
				t.Fatalf("source = %+v, want %s containing %q", got, tc.wantState, tc.wantText)
			}
			if got.Results == nil {
				t.Fatal("results is nil")
			}
		})
	}
}

func TestCompanionNotInstalledOrIndexed(t *testing.T) {
	t.Run("not installed", func(t *testing.T) {
		t.Setenv("PATH", t.TempDir())
		got := MemorySource(context.Background(), companionRoot(t), "q", 20)
		if got.Status != StatusUnavailable || !strings.Contains(got.Reason, "trace-brain not installed") {
			t.Fatalf("source = %+v", got)
		}
	})
	t.Run("no index", func(t *testing.T) {
		bin := t.TempDir()
		t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
		installCompanion(t, bin, "trace-brain", `echo '{"status":"ready","memories":[]}'`)
		got := MemorySource(context.Background(), t.TempDir(), "q", 20)
		if got.Status != StatusUnavailable || !strings.Contains(got.Reason, "index not built yet") {
			t.Fatalf("source = %+v", got)
		}
	})
}

func TestCompanionOverride(t *testing.T) {
	root, bin := companionRoot(t), t.TempDir()
	t.Setenv("PATH", t.TempDir())
	installCompanion(t, bin, "local-brain", `echo '{"status":"ready","memories":[{"id":"m","content":"from override"}]}'`)
	t.Setenv("TRACE_BRAIN_BIN", filepath.Join(bin, "local-brain"))
	got := MemorySource(context.Background(), root, "q", 20)
	if got.Status != StatusOK || len(got.Results) != 1 || got.Results[0].Text != "from override" {
		t.Fatalf("source = %+v", got)
	}
	t.Setenv("TRACE_BRAIN_BIN", filepath.Join(bin, "missing"))
	got = MemorySource(context.Background(), root, "q", 20)
	if got.Status != StatusUnavailable {
		t.Fatalf("missing override = %+v", got)
	}
}

func TestCompanionTimeout(t *testing.T) {
	root, bin := companionRoot(t), t.TempDir()
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	installCompanion(t, bin, "trace-brain", `sleep 5`)
	previous := CompanionTimeout
	CompanionTimeout = 100 * time.Millisecond
	defer func() { CompanionTimeout = previous }()
	start := time.Now()
	got := MemorySource(context.Background(), root, "q", 20)
	if got.Status != StatusError || !strings.Contains(got.Reason, "timed out") {
		t.Fatalf("source = %+v", got)
	}
	if elapsed := time.Since(start); elapsed > 3*time.Second {
		t.Fatalf("timeout took %s", elapsed)
	}
}

func TestCompactLinePrefersIntent(t *testing.T) {
	hits := []historysearch.Hit{{Step: 3, Agent: "codex", Prompt: "Teach the parser tabs. Then\nmore", Intent: "Teach the parser tabs."}}
	r := FromHistory(hits)
	if len(r) != 1 || r[0].Intent != "Teach the parser tabs." {
		t.Fatalf("FromHistory: %+v", r)
	}
	if got := CompactLine("history", r[0]); got != "history  step 3  turn  Teach the parser tabs." {
		t.Fatalf("CompactLine = %q", got)
	}
	r[0].Intent = ""
	if got := CompactLine("history", r[0]); got != "history  step 3  turn  Teach the parser tabs. Then more" {
		t.Fatalf("CompactLine without intent = %q", got)
	}
}

func TestCompactLineHasNoControlSequences(t *testing.T) {
	if got := CompactLine(History, Result{Kind: "turn", Step: 1, Text: "a\x1b[2Jb"}); got != "history  step 1  turn  ab" {
		t.Errorf("%q", got)
	}
}
