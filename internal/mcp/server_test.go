package mcpserver

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/UseTrace-SI/trace-cli/internal/brief"
	"github.com/UseTrace-SI/trace-cli/internal/engine"
	"github.com/UseTrace-SI/trace-cli/internal/event"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestReadOnlyTools(t *testing.T) {
	root := t.TempDir()
	if out, err := exec.Command("git", "-C", root, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("git init: %s: %v", out, err)
	}
	e, err := engine.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	if err := e.Baseline(); err != nil {
		t.Fatal(err)
	}
	ev := event.Event{Agent: "codex", AgentSessionID: "fixture", Worktree: root, At: time.Now().UnixMilli()}
	ev.Kind = event.SessionStart
	if err := e.Process(ev); err != nil {
		t.Fatal(err)
	}
	ev.Kind = event.TurnStart
	ev.Prompt = "implement API_TOKEN=abcdefghijklmnopqrstuvwxyz012345"
	if err := e.Process(ev); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(root, "main.go")
	if err := os.WriteFile(p, []byte("package main\n"), 0600); err != nil {
		t.Fatal(err)
	}
	ev.Kind = event.ToolEdit
	ev.Paths = []string{p}
	if err := e.Process(ev); err != nil {
		t.Fatal(err)
	}
	ev.Kind = event.TurnEnd
	if err := e.Process(ev); err != nil {
		t.Fatal(err)
	}
	if _, err := e.DB.Exec("INSERT INTO trails(id,title,kind,base_step,head_step,created_at,goal,status,updated_at) VALUES('trail1','Rate limit','feature',1,1,1,'Protect the public API','open',1)"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.DB.Exec("INSERT INTO trail_findings(trail_id,finding_id,severity,summary,file,line,status) VALUES('trail1','f1','high','Hard-coded key','main.go',1,'open'),('trail1','f2','low','Odd name','main.go',1,'resolved')"); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	// Serve from a genuinely read-only connection while the recorder stays
	// open. Later calls must still observe newly recorded messages.
	reader, err := engine.OpenReadOnly(root)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	serverTransport, clientTransport := mcp.NewInMemoryTransports()
	serverSession, err := New(reader).Connect(ctx, serverTransport, nil)
	if err != nil {
		t.Fatal(err)
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0"}, nil)
	clientSession, err := client.Connect(ctx, clientTransport, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer clientSession.Close()
	defer serverSession.Close()
	for _, tc := range []struct {
		name string
		args map[string]any
	}{
		{"list_checkpoints", map[string]any{"limit": 5}},
		{"get_turn", map[string]any{"step": 1}},
		{"get_brief", map[string]any{"step": 1}},
		{"get_brief", map[string]any{"session": "fixture"}},
		{"get_brief", map[string]any{"path": "main.go"}},
		{"get_context", map[string]any{"path": "main.go"}},
		{"why_line", map[string]any{"path": "main.go", "line": 1}},
		{"explain_line", map[string]any{"path": "main.go", "line": 1}},
		{"search_history", map[string]any{"query": "implement"}},
		{"search", map[string]any{"query": "implement"}},
		{"get_ai_attribution", map[string]any{}},
		{"export_pr_markdown", map[string]any{}},
		{"trail_list", map[string]any{}},
		{"trail_show", map[string]any{"id": "trail1"}},
		{"trail_findings", map[string]any{"id": "trail1"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result, err := clientSession.CallTool(ctx, &mcp.CallToolParams{Name: tc.name, Arguments: tc.args})
			if err != nil {
				t.Fatal(err)
			}
			if result.IsError {
				t.Fatalf("tool error: %v", result)
			}
			b, err := json.Marshal(result)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(b), "abcdefghijklmnopqrstuvwxyz012345") {
				t.Fatal("secret leaked")
			}
			if tc.name == "get_brief" && (!strings.Contains(string(b), `"step":1`) || !strings.Contains(string(b), `"agent":"codex"`) || !strings.Contains(string(b), `"content_trust":"untrusted"`)) {
				t.Fatalf("missing brief data: %s", b)
			}
			if tc.name == "get_brief" {
				var data struct {
					Report brief.Report `json:"structuredContent"`
				}
				if err := json.Unmarshal(b, &data); err != nil || len(result.Content) != 1 {
					t.Fatalf("expected a brief and one text fallback: %v", err)
				}
				if text, ok := result.Content[0].(*mcp.TextContent); !ok || text.Text != data.Report.Text() {
					t.Fatal("MCP text did not match the terminal brief")
				}
			}
		})
	}
	if _, err := e.DB.Exec("INSERT INTO messages(id,session_id,turn_id,role,content,at) SELECT 'extra',s.id,t.id,'assistant','unique discovery signal',2 FROM sessions s JOIN turns t ON t.session_id=s.id LIMIT 1"); err != nil {
		t.Fatal(err)
	}
	result, err := clientSession.CallTool(ctx, &mcp.CallToolParams{Name: "search_history", Arguments: map[string]any{
		"query": "discovery", "scope": "messages", "edited_path": "main.go",
	}})
	if err != nil || result.IsError {
		t.Fatalf("message search failed: %v, %v", err, result)
	}
	b, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `"step":1`) {
		t.Fatalf("message search did not find edited turn: %s", b)
	}
	attrRes, err := clientSession.CallTool(ctx, &mcp.CallToolParams{Name: "get_ai_attribution", Arguments: map[string]any{}})
	if err != nil || attrRes.IsError {
		t.Fatalf("get_ai_attribution failed: %v %v", err, attrRes)
	}
	attrJSON, _ := json.Marshal(attrRes)
	if !strings.Contains(string(attrJSON), `"codex"`) || !strings.Contains(string(attrJSON), `"ai_percent":100`) {
		t.Fatalf("unexpected attribution output: %s", attrJSON)
	}
	prRes, err := clientSession.CallTool(ctx, &mcp.CallToolParams{Name: "export_pr_markdown", Arguments: map[string]any{}})
	if err != nil || prRes.IsError {
		t.Fatalf("export_pr_markdown failed: %v %v", err, prRes)
	}
	prJSON, _ := json.Marshal(prRes)
	if !strings.Contains(string(prJSON), "Trace PR Summary") || !strings.Contains(string(prJSON), "main.go") || strings.Contains(string(prJSON), "abcdefghijklmnopqrstuvwxyz012345") {
		t.Fatalf("unexpected PR markdown output: %s", prJSON)
	}
	trailRes, err := clientSession.CallTool(ctx, &mcp.CallToolParams{Name: "trail_show", Arguments: map[string]any{"id": "trail1"}})
	if err != nil || trailRes.IsError {
		t.Fatalf("trail_show failed: %v %v", err, trailRes)
	}
	trailJSON, _ := json.Marshal(trailRes)
	for _, want := range []string{"Rate limit", "Protect the public API", `"step":1`, "Hard-coded key"} {
		if !strings.Contains(string(trailJSON), want) {
			t.Fatalf("trail_show lacks %q: %s", want, trailJSON)
		}
	}
	if strings.Contains(string(trailJSON), "Odd name") {
		t.Fatalf("trail_show must list only open findings: %s", trailJSON)
	}
	resolvedRes, err := clientSession.CallTool(ctx, &mcp.CallToolParams{Name: "trail_findings", Arguments: map[string]any{"id": "trail1", "status": "resolved"}})
	if err != nil || resolvedRes.IsError {
		t.Fatalf("trail_findings failed: %v %v", err, resolvedRes)
	}
	resolvedJSON, _ := json.Marshal(resolvedRes)
	if !strings.Contains(string(resolvedJSON), "Odd name") || strings.Contains(string(resolvedJSON), "Hard-coded key") {
		t.Fatalf("trail_findings filter: %s", resolvedJSON)
	}
	emptyRes, err := clientSession.CallTool(ctx, &mcp.CallToolParams{Name: "trail_list", Arguments: map[string]any{"status": "done"}})
	if err != nil || emptyRes.IsError {
		t.Fatalf("trail_list failed: %v %v", err, emptyRes)
	}
	emptyJSON, _ := json.Marshal(emptyRes)
	if !strings.Contains(string(emptyJSON), `"trails":[]`) {
		t.Fatalf("trail_list status filter: %s", emptyJSON)
	}
	if missing, err := clientSession.CallTool(ctx, &mcp.CallToolParams{Name: "trail_findings", Arguments: map[string]any{"id": "missing"}}); err != nil || !missing.IsError {
		t.Fatalf("trail_findings accepted a missing trail: %v %v", err, missing)
	}
	// Companion gateway tools degrade gracefully with missing_index when companion DBs aren't initialized.
	for _, tc := range []struct {
		name string
		args map[string]any
	}{
		{"brain_check_stale", map[string]any{}},
		{"brain_export_markdown", map[string]any{}},
		{"graph_report", map[string]any{}},
		{"graph_impact", map[string]any{"symbol": "Main"}},
	} {
		res, err := clientSession.CallTool(ctx, &mcp.CallToolParams{Name: tc.name, Arguments: tc.args})
		if err != nil || res.IsError {
			t.Fatalf("%s failed: %v %v", tc.name, err, res)
		}
		raw, _ := json.Marshal(res)
		if !strings.Contains(string(raw), `"missing_index"`) {
			t.Fatalf("%s expected missing_index without companion DB, got: %s", tc.name, raw)
		}
	}
}

func TestWhyLineGroupsOneEditAcrossOperationRows(t *testing.T) {
	root := t.TempDir()
	if out, err := exec.Command("git", "-C", root, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("git init: %s: %v", out, err)
	}
	e, err := engine.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	var hashes []string
	for _, text := range []string{"a\nB\n", "A\nB\n", "X\nA\nB\n"} {
		hash, err := e.Blobs.PutBytes([]byte(text))
		if err != nil {
			t.Fatal(err)
		}
		hashes = append(hashes, string(hash))
	}
	for _, op := range []struct {
		id, before, after string
		at                int
	}{
		{"prior", hashes[0], hashes[1], 1},
		{"later-1", hashes[1], hashes[2], 2},
		{"later-2", hashes[1], hashes[2], 2},
	} {
		if _, err := e.DB.Exec("INSERT INTO ops(id,path,kind,before_hash,after_hash,source,at) VALUES(?,?,?,?,?,?,?)",
			op.id, "file.txt", "modify", op.before, op.after, "watcher", op.at); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "file.txt"), []byte("X\nA\nB\n"), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	serverTransport, clientTransport := mcp.NewInMemoryTransports()
	serverSession, err := New(e).Connect(ctx, serverTransport, nil)
	if err != nil {
		t.Fatal(err)
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0"}, nil)
	clientSession, err := client.Connect(ctx, clientTransport, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer clientSession.Close()
	defer serverSession.Close()
	result, err := clientSession.CallTool(ctx, &mcp.CallToolParams{Name: "why_line", Arguments: map[string]any{"path": "file.txt", "line": 3}})
	if err != nil || result.IsError {
		t.Fatalf("why_line failed: %v, %v", err, result)
	}
	b, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), "present at baseline") {
		t.Fatalf("unchanged line blamed on an edit: %s", b)
	}
	large := []byte(strings.Repeat("line\n", 210000))
	largeHash, err := e.Blobs.PutBytes(large)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "file.txt"), large, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := e.DB.Exec("INSERT INTO ops(id,path,kind,before_hash,after_hash,source,at) VALUES(?,?,?,?,?,?,?)",
		"large-blob", "file.txt", "modify", hashes[2], largeHash, "watcher", 3); err != nil {
		t.Fatal(err)
	}
	result, err = clientSession.CallTool(ctx, &mcp.CallToolParams{Name: "why_line", Arguments: map[string]any{"path": "file.txt", "line": 3}})
	if err != nil || result.IsError {
		t.Fatalf("why_line with large blob failed: %v, %v", err, result)
	}
	b, err = json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), "origin uncertain") {
		t.Fatalf("large blob attributed to an edit: %s", b)
	}
}

