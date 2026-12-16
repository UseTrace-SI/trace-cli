package tui

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestSafeRunnerRedactsSecretsAndCapsOutput(t *testing.T) {
	t.Parallel()

	r := &SafeRunner{
		CommandTimeout: 5 * time.Second,
		ShellTimeout:   5 * time.Second,
		MaxShellBytes:  2048,
	}

	res := r.RunShell(context.Background(), t.TempDir(), "echo aws=AKIAIOSFODNN7EXAMPLE gh=ghp_1234567890abcdef1234567890abcdef1234")
	if res.IsErr {
		t.Fatalf("unexpected error: %s", res.Output)
	}
	if strings.Contains(res.Output, "AKIAIOSFODNN7EXAMPLE") {
		t.Fatalf("AWS key leaked in shell output: %s", res.Output)
	}
	if strings.Contains(res.Output, "ghp_1234567890abcdef1234567890abcdef1234") {
		t.Fatalf("GitHub token leaked in shell output: %s", res.Output)
	}

	// Output exceeding cap must be truncated cleanly without erroring or OOMing.
	bigCmd := "i=0; while [ $i -lt 300 ]; do echo line-$i-0123456789abcdef0123456789; i=$((i+1)); done"
	if runtime.GOOS == "windows" {
		bigCmd = "for /L %i in (1,1,300) do @echo line-%i-0123456789abcdef0123456789"
	}
	capRes := r.RunShell(context.Background(), t.TempDir(), bigCmd)
	if !capRes.Truncated {
		t.Fatalf("expected output to be truncated at %d bytes, got len=%d", r.MaxShellBytes, len(capRes.Output))
	}
	if !strings.Contains(capRes.Output, "output truncated") {
		t.Fatalf("expected truncation notice, got: %s", capRes.Output)
	}
}

func TestSafeRunnerCancellation(t *testing.T) {
	t.Parallel()

	r := NewSafeRunner()
	ctx, cancel := context.WithCancel(context.Background())

	go func() {
		time.Sleep(150 * time.Millisecond)
		cancel()
	}()

	sleepCmd := "sleep 10"
	if runtime.GOOS == "windows" {
		sleepCmd = "ping -n 10 127.0.0.1 >nul"
	}
	start := time.Now()
	res := r.RunShell(ctx, t.TempDir(), sleepCmd)
	elapsed := time.Since(start)

	if !res.Cancelled {
		t.Fatalf("expected Cancelled=true, got res=%+v", res)
	}
	if elapsed > 4*time.Second {
		t.Fatalf("cancellation took too long: %v", elapsed)
	}
	if !strings.Contains(res.Output, "cancelled") {
		t.Fatalf("expected cancelled marker in output, got: %q", res.Output)
	}
}

