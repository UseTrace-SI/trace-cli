package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Agent Trace records from another tool explain lines Trace never recorded,
// once imported and asked for with --with-imported.
func TestImportAgentTraceRecords(t *testing.T) {
	r := newRewriteRepo(t, map[string]string{"app.ts": "one\n"})
	r.write("app.ts", "one\nfrom cursor\nfrom cursor too\n")
	r.git("commit", "-q", "-am", "cursor work")
	sha := r.git("rev-parse", "HEAD")
	records := filepath.Join(t.TempDir(), "traces.jsonl")
	if err := os.WriteFile(records, []byte(`{"version":"0.1.0","id":"r1","timestamp":"2026-01-01T00:00:00Z",`+
		`"vcs":{"type":"git","revision":"`+sha+`"},"tool":{"name":"cursor"},"files":[{"path":"app.ts","conversations":[`+
		`{"url":"https://example.invalid/c/1","contributor":{"type":"ai","model_id":"openai/gpt-5"},"ranges":[{"start_line":2,"end_line":3}]}]}]}`+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	jsonOut := false
	out, err := runTestCommand(t, importCommand(&r.root, &jsonOut), "--from", "agent-trace", "--path", records)
	if err != nil || !strings.Contains(out, "read 1 Agent Trace records from traces.jsonl: 1 new or updated range hints, 0 unchanged, 0 removed, 0 skipped") {
		t.Fatalf("import: %v\n%s", err, out)
	}
	if _, err := runTestCommand(t, importCommand(&r.root, &jsonOut), "--from", "agent-trace"); err == nil || !strings.Contains(err.Error(), "needs --path FILE") {
		t.Fatalf("import without --path: %v", err)
	}

	out, err = runTestCommand(t, blameCommand(&r.root, &jsonOut), "app.ts")
	if err != nil || strings.Contains(out, "agent trace") {
		t.Fatalf("blame without --with-imported used the records: %v\n%s", err, out)
	}
	out, err = runTestCommand(t, blameCommand(&r.root, &jsonOut), "app.ts", "--with-imported")
	if err != nil || strings.Count(out, "agent trace") != 2 {
		t.Fatalf("blame --with-imported: %v\n%s", err, out)
	}
	out, err = runTestCommand(t, whyCommand(&r.root, &jsonOut), "app.ts:2", "--with-imported")
	if err != nil || !strings.Contains(out, "Imported Agent Trace record: ai · cursor · openai/gpt-5") {
		t.Fatalf("why --with-imported: %v\n%s", err, out)
	}
}