// why_line must align the current working file with the recorded history, as
// `trace why` does. Mapping the requested line number straight into the latest
// recorded state blamed the agent for a line it never wrote once an uncaptured
// edit shifted the file.
func TestWhyLineAlignsWorkingFileWithRecordedHistory(t *testing.T) {
	root := t.TempDir()
	if out, err := exec.Command("git", "-C", root, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("git init: %s: %v", out, err)
	}
	if err := os.WriteFile(filepath.Join(root, "file.txt"), []byte("inserted\nheader\nagent value\nfooter\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".env"), []byte("SECRET=1\n"), 0600); err != nil {
		t.Fatal(err)
	}
	e, err := engine.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	before, err := e.Blobs.PutBytes([]byte("header\nold value\nfooter\n"))
	if err != nil {
		t.Fatal(err)
	}
	after, err := e.Blobs.PutBytes([]byte("header\nagent value\nfooter\n"))
	if err != nil {
		t.Fatal(err)
	}
	for _, statement := range []struct {
		query string
		args  []any
	}{
		{"INSERT INTO sessions(id,agent,worktree,started_at) VALUES('s','codex',?,1)", []any{root}},
		{"INSERT INTO turns(id,session_id,seq,prompt,started_at) VALUES('t','s',1,'change the value',1)", nil},
		{"INSERT INTO keyframes(id,turn_id,seq,manifest_hash,tag,created_at) VALUES('k','t',1,?,'turn',2)", []any{string(after)}},
		{"INSERT INTO ops(id,turn_id,path,kind,start_line,end_line,before_hash,after_hash,source,at) VALUES('o','t','file.txt','modify',2,2,?,?,'tool',2)", []any{string(before), string(after)}},
	} {
		if _, err := e.DB.Exec(statement.query, statement.args...); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	serverTransport, clientTransport := mcp.NewInMemoryTransports()
	serverSession, err := New(e).Connect(ctx, serverTransport, nil)
	if err != nil {
		t.Fatal(err)
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0"}, nil)
	clientSession, err := client.Connect(ctx, clientTransport, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer clientSession.Close()
	defer serverSession.Close()
	for _, tc := range []struct {
		name, path string
		line       int
		agent      string
		failure    bool
	}{
		{"uncaptured_insertion", "file.txt", 1, "unknown", false},
		{"shifted_baseline_line", "file.txt", 2, "baseline", false},
		{"shifted_agent_line", "file.txt", 3, "codex", false},
		{"absolute_path", filepath.Join(root, "file.txt"), 3, "codex", false},
		{"line_outside_file", "file.txt", 9, "", true},
		{"secret_path", ".env", 1, "", true},
		{"outside_repository", "../file.txt", 1, "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result, err := clientSession.CallTool(ctx, &mcp.CallToolParams{Name: "why_line", Arguments: map[string]any{"path": tc.path, "line": tc.line}})
			if err != nil {
				t.Fatal(err)
			}
			if tc.failure {
				if !result.IsError {
					t.Fatalf("why_line accepted %s:%d: %+v", tc.path, tc.line, result.StructuredContent)
				}
				return
			}
			if result.IsError {
				t.Fatalf("why_line failed: %+v", result.Content)
			}
			b, err := json.Marshal(result.StructuredContent)
			if err != nil {
				t.Fatal(err)
			}
			var got WhyOutput
			if err := json.Unmarshal(b, &got); err != nil {
				t.Fatal(err)
			}
			if got.Agent != tc.agent {
				t.Fatalf("line %d attributed to %q (%s); want %q", tc.line, got.Agent, b, tc.agent)
			}
		})
	}
}

func TestTimelineAndCommentsFilterExcludedPaths(t *testing.T) {
	root := t.TempDir()
	if out, err := exec.Command("git", "-C", root, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("git init: %s: %v", out, err)
	}
	e, err := engine.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	if err := e.Baseline(); err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		`INSERT INTO sessions(id,agent,worktree,started_at) VALUES('s1','claude-code','` + root + `',1)`,
		`INSERT INTO turns(id,session_id,seq,prompt,started_at,tokens_in,tokens_out,cache_read_tokens,reasoning_tokens,cost_usd) VALUES('t1','s1',1,'edit',1,100,50,25,10,0.0125)`,
		`INSERT INTO ops(id,turn_id,session_id,path,kind,source,at) VALUES('o1','t1','s1','.env','modify','tool',10),('o2','t1','s1','main.go','modify','tool',20)`,
		`INSERT INTO comments(id,file,line,body,turn_id,session_id,at) VALUES('c1','.env',1,'secret note','t1','s1',10),('c2','main.go',2,'normal note','t1','s1',20)`,
	} {
		if _, err := e.DB.Exec(stmt); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	st, ct := mcp.NewInMemoryTransports()
	ss, err := New(e).Connect(ctx, st, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ss.Close()
	cli := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0"}, nil)
	cs, err := cli.Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()

	// get_timeline must exclude .env while retaining main.go.
	tlRes, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "get_timeline", Arguments: map[string]any{}})
	if err != nil || tlRes.IsError {
		t.Fatalf("get_timeline failed: %v %v", err, tlRes)
	}
	tlJSON, _ := json.Marshal(tlRes.StructuredContent)
	if strings.Contains(string(tlJSON), ".env") || !strings.Contains(string(tlJSON), "main.go") {
		t.Fatalf("get_timeline leaked excluded path or missed main.go: %s", tlJSON)
	}
	tlEnv, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "get_timeline", Arguments: map[string]any{"path": ".env"}})
	if err != nil || tlEnv.IsError {
		t.Fatalf("get_timeline(.env) failed: %v %v", err, tlEnv)
	}
	tlEnvJSON, _ := json.Marshal(tlEnv.StructuredContent)
	if strings.Contains(string(tlEnvJSON), ".env") {
		t.Fatalf("get_timeline(path=.env) leaked excluded path: %s", tlEnvJSON)
	}

	// list_comments must exclude .env while retaining main.go.
	cmRes, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "list_comments", Arguments: map[string]any{}})
	if err != nil || cmRes.IsError {
		t.Fatalf("list_comments failed: %v %v", err, cmRes)
	}
	cmJSON, _ := json.Marshal(cmRes.StructuredContent)
	if strings.Contains(string(cmJSON), ".env") || strings.Contains(string(cmJSON), "secret note") || !strings.Contains(string(cmJSON), "normal note") {
		t.Fatalf("list_comments leaked excluded file or missed main.go: %s", cmJSON)
	}
	cmEnv, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "list_comments", Arguments: map[string]any{"file": ".env"}})
	if err != nil || cmEnv.IsError {
		t.Fatalf("list_comments(.env) failed: %v %v", err, cmEnv)
	}
	cmEnvJSON, _ := json.Marshal(cmEnv.StructuredContent)
	if strings.Contains(string(cmEnvJSON), "secret note") {
		t.Fatalf("list_comments(file=.env) leaked excluded comment: %s", cmEnvJSON)
	}

	// get_ai_attribution uses shared summary including cache/reasoning/cost.
	attrRes, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "get_ai_attribution", Arguments: map[string]any{}})
	if err != nil || attrRes.IsError {
		t.Fatalf("get_ai_attribution failed: %v %v", err, attrRes)
	}
	attrJSON, _ := json.Marshal(attrRes.StructuredContent)
	for _, want := range []string{`"cache_read_tokens":25`, `"reasoning_tokens":10`, `"cost_usd":0.0125`} {
		if !strings.Contains(string(attrJSON), want) {
			t.Fatalf("get_ai_attribution missing %s: %s", want, attrJSON)
		}
	}

	if names := ToolNames(); len(names) != 21 || !slices.Contains(names, "get_brief") {
		t.Fatalf("ToolNames() returned %d tools (%v), want 21 including get_brief", len(names), names)
	}
}

func TestBriefRejectsInvalidSelectors(t *testing.T) {
	client, ctx := connectTestServer(t)
	for _, args := range []map[string]any{
		{"session": ""}, {"path": ""}, {"step": 0}, {"limit": 0}, {"limit": 11},
		{"path": ".env"}, {"step": 1, "session": "other"},
	} {
		result, err := client.CallTool(ctx, &mcp.CallToolParams{Name: "get_brief", Arguments: args})
		if err != nil || !result.IsError || result.StructuredContent != nil {
			t.Errorf("get_brief(%v) expected a tool error with no history, got %+v, %v", args, result, err)
		}
	}
}
