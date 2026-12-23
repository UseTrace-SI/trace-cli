package cli

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/UseTrace-SI/trace-cli/internal/engine"
	"github.com/UseTrace-SI/trace-cli/internal/event"
	"github.com/UseTrace-SI/trace-cli/internal/review"
)

func TestTrailOpenWorktreeBriefAndLaunch(t *testing.T) {
	t.Setenv("TRACE_HOME", t.TempDir())
	root := t.TempDir()
	for _, args := range [][]string{
		{"init", "-q", "-b", "main"},
		{"config", "user.email", "trace@example.com"},
		{"config", "user.name", "Trace"},
	} {
		if out, err := exec.Command("git", append([]string{"-C", root}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "app.go"), []byte("package app\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("git", "-C", root, "add", "app.go").CombinedOutput(); err != nil {
		t.Fatalf("git add: %v: %s", err, out)
	}
	if out, err := exec.Command("git", "-C", root, "commit", "-qm", "initial").CombinedOutput(); err != nil {
		t.Fatalf("git commit: %v: %s", err, out)
	}
	if err := addExclude(root); err != nil {
		t.Fatal(err)
	}
	e, err := engine.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.Baseline(); err != nil {
		t.Fatal(err)
	}
	if err := e.Process(event.Event{Kind: event.TurnEnd, Agent: "claude-code", AgentSessionID: "sess-1", Worktree: root, Prompt: "fix retry", At: time.Now().UnixMilli()}); err != nil {
		t.Fatal(err)
	}
	_ = e.Close()

	var jsonOut bool
	out, err := runTestCommand(t, trailCommand(&root, &jsonOut), "create", "--title", "Retry Logic", "--goal", "Fix token ghp_abcdefghijklmnopqrstuvwxyz")
	if err != nil {
		t.Fatalf("trail create: %v (%s)", err, out)
	}
	jsonOut = true
	listRaw, err := runTestCommand(t, trailCommand(&root, &jsonOut), "list")
	if err != nil {
		t.Fatalf("trail list: %v", err)
	}
	var trails []trailRecord
	if err := json.Unmarshal([]byte(listRaw), &trails); err != nil || len(trails) != 1 {
		t.Fatalf("trails = %s, %v", listRaw, err)
	}
	trailID := trails[0].ID

	// Attach one finding so brief includes it.
	e, err = engine.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := attachTrailFindings(e, trailID, []review.Finding{{
		Severity:  "high",
		File:      "app.go",
		StartLine: 1,
		Title:     "Missing timeout",
	}}, trailReviewMetadata{}); err != nil {
		t.Fatal(err)
	}
	_ = e.Close()

	var launchedAgent, launchedDir, launchedPrompt string
	origLaunch := launchInteractiveAgent
	t.Cleanup(func() { launchInteractiveAgent = origLaunch })
	launchInteractiveAgent = func(agent, dir, prompt string) error {
		launchedAgent, launchedDir, launchedPrompt = agent, dir, prompt
		return nil
	}

	openRaw, err := runTestCommand(t, trailCommand(&root, &jsonOut), "open", trailID[:8], "--agent", "codex")
	if err != nil {
		t.Fatalf("trail open: %v (%s)", err, openRaw)
	}
	var res trailOpenResult
	if err := json.Unmarshal([]byte(openRaw), &res); err != nil {
		t.Fatalf("decode open: %v (%s)", err, openRaw)
	}
	if res.TrailID != trailID || !res.Launched || res.Reused || res.Agent != "codex" {
		t.Fatalf("unexpected result: %+v", res)
	}
	if launchedAgent != "codex" || launchedDir != res.Worktree || !strings.Contains(launchedPrompt, res.BriefPath) {
		t.Fatalf("launch args: agent=%q dir=%q prompt=%q", launchedAgent, launchedDir, launchedPrompt)
	}
	briefBytes, err := os.ReadFile(res.BriefPath)
	if err != nil {
		t.Fatalf("reading brief: %v", err)
	}
	brief := string(briefBytes)
	if !strings.Contains(brief, "Retry Logic") || !strings.Contains(brief, "Missing timeout") || strings.Contains(brief, "ghp_abcdefghijklmnopqrstuvwxyz") {
		t.Fatalf("unexpected brief contents:\n%s", brief)
	}

	// Second open reuses the existing worktree cleanly with --no-launch.
	launchedAgent = ""
	reuseRaw, err := runTestCommand(t, trailCommand(&root, &jsonOut), "open", "Retry Logic", "--no-launch")
	if err != nil {
		t.Fatalf("trail open reuse: %v (%s)", err, reuseRaw)
	}
	var res2 trailOpenResult
	if err := json.Unmarshal([]byte(reuseRaw), &res2); err != nil {
		t.Fatalf("decode reuse: %v", err)
	}
	if !res2.Reused || res2.Launched || res2.Worktree != res.Worktree {
		t.Fatalf("expected reuse, got %+v", res2)
	}
	if launchedAgent != "" {
		t.Fatalf("launched unexpectedly on --no-launch: %q", launchedAgent)
	}
}
