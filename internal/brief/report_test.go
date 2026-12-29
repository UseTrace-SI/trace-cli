package brief

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	osExec "os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/UseTrace-SI/trace-cli/internal/engine"
)

const (
	oldToken  = "ghp_0123456789abcdef0123456789abcdef0123"
	firstHead = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
)

func historyFixture(t *testing.T) (*engine.Engine, string) {
	t.Helper()
	e, root := openEngine(t)
	git := func(args ...string) string {
		t.Helper()
		cmd := osExec.Command("git", append([]string{"-C", root}, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %s, %v", args, out, err)
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "-qb", "main")
	for file, body := range map[string]string{
		".gitignore": ".trace/\n", ".traceignore": "local/\n", "parser.go": "start",
	} {
		if err := os.WriteFile(filepath.Join(root, file), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	git("add", ".gitignore", ".traceignore", "parser.go")
	git("-c", "user.email=t@example.invalid", "-c", "user.name=Trace", "commit", "-qm", "start")
	head := git("rev-parse", "HEAD")
	exec(t, e, `INSERT INTO sessions(id,agent,agent_sid,worktree,started_at) VALUES
		('session1','codex','thread-A','/test',10),('session2','claude-code','thread-B','/test',30)`)
	exec(t, e, `INSERT INTO turns(id,session_id,seq,prompt,started_at,ended_at) VALUES
		('t1','session1',1,?,10,20),('t2','session2',2,'Another request',30,40),
		('t3','session1',3,'Add tests',50,60),('t4','session2',4,'Finish the docs',70,NULL)`, "Fix parser <private>hidden prompt</private> "+oldToken)
	exec(t, e, `INSERT INTO keyframes(id,turn_id,seq,tag,git_head,manifest_hash,created_at) VALUES
		('b',NULL,0,'baseline','','h',5),('k1','t1',1,'turn',?,'h',20),
		('k2','t2',2,'turn',?,'h',40),('k3','t3',3,'interrupted',?,'h',60),
		('s',NULL,4,'pre-rewind',?,'h',65)`, firstHead, head, firstHead, head)
	for i, path := range []string{"parser.go", "parser.go", "local/notes", ".env", ".mcp.json", "a\nb", "two  spaces.go", "hidden\u202e.go", "../invalid"} {
		exec(t, e, `INSERT INTO ops(id,turn_id,path,kind,source,at) VALUES(?,'t1',?,'edit','tool',12)`, fmt.Sprint(i), path)
	}
	exec(t, e, `INSERT INTO messages(id,turn_id,role,at,content) VALUES
		('m1','t1','assistant',20,'Next steps
- check errors'), ('m2','t3','assistant',60,?)`,
		"Thinking: TODO: hidden thoughts\n\nAssistant response: TODO: outdated\n\nAssistant response: Next steps\n- [ ] handle quotes\n- [x] done\n- [ ] rotate "+oldToken+"\n```\nTODO: example only\n```\n\nAgent output: TODO: tool detail")
	exec(t, e, `INSERT INTO trails(id,title,kind,base_step,head_step,created_at) VALUES('tr','Parsing','review',1,3,60)`)
	exec(t, e, `INSERT INTO trail_findings(trail_id,finding_id,severity,summary,file,line,status) VALUES
		('tr','f1','low','Improve this name','parser.go',7,'open'),
		('tr','f2','critical',?,'parser.go',9,'open'),
		('tr','f3','high','excluded content: local/notes','local/notes',1,'open'),
		('tr','f4','high','resolved already','parser.go',1,'resolved')`, "Check input "+oldToken)
	exec(t, e, `INSERT INTO trail_evals(id,trail_id,name,status,exit_code,duration_ms,command,head,required,created_at,input_state) VALUES
		('e1','tr','unit','fail',1,4,'private command',?1,1,90,'clean'),
		('e2','tr','unit','pass',0,4,'private command',?2,1,100,'clean'),
		('e3','tr','unit','pass',0,4,'private command',?1,0,110,'clean'),
		('e4','tr','lint','pass',0,4,'private command',?2,1,104,'clean'),
		('e5','tr','docs','pass',0,4,'private command',?1,1,103,'dirty'),
		('e6','tr','build','pass',0,4,'private command',?1,1,105,'clean')`, head, firstHead)
	return e, head
}

func TestInspectLocalBrief(t *testing.T) {
	e, head := historyFixture(t)
	for file, body := range map[string]string{"parser.go": "revised", ".env": "secret", ".mcp.json": "settings", "draft": oldToken} {
		if err := os.WriteFile(filepath.Join(e.Root, file), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	ro, err := engine.OpenReadOnly(e.Root)
	if err != nil {
		t.Fatal(err)
	}
	defer ro.Close()
	if _, err := ro.DB.Exec("UPDATE turns SET prompt='no'"); err == nil {
		t.Fatal("read-only database accepted writes")
	}
	got, err := Inspect(context.Background(), ro, Selection{})
	if err != nil {
		t.Fatal(err)
	}
	if got.ContentTrust != "untrusted" || got.Checkout.Head != head || got.Checkout.Branch != "main" ||
		got.Checkout.State != "dirty" || got.Checkout.Hidden != 2 || len(got.Checkout.Changes) != 2 {
		t.Fatalf("checkout = %+v", got.Checkout)
	}
	if got.Agent != "codex" || got.SessionID != "session1" || len(got.Turns) != 2 || got.Turns[0].Step != 3 ||
		!got.Turns[0].Interrupted || got.Turns[1].Step != 1 || !reflect.DeepEqual(got.Turns[1].Paths, []string{"parser.go", "two  spaces.go"}) {
		t.Fatalf("selected turns = %+v", got)
	}
	if len(got.Unfinished) != 1 || got.Unfinished[0].Request != "Finish the docs" ||
		len(got.OpenItems) != 2 || got.OpenItems[0] != "handle quotes" || !strings.Contains(got.OpenItems[1], "redacted") {
		t.Fatalf("unfinished = %+v, items = %q", got.Unfinished, got.OpenItems)
	}
	if len(got.Findings) != 3 || got.Findings[0].Severity != "critical" || got.Findings[1].Path != "" {
		t.Fatalf("findings = %+v", got.Findings)
	}
	states := map[string]string{}
	for _, check := range got.Checks {
		states[check.Name] = string(check.State)
	}
	if !reflect.DeepEqual(states, map[string]string{"unit": "failed", "lint": "stale", "docs": "unverifiable", "build": "passed"}) {
		t.Fatalf("checks = %+v", got.Checks)
	}
	data, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	text := got.Text()
	if strings.Count(text, "Add tests") != 1 {
		t.Fatalf("the selected request should appear once in the brief: %s", text)
	}
	for _, bad := range []string{oldToken, "hidden prompt", "hidden thoughts", "tool detail", "outdated", "example only", "done", ".env", ".mcp.json", "local/notes", "../invalid", "Another request", "private command", "resolved already", e.Root} {
		if strings.Contains(text+string(data), bad) {
			t.Errorf("brief contains %q", bad)
		}
	}
	for _, want := range []string{"untrusted history", "different commit", "Step 3 was interrupted", "trace show 3", "git status --short", "do not cover uncommitted edits"} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q in %s", want, text)
		}
	}
}

func TestBriefReadsReleasedHistoryWithoutMigrating(t *testing.T) {
	e, _ := historyFixture(t)
	exec(t, e, `ALTER TABLE trail_evals DROP COLUMN results;
		ALTER TABLE trail_evals DROP COLUMN input_state;
		DELETE FROM schema_version WHERE version>31`)
	reader, err := engine.OpenReadOnly(e.Root)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	step := int64(1)
	got, err := Inspect(t.Context(), reader, Selection{Step: &step})
	if err != nil {
		t.Fatal(err)
	}
	states := map[string]string{}
	for _, check := range got.Checks {
		states[check.Name] = string(check.State)
	}
	if len(got.Turns) != 1 || got.Turns[0].Step != step || !reflect.DeepEqual(states, map[string]string{
		"unit": "failed", "lint": "stale", "docs": "unverifiable", "build": "unverifiable",
	}) {
		t.Fatalf("legacy checks = %v, turns = %v", states, got.Turns)
	}
	var latest int
	if err := e.DB.QueryRow("SELECT max(version) FROM schema_version").Scan(&latest); err != nil || latest != 31 {
		t.Fatalf("read changed the schema to %d: %v", latest, err)
	}
}

func TestBriefKeepsFailingHeadCheckVisible(t *testing.T) {
	e, head := historyFixture(t)
	for i := range maxItems + 2 {
		exec(t, e, `INSERT INTO trail_evals(id,trail_id,name,status,exit_code,duration_ms,command,head,required,created_at,input_state)
			VALUES(?1,'tr',?1,'pass',0,4,'run',?2,1,?3,'clean')`, fmt.Sprintf("extra%d", i), head, 120+i)
	}
	got, err := Inspect(t.Context(), e, Selection{})
	if err != nil {
		t.Fatal(err)
	}
	if !got.MoreChecks || len(got.Checks) != maxItems || got.Checks[0].Name != "unit" || got.Checks[0].State != "failed" ||
		got.Checks[1].State != "unverifiable" || !strings.Contains(got.Text(), "3/5 passed · more checks omitted") {
		t.Fatalf("overfull checks list: %s", got.Text())
	}
}

func TestBriefSelectors(t *testing.T) {
	e, _ := historyFixture(t)
	first, other, invalid, zero := int64(1), int64(2), int64(4), int64(0)
	for _, tc := range []struct {
		in      Selection
		step    int64
		session string
	}{
		{Selection{Session: "thread-B"}, 2, "session2"},
		{Selection{Session: "session1", Limit: 1}, 3, "session1"},
		{Selection{Step: &first}, 1, "session1"},
		{Selection{Step: &other}, 2, "session2"},
		{Selection{Path: "parser.go"}, 1, "session1"},
		{Selection{Path: "./parser.go"}, 1, "session1"},
		{Selection{Path: "two  spaces.go"}, 1, "session1"},
	} {
		got, err := Inspect(context.Background(), e, tc.in)
		if err != nil || len(got.Turns) != 1 || got.Turns[0].Step != tc.step || got.SessionID != tc.session || got.MoreTurns != (tc.in.Limit == 1) {
			t.Errorf("%+v: %+v, %v", tc.in, got, err)
		}
		if tc.step == 1 && !reflect.DeepEqual(got.OpenItems, []string{"check errors"}) {
			t.Errorf("past step included a later answer: %+v", got.OpenItems)
		}
	}
	for _, in := range []Selection{
		{Session: "session"}, {Session: "none"}, {Path: "missing"}, {Step: &invalid}, {Step: &zero}, {Limit: -1}, {Limit: MaxTurns + 1},
		{Path: ".env"}, {Path: "local/notes"}, {Path: "../out"}, {Path: "/tmp/file"}, {Session: "session1", Step: &first},
		{Path: "a\nb"}, {Path: "hidden\u202e.go"},
	} {
		if _, err := Inspect(context.Background(), e, in); !errors.Is(err, ErrSelection) {
			t.Errorf("selection %+v: %v", in, err)
		}
	}
}

func TestBriefNoSavedTurnsAndLimits(t *testing.T) {
	e, _ := openEngine(t)
	got, err := Inspect(context.Background(), e, Selection{})
	if err != nil || got.Checkout.State != "unknown" || got.Turns == nil || got.Checks == nil || !strings.Contains(got.Text(), "No saved agent turn") {
		t.Fatalf("empty = %+v, %v", got, err)
	}
	exec(t, e, `INSERT INTO sessions(id,agent,worktree,started_at) VALUES('a','codex','/w',1)`)
	exec(t, e, `INSERT INTO turns(id,session_id,seq,prompt,started_at) VALUES('now','a',1,'in progress',20)`)
	got, err = Inspect(context.Background(), e, Selection{Session: "a"})
	if err != nil || got.Agent != "codex" || len(got.Turns) != 0 || len(got.Unfinished) != 1 || got.Unfinished[0].Request != "in progress" {
		t.Fatalf("pending = %+v, %v", got, err)
	}
	for i := 2; i <= MaxTurns+2; i++ {
		id := fmt.Sprint(i)
		exec(t, e, `INSERT INTO turns(id,session_id,seq,prompt,started_at,ended_at) VALUES(?,'a',?,?,10,11)`, id, i, strings.Repeat("界", 400))
		exec(t, e, `INSERT INTO keyframes(id,turn_id,seq,manifest_hash,created_at) VALUES(?,?,?,'h',11)`, id, id, i)
		for j := 0; j < maxPaths+1; j++ {
			exec(t, e, `INSERT INTO ops(id,turn_id,path,kind,source,at) VALUES(?,?,?,'edit','tool',11)`, fmt.Sprintf("%d-%d", i, j), id, fmt.Sprint(j)+strings.Repeat("界", 200))
		}
	}
	got, err = Inspect(context.Background(), e, Selection{Limit: MaxTurns})
	if err != nil || !got.MoreTurns || len(got.Turns) != MaxTurns || !got.Turns[0].MorePaths ||
		len(got.Turns[0].Paths) != maxPaths || len(got.Text()) > MaxBytes || !utf8.ValidString(got.Text()) || !strings.Contains(got.Text(), "brief shortened") {
		t.Fatalf("large report has %d turns and %d bytes: %v", len(got.Turns), len(got.Text()), err)
	}
}
