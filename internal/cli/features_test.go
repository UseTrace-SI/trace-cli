package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/UseTrace-SI/trace-cli/internal/blob"
	"github.com/UseTrace-SI/trace-cli/internal/manifest"
	"github.com/UseTrace-SI/trace-cli/internal/store"
	"github.com/UseTrace-SI/trace-cli/internal/testpath"
)

func initTestRepoWithTrace(t *testing.T) (string, *store.DB, *blob.Store) {
	t.Helper()
	t.Setenv("TRACE_HOME", t.TempDir())
	root := t.TempDir()
	if out, err := exec.Command("git", "init", "-q", root).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v: %s", err, out)
	}
	dir := filepath.Join(root, ".trace")
	db, err := store.Open(filepath.Join(dir, "trace.db"))
	if err != nil {
		t.Fatal(err)
	}
	bs, err := blob.Open(filepath.Join(dir, "objects"))
	if err != nil {
		db.Close()
		t.Fatal(err)
	}
	return root, db, bs
}

func TestExportPRMarkdownCLI(t *testing.T) {
	root, db, bs := initTestRepoWithTrace(t)
	mh1, err := (manifest.Manifest{}).Save(bs)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		"INSERT INTO sessions(id,agent,worktree,started_at,ended_at) VALUES('s1','claude-code','.',1769178600000,1769178700000)",
		"INSERT INTO turns(id,session_id,seq,prompt,started_at,ended_at,tokens_in,tokens_out) VALUES('t1','s1',1,'add retry logic with AKIAIOSFODNN7EXAMPLE',1769178600000,1769178650000,100,50)",
		"INSERT INTO ops(id,turn_id,session_id,path,kind,source,at) VALUES('o1','t1','s1','retry.go','modify','hook',1769178640000)",
		"INSERT INTO ops(id,turn_id,session_id,path,kind,source,at) VALUES('o2','t1','s1','.env','modify','hook',1769178645000)",
		"INSERT INTO messages(id,session_id,turn_id,role,content,at) VALUES('m1','s1','t1','assistant','Added exponential backoff.',1769178650000)",
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.Exec("INSERT INTO keyframes(id,turn_id,seq,manifest_hash,tag,created_at) VALUES('k1','t1',1,?,'turn',1769178650000)", mh1); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	// Stdout default (latest session)
	jsonOut := false
	cmd := exportCommand(&root, &jsonOut)
	cmd.SetArgs([]string{"--format", "pr-markdown"})
	var stdout bytes.Buffer
	cmd.SetOut(&stdout)
	if err := cmd.Execute(); err != nil {
		t.Fatalf("pr-markdown stdout failed: %v", err)
	}
	out := stdout.String()
	if !strings.Contains(out, "## Trace PR Summary") || !strings.Contains(out, "`retry.go`") {
		t.Fatalf("unexpected PR markdown output:\n%s", out)
	}
	if strings.Contains(out, "AKIAIOSFODNN7EXAMPLE") || strings.Contains(out, ".env") {
		t.Fatalf("secret leaked in PR markdown:\n%s", out)
	}

	// File output + JSON envelope
	outFile := filepath.Join(t.TempDir(), "pr.md")
	jsonOut = true
	cmd = exportCommand(&root, &jsonOut)
	cmd.SetArgs([]string{"--format", "pr-markdown", "--out", outFile})
	stdout.Reset()
	cmd.SetOut(&stdout)
	if err := cmd.Execute(); err != nil {
		t.Fatalf("pr-markdown file failed: %v", err)
	}
	var env map[string]any
	if err := json.Unmarshal(stdout.Bytes(), &env); err != nil {
		t.Fatalf("invalid json: %v: %s", err, stdout.String())
	}
	if env["format"] != "pr-markdown" || env["session"] != "s1" || env["path"] != outFile {
		t.Fatalf("unexpected json envelope: %v", env)
	}
	info, err := os.Stat(outFile)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != testpath.Perm(0600) {
		t.Fatalf("expected 0600 permissions, got %o", info.Mode().Perm())
	}
}

