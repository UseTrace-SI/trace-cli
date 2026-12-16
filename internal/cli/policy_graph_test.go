package cli

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/UseTrace-SI/trace-cli/internal/policy"
	"github.com/UseTrace-SI/trace-cli/internal/report"
)

func writeFakeTraceGraph(t *testing.T, body string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell stub test")
	}
	dir := t.TempDir()
	bin := filepath.Join(dir, "trace-graph")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\nset -eu\n"+body+"\n"), 0755); err != nil {
		t.Fatal(err)
	}
	return bin
}

func createGraphDBFile(t *testing.T, root string) string {
	t.Helper()
	dbPath := filepath.Join(root, ".trace", "graph", "graph.db")
	if err := os.MkdirAll(filepath.Dir(dbPath), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dbPath, []byte("sqlite-stub"), 0600); err != nil {
		t.Fatal(err)
	}
	return dbPath
}

func TestCollectCompanionGraphImpactQueryAndEndLineInference(t *testing.T) {
	root := t.TempDir()
	dbPath := createGraphDBFile(t, root)
	logFile := filepath.Join(t.TempDir(), "invocations.log")
	bin := writeFakeTraceGraph(t, `
printf '%s\n' "$*" >> `+shellQuote(logFile)+`
case "$*" in
  *" query --where file=internal/auth.go "*)
    printf '{"protocol":1,"symbols":[{"id":"sym-1","name":"VerifyToken","file":"internal/auth.go","line":10},{"id":"sym-2","name":"Helper","file":"internal/auth.go","line":30}],"truncated":false}\n'
    ;;
  *" query --where file=\"dir/my file.go\" "*)
    printf '{"protocol":1,"symbols":[{"id":"sym-3","name":"RunTask","file":"dir/my file.go","line":5,"end_line":12}],"truncated":false}\n'
    ;;
  *" impact sym-1 --direction callers --json"*)
    printf '{"protocol":1,"nodes":[{"id":"c1"},{"id":"c2"},{"id":"c3"},{"id":"c4"}],"deadline_exceeded":false}\n'
    ;;
  *" impact sym-3 --direction callers --json"*)
    printf '{"protocol":1,"nodes":[{"id":"c1"}],"deadline_exceeded":false}\n'
    ;;
  *)
    echo "unexpected args: $*" >&2
    exit 1
    ;;
esac
`)
	t.Setenv("TRACE_GRAPH_BIN", bin)

	lines := []report.Line{
		{Path: "internal/auth.go", Line: 18, Class: report.AI, Commit: "abc123"},
		{Path: "dir/my file.go", Line: 8, Class: report.AI, Commit: "abc123"},
	}
	got, ok := collectCompanionGraphImpact(context.Background(), root, lines)
	if !ok {
		t.Fatal("collectCompanionGraphImpact returned ok=false, want true")
	}
	if len(got) != 2 {
		t.Fatalf("got %d symbols, want 2: %+v", len(got), got)
	}
	// Verify --db was passed with companions.DBPath.
	logBytes, err := os.ReadFile(logFile)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(logBytes), "--db "+dbPath) {
		t.Fatalf("expected --db %s in invocations:\n%s", dbPath, logBytes)
	}
	// Verify sym-2 (lines 30..) was NOT queried for impact because line 18 fell in sym-1 (10..29).
	if strings.Contains(string(logBytes), "impact sym-2") {
		t.Fatalf("unexpected impact query for untouched symbol sym-2:\n%s", logBytes)
	}
	// Verify policy.Check catches the edit inside VerifyToken's inferred body (lines 10..29)!
	rules, err := policy.Parse([]byte("max-unreviewed-ai-callers 2\n"))
	if err != nil {
		t.Fatal(err)
	}
	res, err := policy.Check(rules, policy.Input{
		Root:              root,
		Lines:             lines,
		GraphImpact:       got,
		GraphImpactLoaded: ok,
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Passed || len(res.Violations) != 1 || !strings.Contains(res.Violations[0].Message, "VerifyToken") {
		t.Fatalf("expected VerifyToken violation, got passed=%v violations=%+v", res.Passed, res.Violations)
	}
}

func TestCollectCompanionGraphImpactFailsClosed(t *testing.T) {
	lines := []report.Line{{Path: "a.go", Line: 10, Class: report.AI, Commit: "abc"}}

	t.Run("missing db", func(t *testing.T) {
		root := t.TempDir()
		bin := writeFakeTraceGraph(t, `echo '{"symbols":[]}'`)
		t.Setenv("TRACE_GRAPH_BIN", bin)
		if _, ok := collectCompanionGraphImpact(context.Background(), root, lines); ok {
			t.Fatal("expected ok=false when graph DB is missing")
		}
	})

	t.Run("symlink db escape", func(t *testing.T) {
		root := t.TempDir()
		outside := filepath.Join(t.TempDir(), "evil.db")
		if err := os.WriteFile(outside, []byte("x"), 0600); err != nil {
			t.Fatal(err)
		}
		dbDir := filepath.Join(root, ".trace", "graph")
		if err := os.MkdirAll(dbDir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside, filepath.Join(dbDir, "graph.db")); err != nil {
			t.Fatal(err)
		}
		bin := writeFakeTraceGraph(t, `echo '{"symbols":[]}'`)
		t.Setenv("TRACE_GRAPH_BIN", bin)
		if _, ok := collectCompanionGraphImpact(context.Background(), root, lines); ok {
			t.Fatal("expected ok=false when graph DB is a symlink outside repo")
		}
	})

	t.Run("query invalid json", func(t *testing.T) {
		root := t.TempDir()
		createGraphDBFile(t, root)
		bin := writeFakeTraceGraph(t, `echo 'not-json'`)
		t.Setenv("TRACE_GRAPH_BIN", bin)
		if _, ok := collectCompanionGraphImpact(context.Background(), root, lines); ok {
			t.Fatal("expected ok=false on invalid query JSON")
		}
	})

	t.Run("impact nonzero exit", func(t *testing.T) {
		root := t.TempDir()
		createGraphDBFile(t, root)
		bin := writeFakeTraceGraph(t, `
case "$*" in
  *" query "*) printf '{"symbols":[{"id":"s1","name":"Foo","file":"a.go","line":10}]}\n' ;;
  *" impact "*) exit 1 ;;
esac`)
		t.Setenv("TRACE_GRAPH_BIN", bin)
		if _, ok := collectCompanionGraphImpact(context.Background(), root, lines); ok {
			t.Fatal("expected ok=false when impact exits non-zero")
		}
	})

	t.Run("impact invalid json", func(t *testing.T) {
		root := t.TempDir()
		createGraphDBFile(t, root)
		bin := writeFakeTraceGraph(t, `
case "$*" in
  *" query "*) printf '{"symbols":[{"id":"s1","name":"Foo","file":"a.go","line":10}]}\n' ;;
  *" impact "*) printf '{broken\n' ;;
esac`)
		t.Setenv("TRACE_GRAPH_BIN", bin)
		if _, ok := collectCompanionGraphImpact(context.Background(), root, lines); ok {
			t.Fatal("expected ok=false when impact returns invalid JSON")
		}
	})

	t.Run("impact deadline exceeded", func(t *testing.T) {
		root := t.TempDir()
		createGraphDBFile(t, root)
		bin := writeFakeTraceGraph(t, `
case "$*" in
  *" query "*) printf '{"symbols":[{"id":"s1","name":"Foo","file":"a.go","line":10}]}\n' ;;
  *" impact "*) printf '{"nodes":[],"deadline_exceeded":true}\n' ;;
esac`)
		t.Setenv("TRACE_GRAPH_BIN", bin)
		if _, ok := collectCompanionGraphImpact(context.Background(), root, lines); ok {
			t.Fatal("expected ok=false when impact reports deadline_exceeded")
		}
	})

	t.Run("impact truncated", func(t *testing.T) {
		root := t.TempDir()
		createGraphDBFile(t, root)
		bin := writeFakeTraceGraph(t, `
case "$*" in
  *" query "*) printf '{"symbols":[{"id":"s1","name":"Foo","file":"a.go","line":10}]}\n' ;;
  *" impact "*) printf '{"nodes":[{"id":"c1"}],"truncated":true,"deadline_exceeded":false}\n' ;;
esac`)
		t.Setenv("TRACE_GRAPH_BIN", bin)
		if _, ok := collectCompanionGraphImpact(context.Background(), root, lines); ok {
			t.Fatal("expected ok=false when impact reports truncated")
		}
	})

	t.Run("no AI lines skips graph", func(t *testing.T) {
		root := t.TempDir()
		humanOnly := []report.Line{{Path: "a.go", Line: 10, Class: report.Human}}
		if _, ok := collectCompanionGraphImpact(context.Background(), root, humanOnly); !ok {
			t.Fatal("expected ok=true when there are no AI lines")
		}
	})
}
