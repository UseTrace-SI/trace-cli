package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"
)

// runRoot runs the real command tree against root.
func runRoot(t *testing.T, root string, args ...string) (string, error) {
	t.Helper()
	var jsonOutput bool
	var repoPath string
	cmd := newRootCommand(&repoPath, &jsonOutput, "0.0.0", "", "")
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs(append([]string{"--repo", root}, args...))
	err := cmd.Execute()
	return out.String(), err
}

func mustRunRoot(t *testing.T, root string, args ...string) string {
	t.Helper()
	out, err := runRoot(t, root, args...)
	if err != nil {
		t.Fatalf("trace %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return out
}

func TestEveryCommandIsDescribedAndGrouped(t *testing.T) {
	var jsonOutput bool
	var repoPath string
	root := newRootCommand(&repoPath, &jsonOutput, "0.0.0", "", "")
	present := map[string]bool{"completion": true, "help": true} // added by cobra
	for _, cmd := range root.Commands() {
		present[cmd.Name()] = true
		if !cmd.Hidden && cmd.GroupID == "" {
			t.Errorf("%s is in no help group", cmd.CommandPath())
		}
	}
	for _, group := range commandGroups {
		for _, name := range group.commands {
			if !present[name] {
				t.Errorf("group %s names the missing command %s", group.id, name)
			}
		}
	}
	var walk func(*cobra.Command)
	walk = func(parent *cobra.Command) {
		names := map[string]bool{}
		for _, cmd := range parent.Commands() {
			if names[cmd.Name()] {
				t.Errorf("%s is registered twice", cmd.CommandPath())
			}
			names[cmd.Name()] = true
			if cmd.Short == "" && cmd.Name() != "hook" && cmd.Name() != "trailer-hook" {
				t.Errorf("%s has no description", cmd.CommandPath())
			}
			walk(cmd)
		}
	}
	walk(root)
}

func TestSessionCommands(t *testing.T) {
	for _, env := range agentSessionEnv {
		t.Setenv(env.name, "")
	}
	r := newRewriteRepo(t, map[string]string{"app.go": baseGo})
	r.agentTurn("Add a symbol", map[string]string{"app.go": baseGo + "\nfunc NewSymbol() {}\n"})

	var current sessionDetail
	read := func(args ...string) sessionDetail {
		t.Helper()
		var d sessionDetail
		if err := json.Unmarshal([]byte(mustRunRoot(t, r.root, append(args, "--json")...)), &d); err != nil {
			t.Fatal(err)
		}
		return d
	}
	current = read("session", "current")
	if current.Resolution != "latest" || current.Agent != "codex" || !current.Active || current.Turns != 1 || current.Steps != 1 ||
		current.FilesChanged != 1 || current.Intent == "" {
		t.Fatalf("current = %+v", current)
	}
	t.Setenv("CODEX_THREAD_ID", "rewrite-session")
	if d := read("session", "current"); d.Resolution != "caller" || d.ID != current.ID {
		t.Fatalf("caller = %+v", d)
	}
	// The agent's own ID and a prefix both name the session.
	for _, name := range []string{"rewrite-session", current.ID[:12]} {
		if d := read("session", "info", name); d.ID != current.ID || d.Resolution != "" {
			t.Fatalf("info %s = %+v", name, d)
		}
	}
	if out := mustRunRoot(t, r.root, "session", "tokens"); !strings.Contains(out, current.ID) {
		t.Fatalf("tokens = %q", out)
	}
	if out := mustRunRoot(t, r.root, "session", "list"); !strings.Contains(out, current.ID) {
		t.Fatalf("list = %q", out)
	}
	for _, args := range [][]string{{"session", "stop"}, {"session", "stop", current.ID, "--all"}, {"session", "stop", "nope"}, {"session", "info", "nope"}} {
		if out, err := runRoot(t, r.root, args...); err == nil {
			t.Fatalf("%v accepted: %s", args, out)
		}
	}
	if out := mustRunRoot(t, r.root, "session", "stop", current.ID); !strings.Contains(out, "Marked "+current.ID) {
		t.Fatalf("stop = %q", out)
	}
	if d := read("session", "info", current.ID); d.Active || d.EndedAt == 0 {
		t.Fatalf("still active: %+v", d)
	}
	if out := mustRunRoot(t, r.root, "session", "stop", "--all"); !strings.Contains(out, "Nothing to stop") {
		t.Fatalf("second stop = %q", out)
	}
	// An agent that carries on makes its session active again.
	r.agentTurn("Carry on", map[string]string{"app.go": baseGo})
	if d := read("session", "info", current.ID); !d.Active || d.Turns != 2 {
		t.Fatalf("not reopened: %+v", d)
	}
}

func TestCheckpointRecapAndTrailShortcuts(t *testing.T) {
	r := newRewriteRepo(t, map[string]string{"app.go": baseGo})
	r.agentTurn("Add a symbol", map[string]string{"app.go": baseGo + "\nfunc NewSymbol() {}\n"})

	if out := mustRunRoot(t, r.root, "checkpoint", "list"); !strings.Contains(out, "Add a symbol") {
		t.Fatalf("list = %q", out)
	}
	if a, b := mustRunRoot(t, r.root, "checkpoint", "explain", "1"), mustRunRoot(t, r.root, "show", "1"); a != b || !strings.Contains(a, "NewSymbol") {
		t.Fatalf("explain differs from show:\n%s\n---\n%s", a, b)
	}
	if out := mustRunRoot(t, r.root, "checkpoint", "tokens", "1"); !strings.HasPrefix(out, "#1  codex") {
		t.Fatalf("tokens = %q", out)
	}
	if _, err := runRoot(t, r.root, "checkpoint", "tokens", "99"); err == nil {
		t.Fatal("missing step accepted")
	}
	if out := mustRunRoot(t, r.root, "recap"); !strings.Contains(out, "Today: 1 turns in 1 sessions, 1 files changed") || !strings.Contains(out, "Add a symbol") {
		t.Fatalf("recap = %q", out)
	}
	if _, err := runRoot(t, r.root, "recap", "--week", "--month"); err == nil {
		t.Fatal("two periods accepted")
	}

	var trail trailRecord
	if err := json.Unmarshal([]byte(mustRunRoot(t, r.root, "trail", "create", "--title", "Symbols", "--json")), &trail); err != nil {
		t.Fatal(err)
	}
	status := func() string {
		var d trailRecord
		if err := json.Unmarshal([]byte(mustRunRoot(t, r.root, "trail", "show", trail.ID, "--json")), &d); err != nil {
			t.Fatal(err)
		}
		return d.Status
	}
	mustRunRoot(t, r.root, "trail", "ready", trail.ID)
	if got := status(); got != "review" {
		t.Fatalf("ready left the trail %s", got)
	}
	mustRunRoot(t, r.root, "trail", "close", trail.ID)
	mustRunRoot(t, r.root, "trail", "reopen", trail.ID)
	if got := status(); got != "open" {
		t.Fatalf("reopen left the trail %s", got)
	}
	if out := mustRunRoot(t, r.root, "trail", "finding", "list", trail.ID); !strings.Contains(out, "No findings") {
		t.Fatalf("findings = %q", out)
	}
	var plan struct {
		Step     int64
		Mode     string
		Launched bool
	}
	if err := json.Unmarshal([]byte(mustRunRoot(t, r.root, "trail", "resume", trail.ID, "--no-launch", "--no-rewind", "--json")), &plan); err != nil {
		t.Fatal(err)
	}
	if plan.Step != trail.HeadStep || plan.Mode != "in-place" || plan.Launched {
		t.Fatalf("plan = %+v", plan)
	}
	if _, err := runRoot(t, r.root, "trail", "resume", "nope", "--no-launch"); err == nil {
		t.Fatal("missing trail accepted")
	}
}

func TestRecapSince(t *testing.T) {
	now := time.Date(2026, 3, 5, 14, 30, 0, 0, time.UTC)
	for period, want := range map[string]string{"today": "2026-03-05", "week": "2026-02-27", "month": "2026-03-01", "90 days": "2025-12-06"} {
		if got := recapSince(period, now).Format("2006-01-02"); got != want {
			t.Errorf("%s starts %s, want %s", period, got, want)
		}
	}
}

func TestSessionAttach(t *testing.T) {
	const sid = "0a1b2c3d-0000-4000-8000-000000000001"
	key := "ghp_" + strings.Repeat("a1B2", 9) // shaped like a token, not one
	root := competitiveRepo(t)
	store := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", store)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("TRACE_HOME", t.TempDir())
	project := filepath.Join(store, "projects", "-work")
	if err := os.MkdirAll(project, 0700); err != nil {
		t.Fatal(err)
	}
	write := func(cwd string) {
		t.Helper()
		record := func(v map[string]any) string {
			v["sessionId"], v["cwd"], v["timestamp"] = sid, cwd, "2026-01-02T03:04:05.000Z"
			b, err := json.Marshal(v)
			if err != nil {
				t.Fatal(err)
			}
			return string(b) + "\n"
		}
		body := record(map[string]any{"type": "user", "message": map[string]any{"content": "use " + key + " to add retry"}}) +
			record(map[string]any{"type": "assistant", "message": map[string]any{"content": []any{map[string]any{"type": "text", "text": "Added retry."}}}})
		if err := os.WriteFile(filepath.Join(project, sid+".jsonl"), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := runRoot(t, root, "session", "attach", sid); err == nil || !strings.Contains(err.Error(), "no Claude Code transcript") {
		t.Fatalf("missing transcript: %v", err)
	}
	write(t.TempDir())
	if _, err := runRoot(t, root, "session", "attach", sid); err == nil || !strings.Contains(err.Error(), "not in this repository") {
		t.Fatalf("another repository's session: %v", err)
	}
	for _, bad := range []string{"../../etc/passwd", "short", "a/b/c/d/e/f/g"} {
		if _, err := runRoot(t, root, "session", "attach", bad); err == nil || !strings.Contains(err.Error(), "invalid") {
			t.Fatalf("%q: %v", bad, err)
		}
	}
	write(root)
	if out := mustRunRoot(t, root, "session", "attach", sid); !strings.Contains(out, "1 turns and 2 messages") {
		t.Fatalf("attach = %q", out)
	}
	messages := mustRunRoot(t, root, "messages", "--json")
	if strings.Contains(messages, key) || !strings.Contains(messages, "add retry") {
		t.Fatalf("messages = %q", messages)
	}
	if _, err := runRoot(t, root, "session", "attach", sid); err == nil || !strings.Contains(err.Error(), "already in the history") {
		t.Fatalf("attached twice: %v", err)
	}
	mustRunRoot(t, root, "undo")
	if out := mustRunRoot(t, root, "messages", "--json"); strings.Contains(out, "add retry") {
		t.Fatalf("undo kept the session: %q", out)
	}
	mustRunRoot(t, root, "session", "attach", sid)
}

func TestDoctorLogsAndBundle(t *testing.T) {
	root := competitiveRepo(t)
	if out := mustRunRoot(t, root, "doctor", "logs"); !strings.Contains(out, "not logged anything") {
		t.Fatalf("empty log = %q", out)
	}
	log := filepath.Join(root, ".trace", "daemon.log")
	if err := os.WriteFile(log, []byte("one\ntwo\nthree\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if out := mustRunRoot(t, root, "doctor", "logs", "--tail", "2"); out != "two\nthree\n" {
		t.Fatalf("tail = %q", out)
	}
	var out bytes.Buffer
	offset, err := copyNewLog(&out, log, 8)
	if err != nil || out.String() != "three\n" || offset != 14 {
		t.Fatalf("new lines = %q %d %v", out.String(), offset, err)
	}
	// A rotated log is shorter and is read from its start.
	if err := os.WriteFile(log, []byte("new\n"), 0600); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if offset, err = copyNewLog(&out, log, offset); err != nil || out.String() != "new\n" || offset != 4 {
		t.Fatalf("rotated = %q %d %v", out.String(), offset, err)
	}
	bundle := filepath.Join(t.TempDir(), "report.json")
	mustRunRoot(t, root, "doctor", "bundle", bundle)
	data, err := os.ReadFile(bundle)
	if err != nil || !json.Valid(data) || strings.Contains(string(data), "daemon.log") {
		t.Fatalf("bundle = %s %v", data, err)
	}
}