func TestRewindCodeOnlyCLI(t *testing.T) {
	root, db, bs := initTestRepoWithTrace(t)
	if err := os.WriteFile(filepath.Join(root, "app.go"), []byte("package app\n// v2\n"), 0600); err != nil {
		t.Fatal(err)
	}
	h1, err := bs.PutBytes([]byte("package app\n// v1\n"))
	if err != nil {
		t.Fatal(err)
	}
	m1 := manifest.Manifest{"app.go": {Hash: h1, Mode: 0600}}
	mh1, err := m1.Save(bs)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO keyframes(id,seq,manifest_hash,tag,created_at) VALUES('k1',1,?,'turn',10)", mh1); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	// Dry-run JSON with --code-only
	jsonOut := true
	cmd := rewindCommand(&root, &jsonOut)
	cmd.SetArgs([]string{"1", "--dry-run", "--code-only"})
	var stdout bytes.Buffer
	cmd.SetOut(&stdout)
	if err := cmd.Execute(); err != nil {
		t.Fatalf("rewind --code-only --json failed: %v", err)
	}
	var env map[string]any
	if err := json.Unmarshal(stdout.Bytes(), &env); err != nil {
		t.Fatalf("invalid json: %v", err)
	}
	if env["code_only"] != true || env["dry_run"] != true {
		t.Fatalf("expected code_only=true and dry_run=true, got %v", env)
	}

	// Human output with --code-only
	jsonOut = false
	cmd = rewindCommand(&root, &jsonOut)
	cmd.SetArgs([]string{"1", "--code-only"})
	stdout.Reset()
	cmd.SetOut(&stdout)
	if err := cmd.Execute(); err != nil {
		t.Fatalf("rewind --code-only failed: %v", err)
	}
	if !strings.Contains(stdout.String(), "Conversation context preserved (--code-only).") {
		t.Fatalf("missing code-only note:\n%s", stdout.String())
	}
	got, err := os.ReadFile(filepath.Join(root, "app.go"))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "package app\n// v1\n" {
		t.Fatalf("file not restored: %q", string(got))
	}
}

func TestStatsAIAttributionCLI(t *testing.T) {
	root, db, _ := initTestRepoWithTrace(t)
	for _, q := range []string{
		"INSERT INTO sessions(id,agent,worktree,started_at) VALUES('s1','claude-code','.',100),('s2','codex','.',200)",
		"INSERT INTO turns(id,session_id,seq,prompt,started_at,tokens_in,tokens_out) VALUES('t1','s1',1,'p1',100,1000,400),('t2','s2',2,'p2',200,500,250)",
		"INSERT INTO ops(id,turn_id,session_id,path,kind,source,at) VALUES('o1','t1','s1','a.go','modify','hook',101),('o2','t1','s1','b.go','create','hook',102),('o3','t2','s2','a.go','modify','hook',201),('o4',NULL,NULL,'manual.go','modify','watcher',300)",
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	// JSON output with --ai-attribution
	jsonOut := true
	cmd := statsCommand(&root, &jsonOut)
	cmd.SetArgs([]string{"--ai-attribution"})
	var stdout bytes.Buffer
	cmd.SetOut(&stdout)
	if err := cmd.Execute(); err != nil {
		t.Fatalf("stats --ai-attribution --json failed: %v", err)
	}
	var report statsReport
	if err := json.Unmarshal(stdout.Bytes(), &report); err != nil {
		t.Fatalf("invalid json: %v", err)
	}
	if report.Attribution == nil {
		t.Fatalf("expected attribution payload")
	}
	if report.Attribution.AttributedOps != 3 || report.Attribution.UnattributedOps != 1 {
		t.Fatalf("unexpected op counts: %+v", report.Attribution)
	}
	if report.Attribution.AgentFiles != 2 || report.Attribution.TotalFiles != 3 {
		t.Fatalf("unexpected file counts: %+v", report.Attribution)
	}
	if report.Attribution.AIPercent != 75.0 {
		t.Fatalf("expected 75.0%%, got %.1f", report.Attribution.AIPercent)
	}
	if len(report.Attribution.ByAgent) != 2 || report.Attribution.ByAgent[0].Agent != "claude-code" || report.Attribution.ByAgent[0].FilesTouched != 2 {
		t.Fatalf("unexpected by_agent: %+v", report.Attribution.ByAgent)
	}

	// Human output with --ai-attribution
	jsonOut = false
	cmd = statsCommand(&root, &jsonOut)
	cmd.SetArgs([]string{"--ai-attribution"})
	stdout.Reset()
	cmd.SetOut(&stdout)
	if err := cmd.Execute(); err != nil {
		t.Fatalf("stats --ai-attribution failed: %v", err)
	}
	out := stdout.String()
	for _, want := range []string{"ai attribution:", "3 / 4 (75.0%)", "2 agent-touched / 3 total", "claude-code", "codex"} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in stats output:\n%s", want, out)
		}
	}
}

