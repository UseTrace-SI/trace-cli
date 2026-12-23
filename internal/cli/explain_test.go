package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/UseTrace-SI/trace-cli/internal/explain"
	"github.com/UseTrace-SI/trace-cli/internal/fakebin"
	"github.com/UseTrace-SI/trace-cli/internal/relevant"
	"github.com/UseTrace-SI/trace-cli/internal/report"
	"github.com/UseTrace-SI/trace-cli/internal/syncclient"
	"github.com/UseTrace-SI/trace-cli/internal/testreport"
	"github.com/UseTrace-SI/trace-cli/internal/verify"
)

const (
	secretCanary = "ghp_CANARYabcdefghijklmnopqrstuvwx"
	replyCanary  = "CANARY-private-reply"
)

// explained runs the command for people and for programs.
func explained(t *testing.T, root string, args ...string) (*explain.Answer, string) {
	t.Helper()
	var a explain.Answer
	out := mustRunRoot(t, root, append([]string{"explain", "--json"}, args...)...)
	if err := json.Unmarshal([]byte(out), &a); err != nil {
		t.Fatalf("trace explain %q: %v\n%s", args, err, out)
	}
	for _, null := range []string{`"related_files":null`, `"tools":null`, `"checks":null`, `"findings":null`, `"recovery":null`, `"missing":null`} {
		if strings.Contains(out, null) {
			t.Errorf("%s in %s", null, out)
		}
	}
	return &a, mustRunRoot(t, root, append([]string{"explain"}, args...)...)
}

func missing(a *explain.Answer, what string) string {
	for _, m := range a.Missing {
		if m.What == what {
			return m.Why
		}
	}
	return ""
}

func wantText(t *testing.T, text string, wants ...string) {
	t.Helper()
	for _, want := range wants {
		if !strings.Contains(text, want) {
			t.Errorf("the answer lacks %q:\n%s", want, text)
		}
	}
}

// retryGraph answers for the line of newPullRequest that is wrong.
func retryGraph(t *testing.T) {
	t.Helper()
	t.Setenv("TRACE_GRAPH_BIN", fakebin.Script(t, t.TempDir(), "trace-graph", `cat <<'X'
{"protocol":1,"changed":[{"file":"billing/retry.go","name":"Retry","kind":"func","line":3,"changed_lines":[{"start":4,"end":4}],"language":"go","call_targets":"types",
"callers":[{"file":"billing/charge.go","name":"Charge","kind":"func","line":9,"evidence":"typed","distance":1},{"file":"api/pay.go","name":"Pay","kind":"func","line":2,"evidence":"typed","distance":2}],"caller_count":2,
"tests":[{"test":"t1","evidence":"typed","distance":2,"how":"reaches it through Charge"}],"test_count":1}],
"tests":[{"id":"t1","scope":"test","file":"billing/retry_test.go","line":7,"name":"TestRetryIdempotent","runner":"go","package":"example.com/shop/billing"}],"skipped":[]}
X
`))
}