func TestSafeRunnerCompanionProgramOverrideAndProbe(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell stub script test is unix-only")
	}
	dir := t.TempDir()
	stub := filepath.Join(dir, "stub-brain")
	script := `#!/bin/sh
if [ "$#" -eq 1 ] && [ "$1" = "capabilities" ]; then
  printf '{"protocol":1,"consolidation":{"review_queue":true,"undo":true},"documents":{"formats":["md","pdf"]},"memory_lifecycle":["get","verify_references"],"workspace_retrieval":"explicit_read_only_databases","commands":[{"name":"custom-check","usage":"custom-check","short":"Custom capability tool"}]}\n'
  exit 0
fi
if [ "$1" = "capabilities" ]; then
  printf 'Error: unknown flag: %s\n' "$2" >&2
  exit 1
fi
printf 'token=AKIAIOSFODNN7EXAMPLE args=%s\n' "$*"
`
	if err := os.WriteFile(stub, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TRACE_BRAIN_BIN", stub)

	r := NewSafeRunner()
	res := r.RunBinary(context.Background(), dir, "trace-brain", []string{"facts", "list"})
	if res.IsErr {
		t.Fatalf("companion stub failed: %s", res.Output)
	}
	if strings.Contains(res.Output, "AKIAIOSFODNN7EXAMPLE") {
		t.Fatalf("companion output leaked secret: %s", res.Output)
	}
	if !strings.Contains(res.Output, "args=facts list") {
		t.Fatalf("unexpected companion args output: %s", res.Output)
	}

	installed, tools := r.ProbeCapabilities(context.Background(), dir, "trace-brain")
	if !installed {
		t.Fatal("expected trace-brain to be detected via TRACE_BRAIN_BIN")
	}
	byName := map[string]CompanionTool{}
	for _, tool := range tools {
		byName[tool.Name] = tool
	}
	for _, want := range []string{"/brain custom-check", "/brain consolidate scan", "/brain documents list", "/brain verify", "/brain workspace query"} {
		if _, ok := byName[want]; !ok {
			t.Fatalf("expected probed tool %q in %+v", want, tools)
		}
	}
	if got := strings.Join(byName["/brain documents list"].Args, " "); got != "documents list --root "+dir {
		t.Fatalf("documents list args = %q, want %q", got, "documents list --root "+dir)
	}
	if !strings.Contains(byName["/brain verify"].Usage, "<id>") {
		t.Fatalf("verify usage = %q, want <id>", byName["/brain verify"].Usage)
	}
	if !strings.Contains(byName["/brain workspace query"].Usage, "--databases") {
		t.Fatalf("workspace query usage = %q, want --databases", byName["/brain workspace query"].Usage)
	}
}

func TestSplitShellWords(t *testing.T) {
	t.Parallel()

	words, err := SplitShellWords(`trail create --title "Fix auth bug" --goal 'keep spaces' escaped\ arg`)
	if err != nil {
		t.Fatalf("SplitShellWords error: %v", err)
	}
	want := []string{"trail", "create", "--title", "Fix auth bug", "--goal", "keep spaces", "escaped arg"}
	if strings.Join(words, "|") != strings.Join(want, "|") {
		t.Fatalf("got %v, want %v", words, want)
	}
	if _, err := SplitShellWords(`trail "unterminated`); err == nil {
		t.Fatal("expected error for unterminated quote")
	}
}

func TestSafeRunnerRedactsTitleAndSingleLineTruncationBoundary(t *testing.T) {
	t.Parallel()

	r := &SafeRunner{
		CommandTimeout: 5 * time.Second,
		ShellTimeout:   5 * time.Second,
		MaxShellBytes:  40,
	}

	// Secret inside the shell command line must be redacted in RunResult.Title too.
	res := r.RunShell(context.Background(), t.TempDir(), "echo AKIAIOSFODNN7EXAMPLE")
	if strings.Contains(res.Title, "AKIAIOSFODNN7EXAMPLE") {
		t.Fatalf("secret leaked in RunResult.Title: %q", res.Title)
	}

	// Missing binary error path must also redact RunResult.Title.
	miss := r.RunBinary(context.Background(), t.TempDir(), "definitely-nonexistent-trace-bin", []string{"ghp_1234567890abcdef1234567890abcdef1234"})
	if strings.Contains(miss.Title, "ghp_1234567890abcdef1234567890abcdef1234") {
		t.Fatalf("secret leaked in missing-binary RunResult.Title: %q", miss.Title)
	}

	// Single-line output truncated mid-secret must drop the trailing partial token before redaction.
	if runtime.GOOS != "windows" {
		trunc := r.RunShell(context.Background(), t.TempDir(), "printf 'prefix-ok ghp_1234567890abcdef1234567890abcdef1234_tail'")
		if !trunc.Truncated {
			t.Fatalf("expected single-line output to be truncated at %d bytes, got %+v", r.MaxShellBytes, trunc)
		}
		if strings.Contains(trunc.Output, "ghp_") {
			t.Fatalf("partial secret prefix leaked across single-line cap boundary: %q", trunc.Output)
		}
		if !strings.Contains(trunc.Output, "prefix-ok") {
			t.Fatalf("expected safe prefix before whitespace to remain: %q", trunc.Output)
		}
	}
}
