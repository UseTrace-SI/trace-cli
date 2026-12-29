package cli

import (
	"crypto/ed25519"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/UseTrace-SI/trace-cli/internal/engine"
	"github.com/UseTrace-SI/trace-cli/internal/event"
	"github.com/UseTrace-SI/trace-cli/internal/notes"
	"github.com/UseTrace-SI/trace-cli/internal/notesig"
)

func TestActionsPullRequestAndNotesCarryOfflineE2E(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell action E2E runs on POSIX")
	}
	if _, err := exec.LookPath("jq"); err != nil {
		t.Skip("jq not installed")
	}
	traceHome := t.TempDir()
	t.Setenv("TRACE_HOME", traceHome)
	t.Setenv("GIT_AUTHOR_NAME", "Trace")
	t.Setenv("GIT_AUTHOR_EMAIL", "trace@example.invalid")
	t.Setenv("GIT_COMMITTER_NAME", "Trace")
	t.Setenv("GIT_COMMITTER_EMAIL", "trace@example.invalid")
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)

	// Build the real trace binary into a temp dir.
	binDir := t.TempDir()
	traceBin := filepath.Join(binDir, "trace")
	build := exec.Command("go", "build", "-o", traceBin, "../../cmd/trace")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build trace: %v\n%s", err, out)
	}

	// Fake gh CLI capturing PR comment POST/PATCH, serving reviews and merged PR lookups.
	ghLog := filepath.Join(binDir, "gh-comment.json")
	reviewsJSON := filepath.Join(binDir, "reviews.json")
	pullsLine := filepath.Join(binDir, "commit-pulls.txt")
	if err := os.WriteFile(reviewsJSON, []byte("[]\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(pullsLine, []byte(""), 0600); err != nil {
		t.Fatal(err)
	}
	ghScript := `#!/bin/sh
set -eu
case "$*" in
  *"/reviews"*)
    cat "` + reviewsJSON + `"
    ;;
  *"/check-runs?"*)
    printf '[{"total_count":1,"check_runs":[{"id":9,"name":"unit tests","head_sha":"%s","status":"completed","conclusion":"success","check_suite":{"id":1}}]}]' "$CHECKED"
    ;;
  *"/statuses?"*)
    printf '[]'
    ;;
  *"graphql"*)
    printf '[{"data":{"repository":{"pullRequest":{"reviewThreads":{"nodes":[]}}}}}]'
    ;;
  *"/commits/"*"/pulls"*)
    cat "` + pullsLine + `"
    ;;
  *"--method POST"*"/issues/"*"/comments"*|*"--method PATCH"*"/issues/comments/"*)
    while [ $# -gt 0 ]; do
      if [ "$1" = "--input" ]; then cp "$2" "` + ghLog + `"; fi
      shift
    done
    printf '{"id":42}\n'
    ;;
  *"/issues/"*"/comments"*)
    printf ''
    ;;
  *)
    printf '{}\n'
    ;;
esac
`
	if err := os.WriteFile(filepath.Join(binDir, "gh"), []byte(ghScript), 0755); err != nil {
		t.Fatal(err)
	}

	gitCmd := func(dir string, args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Trace", "GIT_AUTHOR_EMAIL=trace@example.invalid",
			"GIT_COMMITTER_NAME=Trace", "GIT_COMMITTER_EMAIL=trace@example.invalid",
			"GIT_CONFIG_GLOBAL="+os.DevNull,
		)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}

	remote := t.TempDir()
	gitCmd(remote, "init", "--bare", "-q")

	work := t.TempDir()
	gitCmd(work, "init", "-q", "-b", "main")
	gitCmd(work, "remote", "add", "origin", remote)

	key, err := notesig.LoadOrCreateKey()
	if err != nil {
		t.Fatal(err)
	}
	trustLine := notesig.TrustLine(key.Public().(ed25519.PublicKey))
	if err := os.WriteFile(filepath.Join(work, ".trace-keys"), []byte(trustLine+"\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(work, ".trace-policy"), []byte("require-signed-notes\nprotect-agent-configs\nrequire-check unit tests\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(work, "app.go"), []byte("package app\n"), 0644); err != nil {
		t.Fatal(err)
	}
	gitCmd(work, "add", ".trace-keys", ".trace-policy", "app.go")
	gitCmd(work, "commit", "-q", "-m", "base")
	baseSHA := gitCmd(work, "rev-parse", "HEAD")
	gitCmd(work, "push", "-q", "origin", "main")

	// Record an AI turn with cost on feature branch touching app.go.
	gitCmd(work, "checkout", "-q", "-b", "feat/ai-change")
	e, err := engine.Open(work)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.Baseline(); err != nil {
		t.Fatal(err)
	}
	if err := e.Process(event.Event{Kind: event.SessionStart, Agent: "claude-code", AgentSessionID: "s1", Worktree: work, At: 1000}); err != nil {
		t.Fatal(err)
	}
	if err := e.Process(event.Event{Kind: event.TurnStart, Agent: "claude-code", AgentSessionID: "s1", Prompt: "add helper", Worktree: work, At: 1100}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(work, "app.go"), []byte("package app\n\nfunc Helper() int { return 42 }\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := e.Process(event.Event{Kind: event.ToolEdit, Agent: "claude-code", AgentSessionID: "s1", ToolName: "Edit", Paths: []string{filepath.Join(work, "app.go")}, Worktree: work, At: 1200}); err != nil {
		t.Fatal(err)
	}
	if err := e.Process(event.Event{Kind: event.TurnEnd, Agent: "claude-code", AgentSessionID: "s1", Model: "claude-sonnet-4-5-20250929", TokensIn: 1000, TokensOut: 200, Worktree: work, At: 1300}); err != nil {
		t.Fatal(err)
	}
	gitCmd(work, "add", "app.go")
	gitCmd(work, "commit", "-q", "-m", "feat: add helper")
	headSHA := gitCmd(work, "rev-parse", "HEAD")
	if res, err := notes.Write(e.DB, e.Blobs, work, headSHA, true, false); err != nil || res.Status != notes.Written {
		t.Fatalf("notes.Write: %+v %v", res, err)
	}
	var turnID string
	if err := e.DB.QueryRow("SELECT id FROM turns").Scan(&turnID); err != nil {
		t.Fatal(err)
	}
	e.Close()
	gitCmd(work, "push", "-q", "origin", "feat/ai-change")
	gitCmd(work, "push", "-q", "origin", "refs/notes/trace:refs/notes/trace")

	// Run real actions/pull-request/check.sh on a fresh clone (as CI does).
	ciDir := t.TempDir()
	gitCmd(ciDir, "clone", "-q", "-b", "main", remote, ".")
	gitCmd(ciDir, "fetch", "-q", "origin", "feat/ai-change")
	outDir := t.TempDir()
	ghOut := filepath.Join(outDir, "gh-out.txt")

	actionScript, err := filepath.Abs("../../actions/pull-request/check.sh")
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("sh", actionScript)
	cmd.Dir = ciDir
	cmd.Env = append(os.Environ(),
		"PATH="+binDir+":"+os.Getenv("PATH"),
		"TRACE="+traceBin,
		"PR_BASE="+baseSHA,
		"PR_HEAD="+headSHA,
		"PR_NUMBER=7",
		"GITHUB_REPOSITORY=UseTrace-SI/demo",
		"PR_OUTPUT_DIR="+outDir,
		"GITHUB_OUTPUT="+ghOut,
		"GITHUB_STEP_SUMMARY="+filepath.Join(outDir, "summary.md"),
		"CHECKED="+headSHA,
		"PR_REQUIRE_VERIFIED=true",
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("actions/pull-request/check.sh failed: %v\n%s", err, out)
	}
	commentBody, err := os.ReadFile(ghLog)
	if err != nil {
		t.Fatalf("expected PR comment to be posted: %v", err)
	}
	for _, want := range []string{"<!-- trace-pull-request-report -->", "**Policy:** passed", "Trace: Ready", "| unit tests | passed |", "signed note", turnID} {
		if !strings.Contains(string(commentBody), want) {
			t.Fatalf("missing %q in the PR comment:\n%s", want, commentBody)
		}
	}
	if summary, err := os.ReadFile(filepath.Join(outDir, "summary.md")); err != nil || !strings.Contains(string(summary), "Trace: Ready") {
		t.Fatalf("job summary = %q, %v", summary, err)
	}
	if outputs, err := os.ReadFile(ghOut); err != nil || !strings.Contains(string(outputs), "readiness=ready\n") || !strings.Contains(string(outputs), "policy=passed\n") {
		t.Fatalf("outputs = %q, %v", outputs, err)
	}
	// The same pull request whose check never ran on this commit.
	unproven := exec.Command("sh", actionScript)
	unproven.Dir = ciDir
	unproven.Env = append(slices.Clone(cmd.Env), "CHECKED="+baseSHA, "PR_FAIL_ON_POLICY=false")
	if out, err := unproven.CombinedOutput(); err == nil || !strings.Contains(string(out), "not verified (pending)") {
		t.Fatalf("an unproven pull request passed: %v\n%s", err, out)
	}
	if _, err := os.Stat(filepath.Join(outDir, "trace-policy.sarif")); err != nil {
		t.Fatalf("expected SARIF output file: %v", err)
	}

	// Simulate server-side squash merge on main, then run real actions/notes-carry/carry.sh.
	gitCmd(ciDir, "checkout", "-q", "main")
	gitCmd(ciDir, "merge", "--squash", "-q", headSHA)
	gitCmd(ciDir, "commit", "-q", "-m", "feat: add helper (#7)")
	squashSHA := gitCmd(ciDir, "rev-parse", "HEAD")
	gitCmd(ciDir, "push", "-q", "origin", "main")
	if err := os.WriteFile(pullsLine, []byte("7\t"+headSHA+"\t"+squashSHA+"\tmain\n"), 0600); err != nil {
		t.Fatal(err)
	}

	carryScript, err := filepath.Abs("../../actions/notes-carry/carry.sh")
	if err != nil {
		t.Fatal(err)
	}
	carryCmd := exec.Command("sh", carryScript)
	carryOut := filepath.Join(outDir, "transfer.txt")
	carryCmd.Dir = ciDir
	carryCmd.Env = append(os.Environ(),
		"PATH="+binDir+":"+os.Getenv("PATH"),
		"TRACE="+traceBin,
		"CARRY_BEFORE="+baseSHA,
		"CARRY_AFTER="+squashSHA,
		"CARRY_BRANCH=main",
		"GITHUB_OUTPUT="+carryOut,
		"GITHUB_STEP_SUMMARY="+filepath.Join(outDir, "carry.md"),
		"GITHUB_REPOSITORY=UseTrace-SI/demo",
		// CI may itself run for a pull request; the script accepts only pushes.
		"GITHUB_EVENT_NAME=push",
		"CARRY_REMOTE=origin",
	)
	if out, err := carryCmd.CombinedOutput(); err != nil {
		t.Fatalf("actions/notes-carry/carry.sh failed: %v\n%s", err, out)
	}
	for _, want := range []string{"status=carried", "pull-requests=1", "commits-written=1", "lines-carried=2", "pushed=true"} {
		if b, err := os.ReadFile(carryOut); err != nil || !strings.Contains(string(b), want+"\n") {
			t.Fatalf("expected %s, got %s (%v)", want, b, err)
		}
	}
	tip := gitCmd(remote, "rev-parse", "refs/notes/trace")
	again := exec.Command("sh", carryScript)
	again.Dir = ciDir
	again.Env = append(slices.Clone(carryCmd.Env), "GITHUB_EVENT_NAME=pull_request",
		"CARRY_PR_NUMBER=7", "CARRY_PR_MERGED=true", "CARRY_PR_ACTION=closed",
		"CARRY_PR_HEAD="+headSHA, "CARRY_PR_MERGE="+squashSHA)
	if out, err := again.CombinedOutput(); err != nil || !strings.Contains(string(out), "status=already-present") ||
		!strings.Contains(string(out), "pushed=false") || tip != gitCmd(remote, "rev-parse", "refs/notes/trace") {
		t.Fatalf("rerun on merged pull request changed notes: %s %v", out, err)
	}

	// Verify fresh clone sees carried attribution on squashed commit via trace blame!
	verifyDir := t.TempDir()
	gitCmd(verifyDir, "clone", "-q", "-b", "main", remote, ".")
	fetch := exec.Command(traceBin, "--repo", verifyDir, "notes", "fetch", "origin")
	if out, err := fetch.CombinedOutput(); err != nil {
		t.Fatalf("trace notes fetch: %v\n%s", err, out)
	}
	blame := exec.Command(traceBin, "--repo", verifyDir, "blame", "app.go", "--json")
	blameOut, err := blame.CombinedOutput()
	if err != nil {
		t.Fatalf("trace blame after squash carry: %v\n%s", err, blameOut)
	}
	// The turn has the ID its author's machine gave it, two clones and a squash later.
	if !strings.Contains(string(blameOut), `"turn_id":"`+turnID+`"`) {
		t.Fatalf("blame does not name turn %s:\n%s", turnID, blameOut)
	}
	if !strings.Contains(string(blameOut), `"tool":"claude-code"`) || !strings.Contains(string(blameOut), `"signature":"valid"`) || !strings.Contains(string(blameOut), `"carried_from":"`+headSHA+`"`) {
		t.Fatalf("expected valid carried claude-code attribution after squash merge, got:\n%s", string(blameOut))
	}
}