// The index describes the files as they are now, so it answers for a commit
// only while nothing else has changed.
func TestExplainAsksTheGraphForTheRightVersion(t *testing.T) {
	p := newPullRequest(t)
	asked := filepath.Join(t.TempDir(), "asked")
	t.Setenv("TRACE_GRAPH_BIN", fakebin.Script(t, t.TempDir(), "trace-graph", `printf '%s ' "$@" > '`+asked+`'; echo '{"protocol":1,"changed":[],"tests":[],"skipped":[]}'`))
	ask := func(args ...string) string {
		t.Helper()
		explained(t, p.root, append([]string{"billing/retry.go:4"}, args...)...)
		b, err := os.ReadFile(asked)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	if got := ask("--rev", p.b); strings.Contains(got, "--rev") {
		t.Errorf("for the commit that is checked out: %s", got)
	}
	if got := ask("--rev", p.a); !strings.Contains(got, "--rev "+p.a) {
		t.Errorf("for another commit: %s", got)
	}
	p.write("billing/other.go", "package billing\n")
	if got := ask("--rev", p.b); !strings.Contains(got, "--rev "+p.b) {
		t.Errorf("for the commit that is checked out, with a file that is not in it: %s", got)
	}
	if got := ask(); strings.Contains(got, "--rev") {
		t.Errorf("for the file as it is: %s", got)
	}
}

// The line of the review scenario, on the computer where it was written and in
// the clone of a second developer.
func TestExplainOnBothSidesOfAPullRequest(t *testing.T) {
	p := newPullRequest(t)
	retryGraph(t)
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := p.e.DB.Exec(query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec("DELETE FROM messages WHERE turn_id=?", p.badTurn)
	exec("INSERT INTO messages(id,session_id,turn_id,role,content,at) SELECT 'm1',session_id,id,'user',?,1 FROM turns WHERE id=?", promptCanary+" with "+secretCanary, p.badTurn)
	exec("INSERT INTO messages(id,session_id,turn_id,role,content,at) SELECT 'm2',session_id,id,'assistant',?,2 FROM turns WHERE id=?", replyCanary, p.badTurn)
	exec("UPDATE turns SET tool_calls=? WHERE id=?", `[{"name":"Bash","path":"","command":"echo `+replyCanary+`"},{"name":"Bash"},{"name":"Edit","path":"billing/retry.go"},{"name":"Read","path":"billing/go.txt"}]`, p.badTurn)
	// A prompt that an older version kept with its secret.
	exec("UPDATE turns SET prompt=? WHERE id=?", promptCanary+" retry faster with "+secretCanary, p.badTurn)
	exec("INSERT INTO trails(id,title,kind,base_step,head_step,created_at,goal,status,updated_at) VALUES('t','Retry','feature',1,1,1,'','open',1)")
	exec("INSERT INTO trail_findings(trail_id,finding_id,severity,summary,file,line,status,review_head) VALUES('t','f1','high',?,'billing/retry.go',4,'open',?),('t','f2','high','x','other.go',4,'open',?),('t','f3','high','x','billing/retry.go',4,'resolved',?)",
		replyCanary, p.b, p.b, p.b)
	eval := func(id, head string, at int) {
		t.Helper()
		packed, err := testreport.Pack([]testreport.Report{{Format: testreport.Go, Cases: []testreport.Case{{Suite: "example.com/shop/billing", Name: "TestRetryIdempotent", Status: testreport.Passed}}}})
		if err != nil {
			t.Fatal(err)
		}
		exec("INSERT INTO trail_evals(id,trail_id,name,status,exit_code,duration_ms,command,head,step,required,created_at,input_state,results) VALUES(?,'t','unit','pass',0,1,?,?,1,1,?,'clean',?)", id, "go test "+replyCanary, head, at, packed)
	}
	eval("e1", p.a, 10)

	// Ada, whose computer has the history.
	a, text := explained(t, p.root, "billing/retry.go:4")
	if o := a.Origin; o.Author != report.AI || o.Agent != "claude-code" || o.TurnID != p.badTurn || o.Match != "exact" || o.Evidence != "recorded" || o.Step == 0 || o.Session == "" {
		t.Errorf("origin: %+v", o)
	}
	if a.Code != "\treturn n * 2" || a.Commit == nil || a.Commit.SHA != p.b || a.Commit.Subject != "faster" || a.Commit.Author != "Test" {
		t.Errorf("line and commit: %q %+v", a.Code, a.Commit)
	}
	if c := a.Checkout; c.Head != p.b || c.Branch != "feature" || c.Revision != "" || c.Uncommitted || c.Folder == "" {
		t.Errorf("checkout: %+v", c)
	}
	if c := a.Change; c == nil || c.By != "turn" || !slices.Equal(c.Removed, []string{"\treturn n"}) || !slices.Equal(c.Added, []string{"\treturn n * 2"}) || c.StartLine != 4 {
		t.Errorf("change: %+v", c)
	}
	if want := []explain.Tool{{Name: "Edit", Calls: 1, OnFile: 1}, {Name: "Bash", Calls: 2}, {Name: "Read", Calls: 1}}; !slices.Equal(a.Tools, want) {
		t.Errorf("tools: %+v", a.Tools)
	}
	if u := a.Use; u == nil || u.Name != "Retry" || u.State != relevant.NotRun || len(u.Callers) != 2 || len(u.Tests) != 1 {
		t.Errorf("use: %+v", u)
	}
	if len(a.Checks) != 1 || a.Checks[0].State != verify.Stale || len(a.Findings) != 1 || a.Findings[0].ID != "f1" {
		t.Errorf("checks %+v, findings %+v", a.Checks, a.Findings)
	}
	if len(a.Recovery) != 2 || a.Recovery[0].State != "ready" || a.Recovery[1].State != "ready" || a.Recovery[0].Command != "trace revert "+p.badTurn || a.Recovery[1].Command != "git revert "+p.b[:8] {
		t.Errorf("recovery: %+v", a.Recovery)
	}
	if c := a.Conversation; c.State != "here" || c.Messages != 2 || len(c.Items) != 0 {
		t.Errorf("conversation: %+v", c)
	}
	wantText(t, text, "Written by   claude-code", "exact: a tool call of the turn changed it", "Asked to     "+promptCanary+" retry faster with ", "Turn         trace://turn/"+p.badTurn,
		`Commit       `+p.b[:8]+` "faster", made by Test`, "  - \treturn n\n  + \treturn n * 2\n", "Tools        Edit 1 (1 on this file), Bash 2, Read 1",
		"Code         Retry (billing/retry.go:3), used by Charge (billing/charge.go:9) and 1 more", "TestRetryIdempotent (billing/retry_test.go:7) reaches it through Charge",
		"passed on "+p.a[:8], "high, open, at line 4: trace trail finding show t f1", "The conversation (2 messages) is not shown. Add --conversation to read it.")
	if a.Conversation.URL != "" {
		t.Errorf("a dashboard address without an upload: %q", a.Conversation.URL)
	}
	for name, private := range map[string]string{"the reply, a command or a finding": replyCanary, "a secret": secretCanary} {
		if strings.Contains(text, private) || strings.Contains(asJSON(t, a), private) {
			t.Errorf("the summary shows %s:\n%s", name, text)
		}
	}
	a, text = explained(t, p.root, "billing/retry.go:4", "--conversation")
	if strings.Contains(text+asJSON(t, a), secretCanary) || len(a.Conversation.Items) != 2 || a.Conversation.Items[0].Role != "user" {
		t.Errorf("the conversation: %+v", a.Conversation)
	}
	wantText(t, text, "[user] "+promptCanary, "[assistant] "+replyCanary)

	// The dashboard's page for the turn is named once the turn is there.
	link := func(server, mode, sessions, turns string) string {
		t.Helper()
		cfg := syncclient.Config{Endpoint: "https://trace.example/", Remote: "acme/shop", Mode: mode, ConnectionID: "c1"}
		target := server + "|acme/shop|" + mode + "|v2"
		if mode == "personal" {
			target += "|c1"
		}
		for name, v := range map[string]any{"login.json": cfg, "sync-state.json": syncclient.State{Target: target, Cursors: map[string]string{"sessions": sessions, "turns": turns}}} {
			if err := os.WriteFile(filepath.Join(p.root, ".trace", name), []byte(asJSON(t, v)), 0600); err != nil {
				t.Fatal(err)
			}
		}
		a, text := explained(t, p.root, "billing/retry.go:4")
		if url := a.Conversation.URL; (url != "") != strings.Contains(text, "On the dashboard, for those who may read this history:\n  "+url+"\n") {
			t.Errorf("the address %q is not what the text says:\n%s", url, text)
		}
		return a.Conversation.URL
	}
	session, server, page := a.Origin.Session, "https://trace.example/", "https://trace.example/workspace?"
	for _, tc := range []struct{ server, mode, sessions, turns, want string }{
		{server, "personal", session, p.badTurn, page + "repo=acme%2Fshop&turn=" + p.badTurn},
		{server, "team", session, p.badTurn, page + "mode=team&repo=acme%2Fshop&turn=" + p.badTurn},
		{server, "pro", session, p.badTurn, ""}, // only this computer can decrypt it
		{server, "personal", session, "", ""},
		{server, "personal", "", p.badTurn, ""},
		{"https://old.example", "personal", session, p.badTurn, ""}, // uploaded, but to another server
	} {
		if got := link(tc.server, tc.mode, tc.sessions, tc.turns); got != tc.want {
			t.Errorf("uploaded to %s in %s mode up to session %q and turn %q: %q, want %q", tc.server, tc.mode, tc.sessions, tc.turns, got, tc.want)
		}
	}
	for _, name := range []string{"login.json", "sync-state.json"} {
		if err := os.Remove(filepath.Join(p.root, ".trace", name)); err != nil {
			t.Fatal(err)
		}
	}

	// A result for this very commit counts.
	eval("e2", p.b, 20)
	if a, _ = explained(t, p.root, "billing/retry.go:4"); a.Use.State != relevant.Passed || a.Checks[0].State != verify.Passed {
		t.Errorf("after the test passed: %+v %+v", a.Use, a.Checks)
	}
	// It does not count for code that is not committed.
	p.write("billing/retry.go", strings.Replace(p.read("billing/retry.go"), "invoice", "nightly invoice", 1))
	a, text = explained(t, p.root, "billing/retry.go:4")
	if !a.Checkout.Uncommitted || a.Use.State != relevant.NotRun || a.Origin.TurnID != p.badTurn {
		t.Errorf("with other changes in the file: %+v %+v", a.Checkout, a.Use)
	}
	wantText(t, text, "as it is now, with changes that are not committed", "before the changes to this file that are not committed",
		"git revert "+p.b[:8]+"\n    not possible now: Git asks to commit or stash your changes first: billing/retry.go")
	p.git("checkout", "-q", "--", "billing/retry.go")

	// An earlier commit has an earlier line.
	a, text = explained(t, p.root, "billing/retry.go:4", "--rev", p.a)
	if a.Code != "\treturn n" || a.Commit.SHA != p.a || a.Origin.TurnID == p.badTurn || a.Origin.Agent != "claude-code" {
		t.Errorf("at the commit before: %q %+v %+v", a.Code, a.Commit, a.Origin)
	}
	wantText(t, text, "billing/retry.go:4 in commit "+p.a[:8])

	// Ben, who has the repository and nothing else.
	mustRunRoot(t, p.root, "notes", "write")
	clone := filepath.Join(t.TempDir(), "clone")
	p.git("clone", "-q", "--no-local", p.root, clone)
	ben := &rewriteRepo{t: t, root: clone}
	a, text = explained(t, clone, "billing/retry.go:4")
	if a.Origin.Author != report.Unknown || a.Origin.TurnID != "" || a.Commit == nil || a.Commit.SHA != p.b || a.Change == nil || a.Change.By != "commit" || a.Use == nil {
		t.Errorf("without notes: %+v %+v %+v", a.Origin, a.Commit, a.Change)
	}
	wantText(t, text, "Written by   not known\n             this checkout has no Trace history or notes", "add --fetch to get the notes of the repository", "The change of the commit, at billing/retry.go:4")
	a, text = explained(t, clone, "billing/retry.go:4", "--fetch")
	if o := a.Origin; o.Author != report.AI || o.Agent != "claude-code" || o.TurnID != p.badTurn || o.Match != "exact" || o.Intent != "" {
		t.Errorf("with notes: %+v", o)
	}
	if a.Conversation.State != "elsewhere" || a.Conversation.Messages != 0 || len(a.Recovery) != 1 || a.Recovery[0].Kind != "commit" || !slices.Equal(a.Files, []string{}) {
		t.Errorf("with notes: %+v %+v %v", a.Conversation, a.Recovery, a.Files)
	}
	if why := missing(a, "conversation"); !strings.Contains(why, "recorded on another computer") {
		t.Errorf("the conversation is missing because %q", why)
	}
	if why := missing(a, "request"); !strings.Contains(why, "the note does not say what was asked") {
		t.Errorf("the request is missing because %q", why)
	}
	wantText(t, text, "exact: from a Trace note, signed by")
	asked, _ := explained(t, clone, "billing/retry.go:4", "--conversation")
	for name, private := range map[string]string{"the prompt": promptCanary, "the reply": replyCanary, "a secret": secretCanary} {
		if strings.Contains(text+asJSON(t, a)+asJSON(t, asked), private) {
			t.Errorf("a clone shows %s:\n%s", name, text)
		}
	}
	if _, err := os.Stat(filepath.Join(clone, ".trace")); !os.IsNotExist(err) {
		t.Errorf("asking created .trace in the clone: %v", err)
	}
	if status := ben.git("status", "--porcelain"); status != "" {
		t.Errorf("asking changed the clone:\n%s", status)
	}
}

func asJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// Lines whose origin is not a plain "an agent wrote it".
func TestExplainOtherOrigins(t *testing.T) {
	r := newRewriteRepo(t, map[string]string{"old.go": baseGo})
	t.Setenv("TRACE_GRAPH_BIN", filepath.Join(t.TempDir(), "missing"))
	a, text := explained(t, r.root, "old.go:4")
	if a.Origin.Author != report.Unknown || a.Origin.Agent != "" || a.Commit == nil || len(a.Origin.Candidates) != 0 {
		t.Errorf("a line from before the recording: %+v", a.Origin)
	}
	wantText(t, text, "Written by   not known")
	if why := missing(a, "callers and tests"); !strings.Contains(why, "Trace Graph") {
		t.Errorf("without Trace Graph: %q in %+v", why, a.Missing)
	}

	// An agent's line that is not committed yet, with a control character in
	// it, from a turn that changed another file too.
	r.agentTurn("Add a log line\n\nand more text", map[string]string{"old.go": baseGo + "\nvar x = \"\x1b[31mred\"\n", "notes.md": "n\n"})
	a, text = explained(t, r.root, "old.go:7")
	if !a.Checkout.Uncommitted || a.Commit != nil || a.Origin.Agent != "codex" || a.Origin.Intent != "Add a log line" || a.Change == nil || a.Change.By != "turn" || !slices.Equal(a.Files, []string{"notes.md"}) {
		t.Errorf("not committed: %+v %+v %+v %v", a.Checkout, a.Origin, a.Change, a.Files)
	}
	if why := missing(a, "commit"); why != "the line is not committed yet" {
		t.Errorf("the commit is missing because %q", why)
	}
	if strings.ContainsRune(text, '\x1b') {
		t.Errorf("a control character reached the terminal: %q", text)
	}
	wantText(t, text, "Also changed notes.md", "model: the agent did not report it")

	// A person's line, then a rename, then a reformat.
	r.write("old.go", r.read("old.go")+"\nfunc Person() {}\n")
	r.watch("old.go")
	r.git("add", "-A")
	r.git("commit", "-q", "-m", "work")
	r.git("mv", "old.go", "new.go")
	r.git("commit", "-q", "-m", "rename")
	a, text = explained(t, r.root, "new.go:9")
	if a.Origin.Author != report.Human || a.Origin.TurnID != "" || a.Code != "func Person() {}" || len(a.Recovery) != 1 {
		t.Errorf("a person's line: %+v %+v", a.Origin, a.Recovery)
	}
	wantText(t, text, "Written by   a person", "exact: changed outside every recorded agent turn", "written in old.go, renamed since")
	a, _ = explained(t, r.root, "new.go:7")
	if a.Origin.Agent != "codex" || a.Origin.Path != "old.go" || a.Change == nil || a.Change.File != "old.go" || slices.Contains(a.Files, "old.go") {
		t.Errorf("after the rename: %+v %+v %v", a.Origin, a.Change, a.Files)
	}

	// Later work on the same line is in the way of taking a turn back.
	turn := a.Origin.TurnID
	r.agentTurnBy("claude-code", "Say blue", map[string]string{"new.go": strings.Replace(r.read("new.go"), "red", "blue", 1)})
	r.git("commit", "-q", "-am", "blue")
	a, text = explained(t, r.root, "old.go:7", "--rev", "HEAD~2")
	i := slices.IndexFunc(a.Recovery, func(o explain.Option) bool { return o.Kind == "turn" })
	if a.Origin.TurnID != turn || i < 0 || a.Recovery[i].State != "blocked" {
		t.Errorf("with later work: %+v %+v", a.Origin, a.Recovery)
	}
	wantText(t, text, "in commit "+r.git("rev-parse", "--short=8", "HEAD~2"), "not possible now: ")
}

func TestExplainRefuses(t *testing.T) {
	r := newRewriteRepo(t, map[string]string{"a.go": baseGo})
	for _, tc := range []struct{ want, args string }{
		{"accepts 1 arg", ""},
		{"name a line as FILE:LINE", "a.go"},
		{"line is outside the file", "a.go:900"},
		{"unsafe file path", ".git/config:1"},
		{"the address names a commit already; leave out --rev", "https://github.com/a/b/blob/" + r.git("rev-parse", "HEAD") + "/a.go#L1 --rev HEAD"},
		{"which is not a remote of this checkout", "https://github.com/a/b/blob/main/a.go#L1"},
		{`resolving commit "nope"`, "a.go:1 --rev nope"},
		{"--fetch needs a remote", "a.go:1 --fetch"},
	} {
		out, err := runRoot(t, r.root, append([]string{"explain"}, strings.Fields(tc.args)...)...)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("explain %s: %v\n%s", tc.args, err, out)
		}
	}
}

// A part that cannot be read is named with the reason, and nothing is claimed
// in its place.
func TestExplainPartsThatCannotBeRead(t *testing.T) {
	r := newRewriteRepo(t, map[string]string{"a.go": baseGo, "notes.txt": "n\n"})
	graph := func(script string) {
		t.Helper()
		t.Setenv("TRACE_GRAPH_BIN", fakebin.Script(t, t.TempDir(), "trace-graph", script))
	}
	const plan = `{"protocol":1,"changed":[{"file":"a.go","name":"Base","kind":"func","line":3,"language":"go","call_targets":"types","callers":[],"caller_count":0,"tests":[],"test_count":0}],"tests":[],"skipped":[]}`
	// An index that is missing answers only for a commit.
	const noIndex = `case "$*" in *--rev*) echo '` + plan + `';; *) echo 'a.go is not indexed; run trace-graph refresh' >&2; exit 1;; esac`
	const part = "callers and tests"

	graph(noIndex)
	a, text := explained(t, r.root, "a.go:4")
	if a.Use == nil || a.Use.Name != "Base" || len(a.Notes) != 0 || missing(a, part) != "" {
		t.Errorf("without an index: %+v, notes %q, missing %+v", a.Use, a.Notes, a.Missing)
	}
	if missing(a, "checks") != "no check was recorded here; those of a pull request are on its page" {
		t.Errorf("without checks: %+v", a.Missing)
	}
	// The first commit has nothing before it to go back to.
	if len(a.Recovery) != 1 || a.Recovery[0].State != "unchecked" {
		t.Errorf("the first commit: %+v", a.Recovery)
	}
	wantText(t, text, "whether later work is in the way was not checked", "nothing was found that uses it", "no test was found that uses it")
	head := r.git("rev-parse", "--short=8", "HEAD")
	r.write("notes.txt", "changed\n")
	if a, _ = explained(t, r.root, "a.go:4"); a.Use == nil || len(a.Notes) != 1 || !strings.Contains(a.Notes[0], "those of commit "+head) {
		t.Errorf("with a change in another file: %+v, notes %q", a.Use, a.Notes)
	}
	r.write("a.go", baseGo+"\nvar x int\n")
	if a, _ = explained(t, r.root, "a.go:4"); a.Use != nil || !strings.Contains(missing(a, part), "has no index here") {
		t.Errorf("a changed file was read from the commit: %+v, missing %+v", a.Use, a.Missing)
	}
	r.git("checkout", "-q", "--", "a.go", "notes.txt")

	for _, tc := range []struct{ name, script, want string }{
		{"an old version", `echo 'Error: unknown command "tests" for "trace-graph"' >&2; exit 1`, "update it with `trace upgrade`"},
		{"another failure", "exit 3", "Trace Graph failed"},
		{"a file it does not read", `echo '{"protocol":1,"changed":[],"tests":[],"skipped":[{"file":"a.go","reason":"unsupported_language"}]}'`, "does not read this file (unsupported language)"},
		{"a line between declarations", `echo '{"protocol":1,"changed":[],"tests":[],"skipped":[]}'`, "found no code at this line"},
	} {
		graph(tc.script)
		if a, _ = explained(t, r.root, "a.go:4"); a.Use != nil || !strings.Contains(missing(a, part), tc.want) {
			t.Errorf("%s: %+v, missing %+v", tc.name, a.Use, a.Missing)
		}
	}

	// Results that cannot be read do not become "never tested".
	graph(noIndex)
	if _, err := r.e.DB.Exec(`INSERT INTO trails(id,title,kind,base_step,head_step,created_at,goal,status,updated_at) VALUES('t','T','feature',1,1,1,'','open',1);
		INSERT INTO trail_evals(id,trail_id,name,status,exit_code,duration_ms,command,head,step,required,created_at,input_state,results) VALUES('e','t','unit','pass','x',1,'go test','',1,1,1,'clean','')`); err != nil {
		t.Fatal(err)
	}
	a, text = explained(t, r.root, "a.go:4")
	for _, what := range []string{"checks", part} {
		if !strings.Contains(missing(a, what), "reading evals") {
			t.Errorf("%s are missing because %q", what, missing(a, what))
		}
	}
	if a.Use != nil || len(a.Checks) != 0 || strings.Contains(text, "no check was recorded") {
		t.Errorf("unread results became an answer:\n%s", text)
	}
}

func TestExplainAfterGitChangedTheCommit(t *testing.T) {
	r := newRewriteRepo(t, map[string]string{"a.go": baseGo})
	t.Setenv("TRACE_GRAPH_BIN", filepath.Join(t.TempDir(), "missing"))
	r.agentTurn("Add Agent", map[string]string{"a.go": baseGo + "\nfunc Agent() int {\n\treturn 2\n}\n"})
	r.git("commit", "-q", "-am", "agent")
	first := r.git("rev-parse", "HEAD")
	r.git("commit", "-q", "--amend", "-m", "agent, reworded")
	amended := r.git("rev-parse", "HEAD")
	a, text := explained(t, r.root, "a.go:8")
	if a.Origin.Agent != "codex" || a.Origin.Match != "exact" || a.Commit == nil || a.Commit.SHA != amended || a.Commit.First != first || len(a.Commit.Rewrites) != 1 {
		t.Errorf("after an amend: %+v %+v", a.Origin, a.Commit)
	}
	wantText(t, text, "rewritten "+first[:8]+" -> "+amended[:8]+" (amend)")

	// Somebody indents the line.
	turn := a.Origin.TurnID
	r.write("a.go", strings.Replace(r.read("a.go"), "\treturn 2", "\t\treturn  2", 1))
	r.watch("a.go")
	r.git("commit", "-q", "-am", "format")
	a, text = explained(t, r.root, "a.go:8")
	if a.Origin.TurnID != turn || !a.Origin.Reformed || a.Commit.Subject != "format" {
		t.Errorf("after a reformat: %+v %+v", a.Origin, a.Commit)
	}
	wantText(t, text, "only its format changed since")

	// Written under one name and committed under another.
	r.agentTurn("Add y", map[string]string{"b.go": "package app\n\nvar y int\n"})
	if err := os.Rename(filepath.Join(r.root, "b.go"), filepath.Join(r.root, "c.go")); err != nil {
		t.Fatal(err)
	}
	r.watch("b.go", "c.go")
	r.git("add", "-A")
	r.git("commit", "-q", "-m", "y")
	if a, _ = explained(t, r.root, "c.go:3"); a.Origin.Path != "b.go" || a.Change == nil || a.Change.By != "turn" || a.Change.File != "b.go" {
		t.Errorf("renamed before the commit: %+v %+v", a.Origin, a.Change)
	}

	// A merge is taken back against its first parent.
	r.git("checkout", "-q", "-b", "side")
	r.write("a.go", strings.Replace(r.read("a.go"), "return 1", "return 10", 1))
	r.git("commit", "-q", "-am", "side")
	r.git("checkout", "-q", "main")
	a, _ = explained(t, r.root, "a.go:4", "--rev", "side")
	if i := len(a.Recovery) - 1; i < 0 || a.Recovery[i].State != "blocked" || a.Recovery[i].Detail != "the commit is not part of what is checked out here" ||
		len(a.Notes) == 0 || !strings.Contains(a.Notes[0], "is not part of what is checked out here") {
		t.Errorf("a line of another branch: %+v, notes %q", a.Recovery, a.Notes)
	}
	r.write("a.go", strings.Replace(r.read("a.go"), "return 1", "return 11", 1))
	r.git("commit", "-q", "-am", "main")
	r.git("merge", "-q", "-s", "ours", "--no-commit", "side")
	r.write("a.go", strings.Replace(r.read("a.go"), "return 11", "return 12", 1))
	r.git("commit", "-q", "-am", "both")
	merge := r.git("rev-parse", "HEAD")
	a, _ = explained(t, r.root, "a.go:4")
	i := slices.IndexFunc(a.Recovery, func(o explain.Option) bool { return o.Kind == "commit" })
	if a.Commit.SHA != merge || i < 0 || a.Recovery[i].Command != "git revert -m 1 "+merge[:8] || a.Recovery[i].State != "ready" {
		t.Errorf("a line of a merge: %+v %+v", a.Commit, a.Recovery)
	}
}

// A long conversation is cut, and says where the rest is.
func TestExplainLongConversation(t *testing.T) {
	r := newRewriteRepo(t, map[string]string{"a.go": baseGo})
	t.Setenv("TRACE_GRAPH_BIN", filepath.Join(t.TempDir(), "missing"))
	r.agentTurn("Add x", map[string]string{"a.go": baseGo + "\nvar x int\n"})
	for i := range explain.MaxMessages + 5 {
		if _, err := r.e.DB.Exec("INSERT INTO messages(id,session_id,turn_id,role,content,at) SELECT ?,session_id,id,'assistant',?,? FROM turns WHERE id=?",
			fmt.Sprint("long", i), strings.Repeat("ü", 5000), i+10, r.lastTurn()); err != nil {
			t.Fatal(err)
		}
	}
	a, text := explained(t, r.root, "a.go:7", "--conversation")
	c := a.Conversation
	if len(c.Items) != explain.MaxMessages || c.Messages < explain.MaxMessages+5 {
		t.Fatalf("%d of %d messages", len(c.Items), c.Messages)
	}
	if n := utf8.RuneCountInString(c.Items[len(c.Items)-1].Text); n < 4000 || n > 4001 {
		t.Errorf("a message has %d characters", n)
	}
	wantText(t, text, fmt.Sprintf("and %d more messages: trace messages --step %d", c.Messages-explain.MaxMessages, a.Origin.Step))
}

// The records of other tools count only when they are asked for.
func TestExplainWithRecordsOfOtherTools(t *testing.T) {
	r := newRewriteRepo(t, map[string]string{"a.go": baseGo})
	t.Setenv("TRACE_GRAPH_BIN", filepath.Join(t.TempDir(), "missing"))
	attachFixtureNote(r, r.git("rev-parse", "HEAD"), "a.go", "  s_c9883b05a2487d::t_9f8e7d6c5b4a32 4")
	mustRunRoot(t, r.root, "import", "--from=git-ai")
	if a, _ := explained(t, r.root, "a.go:4"); a.Origin.Author != report.Unknown || a.Origin.Agent != "" {
		t.Errorf("an imported note counts without being asked for: %+v", a.Origin)
	}
	a, text := explained(t, r.root, "a.go:4", "--with-imported")
	if o := a.Origin; o.Author != report.AI || o.Agent != "cursor" || o.Evidence != "imported" || o.TurnID != "" || o.Signer != "" {
		t.Errorf("with the imported note: %+v", o)
	}
	wantText(t, text, "Written by   cursor", "from a Git AI note", "request: the Git AI note does not say what was asked")
}