func TestTokensShowAndStatsSurfaceCacheAndCost(t *testing.T) {
	root, db, bs := initTestRepoWithTrace(t)
	mh, err := (manifest.Manifest{}).Save(bs)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		"INSERT INTO sessions(id,agent,worktree,started_at) VALUES('s1','claude-code','.',100)",
		"INSERT INTO turns(id,session_id,seq,prompt,started_at,tokens_in,tokens_out,cache_read_tokens,cache_write_tokens,reasoning_tokens,cost_usd,pricing_source,model) VALUES('t1','s1',1,'hello',100,100000,20000,500000,50000,0,0.9375,'catalog','claude-sonnet-4-5')",
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.Exec("INSERT INTO keyframes(id,turn_id,seq,manifest_hash,tag,created_at) VALUES('k1','t1',1,?,'turn',101)", mh); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	jsonOut := true
	var buf bytes.Buffer
	tokCmd := tokensCommand(&root, &jsonOut)
	tokCmd.SetOut(&buf)
	if err := tokCmd.Execute(); err != nil {
		t.Fatalf("tokens --json: %v", err)
	}
	var tokRes struct {
		TotalIn         int64   `json:"total_in"`
		TotalOut        int64   `json:"total_out"`
		TotalCacheRead  int64   `json:"total_cache_read"`
		TotalCacheWrite int64   `json:"total_cache_write"`
		TotalCostUSD    float64 `json:"total_cost_usd"`
	}
	if err := json.Unmarshal(buf.Bytes(), &tokRes); err != nil || tokRes.TotalCacheRead != 500000 || tokRes.TotalCacheWrite != 50000 || tokRes.TotalCostUSD != 0.9375 {
		t.Fatalf("tokens --json = %+v err=%v raw=%s", tokRes, err, buf.String())
	}

	buf.Reset()
	showCmd := showCommand(&root, &jsonOut)
	showCmd.SetArgs([]string{"1"})
	showCmd.SetOut(&buf)
	if err := showCmd.Execute(); err != nil {
		t.Fatalf("show 1 --json: %v", err)
	}
	var showRes map[string]any
	if err := json.Unmarshal(buf.Bytes(), &showRes); err != nil {
		t.Fatalf("show json: %v", err)
	}
	if showRes["cost_usd"] != 0.9375 || showRes["pricing_source"] != "catalog" || showRes["cache_read_tokens"] != float64(500000) {
		t.Fatalf("show --json missing cost/cache: %+v", showRes)
	}

	buf.Reset()
	statsCmd := statsCommand(&root, &jsonOut)
	statsCmd.SetOut(&buf)
	if err := statsCmd.Execute(); err != nil {
		t.Fatalf("stats --json: %v", err)
	}
	var st statsReport
	if err := json.Unmarshal(buf.Bytes(), &st); err != nil || st.CostUSD != 0.9375 || st.CacheReadTokens != 500000 || st.CacheWriteTokens != 50000 {
		t.Fatalf("stats --json = %+v err=%v", st, err)
	}
}
