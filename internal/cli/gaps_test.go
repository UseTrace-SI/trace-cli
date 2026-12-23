//go:build !windows

package cli

import (
	"context"
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/UseTrace-SI/trace-cli/internal/explain"
	tracemcp "github.com/UseTrace-SI/trace-cli/internal/mcp"
	"github.com/UseTrace-SI/trace-cli/internal/report"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// What a recording is missing, and how sure it is of the rest, is said
// wherever somebody looks.
func TestWhatIsNotKnownIsSaid(t *testing.T) {
	isolateWorld(t)
	w := newWorld(t, 7)
	codex := w.session("codex")
	codex.hooks, codex.logged, codex.codex.Path = true, false, ""
	codex.lose["UserPromptSubmit"] = true
	codex.ask("").prompt = ""
	codex.edit("tool.go")
	codex.done("")

	claude := w.session("claude-code")
	claude.ask("Rework the cache")
	claude.generate("command.go")
	w.pass(30 * time.Second)
	w.person("unreported.go", claude.during())
	claude.run("log", func() {
		w.put("big.txt", []*fileLine{{text: strings.Repeat("x", maxWorldFile), from: &origin{}}})
	})
	claude.done("")

	other := w.session("claude-code")
	claude.ask("Rename it")
	other.ask("Delete it")
	claude.edit("contested.go").want = "unknown uncertain contested ?Delete it ?Rename it"
	other.atOnce = true
	other.editing([]string{"contested.go"}, func() {
		w.put("contested.go", w.lines(2, &origin{"unknown uncertain contested ?Delete it ?Rename it"}))
	})
	claude.done("")
	other.atOnce = false
	other.done("")

	w.pass(time.Minute)
	w.down()
	w.person("unwatched.go", w.unwatched())
	w.up()
	w.person("person.go", w.nobody())
	w.pass(time.Minute)
	delete(w.files, "big.txt")
	w.checkLines()
	w.checkTurns()

	const gaps = "1 turn without a prompt; 1 file changed while Trace was not running; 1 file changed during a turn without a matching tool call; " +
		"1 file changed by either of two sessions; 1 file too large or not readable"
	says := func(want string, args ...string) {
		t.Helper()
		if out, err := runRoot(t, w.root, args...); (err != nil && args[0] != "doctor") || !strings.Contains(out, want) {
			t.Errorf("trace %s does not say %q (%v):\n%s", strings.Join(args, " "), want, err, out)
		}
	}
	says("Not recorded in the last 7 days: "+gaps, "status")
	says(gaps, "doctor")
	says("codex\t1 files\t(prompt not recorded)", "log")
	says("Changed, but not recorded: big.txt (larger than TRACE_MAX_FILE_BYTES)", "show", "2")
	says("not known to be by this turn: unreported.go\n", "show", "2")
	says(`"files_not_credited":["unreported.go"]`, "show", "2", "--json")
	says("Step 1: codex — (prompt not recorded)", "why", "tool.go:1")

	// Before the commit, and after it by the commit's record.
	lines := map[string][]string{
		"tool.go:1":       {`"confidence":"exact","evidence":"tool"`},
		"command.go:1":    {`"confidence":"inferred","evidence":"command"`, "changed while a command of this turn was running"},
		"unreported.go:1": {`"agent":"unknown"`, `"confidence":"uncertain","evidence":"unreported"`, "no tool call it reported accounts for the change", "possibly: claude-code step 2"},
		"contested.go:1":  {`"agent":"unknown"`, `"confidence":"uncertain","evidence":"contested"`, "possibly: claude-code step 3", "possibly: claude-code step 4"},
		"unwatched.go:1":  {`"agent":"unknown"`, `"confidence":"uncertain","evidence":"unwatched"`, "changed while Trace was not running"},
		"person.go:1":     {`"agent":"human"`, `"confidence":"exact","evidence":"outside"`, "changed outside every recorded agent turn"},
	}
	check := func() {
		t.Helper()
		for line, wants := range lines {
			for _, want := range wants {
				args := []string{"why", line}
				if strings.HasPrefix(want, `"`) {
					args = append(args, "--json")
				}
				says(want, args...)
			}
		}
	}
	check()
	w.git("rm", "-q", "--cached", "--ignore-unmatch", "big.txt")
	w.git("add", "--", "tool.go", "command.go", "unreported.go", "contested.go", "unwatched.go", "person.go")
	w.git("commit", "-q", "-m", "all of it")
	w.drain()
	check()

	// An agent that asks over MCP is told the same.
	result := struct {
		Agent, Confidence, Evidence string
		Candidates                  []struct{ Agent string }
	}{}
	w.ask("why_line", map[string]any{"path": "contested.go", "line": 1}, &result)
	if result.Agent != "unknown" || result.Confidence != "uncertain" || result.Evidence != "contested" || len(result.Candidates) != 2 {
		t.Errorf("why_line: %+v", result)
	}
	var turn struct {
		NotCredited []string `json:"files_not_credited"`
	}
	if w.ask("get_turn", map[string]any{"step": 2}, &turn); !slices.Equal(turn.NotCredited, []string{"unreported.go"}) {
		t.Errorf("get_turn: %+v", turn)
	}

	// So is a reviewer, here and in a clone that has only the commit's note.
	authors := func(root string) map[string]verifyLineRange {
		t.Helper()
		out, err := runRoot(t, root, "verify", "--rev", "HEAD~1..HEAD", "--json")
		var report verifyReport
		if jsonErr := json.Unmarshal([]byte(out), &report); jsonErr != nil {
			t.Fatalf("verify: %v %v\n%s", err, jsonErr, out)
		}
		byFile := map[string]verifyLineRange{}
		for _, a := range report.Authorship {
			byFile[a.Path] = a
		}
		return byFile
	}
	compare := func(where string, got map[string]verifyLineRange, want map[string]string) {
		t.Helper()
		for file, want := range want {
			a := got[file]
			if said := strings.Join([]string{a.who(), a.proof()}, ": "); said != want {
				t.Errorf("%s, %s:\ngot  %s\nwant %s", where, file, said, want)
			}
		}
	}
	compare("here", authors(w.root), map[string]string{
		"tool.go":       "codex (openai/gpt-5.2-codex): recorded here",
		"command.go":    "claude-code (anthropic/claude-sonnet-4-5): recorded here, inferred: changed while a command of this turn was running",
		"unreported.go": "unknown: changed while an agent turn was running, but no tool call it reported accounts for the change",
		"contested.go":  "unknown: more than one agent session was editing this file at that moment",
		"unwatched.go":  "unknown: changed while Trace was not running",
		"person.go":     "human: recorded here",
	})
	// Whoever asks about one line gets the author of the report, for the same
	// reason.
	same := func(where, root string) {
		t.Helper()
		for file, want := range authors(root) {
			a, text := explained(t, root, file+":1")
			got := a.Origin.Who
			if want.Evidence == "untrusted-note" && got.Evidence == "signed-note" {
				got.Evidence = want.Evidence // this computer trusts its own key, a report only those of the base
			}
			if got != want.Who {
				t.Errorf("%s, %s: trace explain says %+v, trace verify %+v", where, file, got, want.Who)
			}
			if a.Origin.Author == report.Unknown && (!strings.Contains(text, "Written by   not known") || missing(a, "author") == "") {
				t.Errorf("%s, %s: it is not said that the author is unknown:\n%s", where, file, text)
			}
			if root != w.root {
				continue
			}
			var asked explain.Answer
			if w.ask("explain_line", map[string]any{"path": file, "line": 1}, &asked); asked.Origin.Who != want.Who || asked.Checkout.Folder != "" {
				t.Errorf("%s: explain_line says %+v in %q", file, asked.Origin.Who, asked.Checkout.Folder)
			}
			if w.ask("explain_line", map[string]any{"path": file, "line": 1, "rev": "main"}, &asked); asked.Origin.Who != want.Who || asked.Checkout.Revision == "" {
				t.Errorf("%s: explain_line says %+v for main, at %q", file, asked.Origin.Who, asked.Checkout.Revision)
			}
			if file == "contested.go" && (len(asked.Origin.Candidates) != 2 || strings.Count(text, "it could be claude-code step 3, trace://turn/")+strings.Count(text, "or claude-code step 4, trace://turn/") != 2) {
				t.Errorf("the two sessions that could have written the line are not both named:\n%s", text)
			}
		}
	}
	same("here", w.root)
	mustRunRoot(t, w.root, "notes", "write")
	clone := filepath.Join(t.TempDir(), "clone")
	w.git("clone", "-q", "--no-local", w.root, clone)
	w.git("-C", clone, "fetch", "-q", "origin", "refs/notes/trace:refs/notes/trace")
	compare("in a clone", authors(clone), map[string]string{
		"tool.go":       "codex (openai/gpt-5.2-codex): note signed by an untrusted key",
		"command.go":    "claude-code (anthropic/claude-sonnet-4-5): note signed by an untrusted key, inferred: changed while a command of this turn was running",
		"unreported.go": "unknown: no record",
		"contested.go":  "unknown: no record",
		"unwatched.go":  "unknown: no record",
	})
	same("in a clone", clone)
}

// ask calls a tool of the MCP server.
func (w *world) ask(tool string, args map[string]any, result any) {
	w.t.Helper()
	ctx := context.Background()
	here, there := mcp.NewInMemoryTransports()
	server, err := tracemcp.New(w.e).Connect(ctx, there, nil)
	w.must(err)
	defer server.Close()
	client, err := mcp.NewClient(&mcp.Implementation{Name: "test"}, nil).Connect(ctx, here, nil)
	w.must(err)
	defer client.Close()
	reply, err := client.CallTool(ctx, &mcp.CallToolParams{Name: tool, Arguments: args})
	w.must(err)
	b, err := json.Marshal(reply.StructuredContent)
	w.must(err)
	if err := json.Unmarshal(b, result); err != nil || reply.IsError {
		w.t.Fatalf("%s: %v %s", tool, err, b)
	}
}
