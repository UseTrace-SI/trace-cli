package companions

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/UseTrace-SI/trace-cli/internal/fakebin"
)

const (
	planBase = "0c6cf0c"
	planHead = "20393c2"
)

// graphScript makes trace-graph run a script that finds its answers in
// $answers and writes its arguments to the returned file.
func graphScript(t *testing.T, body string) string {
	t.Helper()
	answers, err := filepath.Abs("testdata")
	if err != nil {
		t.Fatal(err)
	}
	log := filepath.Join(t.TempDir(), "args")
	t.Setenv("TRACE_GRAPH_BIN", fakebin.Script(t, t.TempDir(), "trace-graph",
		"#!/bin/sh\nanswers='"+filepath.ToSlash(answers)+"'\nprintf '%s\\n' \"$@\" > '"+filepath.ToSlash(log)+"'\n"+body+"\n"))
	return log
}

func graphStatus(err error) string {
	var graph GraphError
	if errors.As(err, &graph) {
		return graph.Status
	}
	return "another error"
}

// The answer is one of the real trace-graph, for a change in Go, Python and
// TypeScript.
func TestTestsForChange(t *testing.T) {
	root := t.TempDir()
	log := graphScript(t, `cat "$answers/tests.json"`)
	b, err := os.ReadFile("testdata/tests.json")
	if err != nil {
		t.Fatal(err)
	}
	commit := func(field string) string {
		_, rest, _ := strings.Cut(string(b), `"`+field+`": "`)
		sha, _, _ := strings.Cut(rest, `"`)
		return sha
	}
	base, head := commit("base_commit"), commit("head_commit")
	if !strings.HasPrefix(base, planBase) || !strings.HasPrefix(head, planHead) {
		t.Fatalf("the fixture is for %s..%s", base, head)
	}
	plan, err := TestsForChange(t.Context(), root, base, head)
	if err != nil {
		t.Fatal(err)
	}
	args, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Fields(string(args)); !slices.Equal(got[len(got)-6:], []string{"tests", "--json", "--base", base, "--rev", head}) || !slices.Contains(got, "--db") {
		t.Errorf("arguments: %q", got)
	}
	tests := map[string]Test{}
	for _, test := range plan.Tests {
		tests[test.ID] = test
	}
	seen := map[string]bool{}
	for _, code := range plan.Changed {
		if code.File == "" || code.Kind == "" || code.Language == "" || len(code.ChangedLines) == 0 || code.TestCount != len(code.Tests) {
			t.Errorf("incomplete: %+v", code)
		}
		for _, link := range code.Tests {
			test, ok := tests[link.Test]
			if !ok || test.File == "" || test.Scope == "" || link.How == "" || link.Distance == 0 {
				t.Errorf("%s: %+v names %+v", code.Name, link, test)
			}
			seen[test.Runner+" "+link.Evidence] = true
			if test.Scope == "test" && (test.Runner == "go" && test.Package != "example.com/shop/svc" || strings.HasPrefix(test.Runner, "javascript") && len(test.Titles) == 0) {
				t.Errorf("a report could not be matched with %+v", test)
			}
		}
	}
	for _, want := range []string{"go typed", "go dynamic", "pytest import", "javascript:vitest import"} {
		if !seen[want] {
			t.Errorf("no link of kind %q: %v", want, seen)
		}
	}
	if len(plan.Skipped) != 1 || plan.Skipped[0].Reason != "unsupported_language" {
		t.Errorf("skipped: %+v", plan.Skipped)
	}

	// An answer about another commit proves nothing about this one.
	if _, err := TestsForChange(t.Context(), root, base, strings.Repeat("a", 40)); graphStatus(err) != "invalid_response" {
		t.Errorf("an answer for another commit: %v", err)
	}
}

func TestTestsForLinesNamesTheLines(t *testing.T) {
	log := graphScript(t, `echo '{"protocol":1,"changed":[],"tests":[]}'`)
	for rev, want := range map[string]string{"": "tests\n--json\n--\n", "abc": "tests\n--json\n--rev\nabc\n--\n"} {
		if _, err := TestsForLines(t.Context(), t.TempDir(), rev, CodePlace{"-odd name.go", CodeLines{3, 5}}, CodePlace{"b.go", CodeLines{9, 0}}); err != nil {
			t.Fatal(err)
		}
		args, err := os.ReadFile(log)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasSuffix(string(args), want+"-odd name.go:3-5\nb.go:9-9\n") {
			t.Errorf("arguments: %q", args)
		}
	}
}

// Not knowing the tests is no answer, and the reason decides what to do.
func TestTestsSayWhyTheyAreNotKnown(t *testing.T) {
	root := t.TempDir()
	ask := func() error {
		_, err := TestsForLines(t.Context(), root, "", CodePlace{"a.go", CodeLines{1, 1}})
		return err
	}
	// The messages are those of trace-graph.
	for _, answer := range [][2]string{
		{"too_old", `echo 'Error: unknown command "tests" for "trace-graph"' >&2; exit 1`},
		{"missing_index", `echo 'Error: read index (run trace-graph refresh first): stat /private/path/graph.db: no such file or directory' >&2; exit 1`},
		{"missing_index", `echo 'Error: index unavailable; run trace-graph refresh: database disk image is malformed' >&2; exit 1`},
		{"missing_index", `echo 'Error: a.go is not in the index; run trace-graph refresh' >&2; exit 1`},
		{"changed_file", `echo 'Error: a.go changed since it was indexed; run trace-graph refresh' >&2; exit 1`},
		{"failed", `echo 'Error: disk full at /private/path' >&2; exit 1`},
		{"invalid_response", `echo 'hello'`},
		{"unsupported_protocol", `echo '{"protocol":9}'`},
	} {
		want := answer[0]
		graphScript(t, answer[1])
		err := ask()
		if graphStatus(err) != want {
			t.Errorf("%s: got %v", want, err)
		}
		if err == nil || strings.Contains(err.Error(), "/private/path") {
			t.Errorf("%s: the message is %v", want, err)
		}
	}
	t.Setenv("TRACE_GRAPH_BIN", filepath.Join(root, "missing"))
	if err := ask(); graphStatus(err) != "not_installed" {
		t.Errorf("not installed: %v", err)
	}
	graphScript(t, `echo '{"protocol":1}'`)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := TestsForLines(ctx, root, "", CodePlace{"a.go", CodeLines{1, 1}}); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled: %v", err)
	}
}
