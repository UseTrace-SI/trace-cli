package opencode

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/UseTrace-SI/trace-cli/internal/event"
	"github.com/UseTrace-SI/trace-cli/internal/testpath"
)

func TestPollUpdatedPartsAndTurnBoundary(t *testing.T) {
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "fixture.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, q := range []string{
		`CREATE TABLE session (id TEXT PRIMARY KEY, directory TEXT)`,
		`CREATE TABLE message (id TEXT PRIMARY KEY, data TEXT)`,
		`CREATE TABLE part (id TEXT PRIMARY KEY, session_id TEXT, message_id TEXT, time_updated INTEGER, data TEXT)`,
		`INSERT INTO session VALUES ('s','/repo'),('other','/other')`,
		`INSERT INTO message VALUES ('user','{"role":"user"}'),('assistant','{"role":"assistant"}')`,
		`INSERT INTO part VALUES ('p','s','user',1,'{"type":"text","text":"fix"}')`,
		`INSERT INTO part VALUES ('t','s','assistant',2,'{"type":"tool","tool":"edit","state":{"status":"running"}}')`,
		`INSERT INTO part VALUES ('f','s','assistant',3,'{"type":"step-finish","reason":"tool-calls"}')`,
		`INSERT INTO part VALUES ('ignore','other','user',3,'{"type":"text","text":"other"}')`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	var cursor pollCursor
	var got []event.Event
	consume := func(ev event.Event) error { got = append(got, ev); return nil }
	if err := poll(context.Background(), db, "/repo", &cursor, consume); err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Kind != event.TurnStart || got[0].Prompt != "fix" {
		t.Fatalf("initial events: %+v", got)
	}
	if _, err := db.Exec(`UPDATE part SET time_updated=4,data='{"type":"tool","tool":"edit","state":{"status":"completed","input":{"filePath":"main.go"}}}' WHERE id='t'`); err != nil {
		t.Fatal(err)
	}
	if err := poll(context.Background(), db, "/repo", &cursor, consume); err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[1].Kind != event.ToolEdit || len(got[1].Paths) != 1 || got[1].Paths[0] != "main.go" {
		t.Fatalf("completed tool: %+v", got)
	}
	// A new row at the same timestamp and a partial reasoning update must not be lost.
	if _, err := db.Exec(`INSERT INTO part VALUES ('r','s','assistant',4,'{"type":"reasoning","text":"partial","time":{"start":4}}')`); err != nil {
		t.Fatal(err)
	}
	if err := poll(context.Background(), db, "/repo", &cursor, consume); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE part SET data='{"type":"reasoning","text":"finished","time":{"start":4,"end":4}}' WHERE id='r'`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO part VALUES ('z','s','assistant',4,'{"type":"step-finish","reason":"stop"}')`); err != nil {
		t.Fatal(err)
	}
	if err := poll(context.Background(), db, "/repo", &cursor, consume); err != nil {
		t.Fatal(err)
	}
	if len(got) != 4 || got[2].Kind != event.TurnContext || got[2].Text != "finished" || got[3].Kind != event.TurnEnd {
		t.Fatalf("same-timestamp events: %+v", got)
	}
	if err := poll(context.Background(), db, "/repo", &cursor, consume); err != nil || len(got) != 4 {
		t.Fatalf("duplicate poll: %+v %v", got, err)
	}
}

func TestPollRetriesProcessFailure(t *testing.T) {
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "fixture.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, q := range []string{`CREATE TABLE session (id TEXT, directory TEXT)`, `CREATE TABLE message (id TEXT, data TEXT)`, `CREATE TABLE part (id TEXT, session_id TEXT, message_id TEXT, time_updated INTEGER, data TEXT)`, `INSERT INTO session VALUES ('s','/repo')`, `INSERT INTO message VALUES ('m','{"role":"user"}')`, `INSERT INTO part VALUES ('p','s','m',1,'{"type":"text","text":"hello"}')`} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	var cursor pollCursor
	if err := poll(context.Background(), db, "/repo", &cursor, func(event.Event) error { return errors.New("retry") }); err == nil {
		t.Fatal("missing process error")
	}
	n := 0
	if err := poll(context.Background(), db, "/repo", &cursor, func(event.Event) error { n++; return nil }); err != nil || n != 1 {
		t.Fatalf("retry count %d: %v", n, err)
	}
}

func TestRunDoesNotCreateMissingDatabase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "missing.db")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	if err := Run(ctx, t.TempDir(), path, func(event.Event) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("database was created: %v", err)
	}
}

func TestCursorScopedToRepositoryAndLateUpdates(t *testing.T) {
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "fixture.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, q := range []string{
		`CREATE TABLE session (id TEXT, directory TEXT)`,
		`CREATE TABLE message (id TEXT, data TEXT)`,
		`CREATE TABLE part (id TEXT, session_id TEXT, message_id TEXT, time_updated INTEGER, data TEXT)`,
		`INSERT INTO session VALUES ('s','/repo'),('other','/other')`,
		`INSERT INTO message VALUES ('u','{"role":"user"}')`,
		`INSERT INTO part VALUES ('old','s','u',100000,'{"type":"text","text":"old"}'),('other','other','u',999999,'{"type":"text","text":"other"}')`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	var cursor pollCursor
	if err := initializeCursor(context.Background(), db, "/repo", &cursor); err != nil {
		t.Fatal(err)
	}
	if cursor.updated != 100000 {
		t.Fatalf("cursor includes another repo: %d", cursor.updated)
	}
	var got []event.Event
	consume := func(ev event.Event) error { got = append(got, ev); return nil }
	if err := poll(context.Background(), db, "/repo", &cursor, consume); err != nil || len(got) != 0 {
		t.Fatalf("imported history: %+v %v", got, err)
	}
	if _, err := db.Exec(`INSERT INTO part VALUES ('new','s','u',100010,'{"type":"text","text":"new"}')`); err != nil {
		t.Fatal(err)
	}
	if err := poll(context.Background(), db, "/repo", &cursor, consume); err != nil {
		t.Fatal(err)
	}
	// A row committed later with an earlier timestamp still belongs to this run.
	if _, err := db.Exec(`INSERT INTO part VALUES ('late','s','u',100005,'{"type":"text","text":"late"}')`); err != nil {
		t.Fatal(err)
	}
	if err := poll(context.Background(), db, "/repo", &cursor, consume); err != nil {
		t.Fatal(err)
	}
	if err := poll(context.Background(), db, "/repo", &cursor, consume); err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Prompt != "new" || got[1].Prompt != "late" {
		t.Fatalf("events: %+v", got)
	}
}

func TestRunWaitsForSchema(t *testing.T) {
	path := filepath.Join(t.TempDir(), "fixture.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TABLE placeholder (id INTEGER)`); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	events := make(chan event.Event, 1)
	go func() { done <- Run(ctx, "/repo", path, func(ev event.Event) error { events <- ev; return nil }) }()
	select {
	case err := <-done:
		t.Fatalf("poller exited before schema: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	for _, q := range []string{
		`CREATE TABLE session (id TEXT, directory TEXT)`,
		`CREATE TABLE message (id TEXT, data TEXT)`,
		`CREATE TABLE part (id TEXT, session_id TEXT, message_id TEXT, time_updated INTEGER, data TEXT)`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	select {
	case err := <-done:
		t.Fatalf("poller exited after schema: %v", err)
	case <-time.After(1200 * time.Millisecond):
	}
	for _, q := range []string{
		`INSERT INTO session VALUES ('s','/repo')`,
		`INSERT INTO message VALUES ('u','{"role":"user"}')`,
		`INSERT INTO part VALUES ('p','s','u',100,'{"type":"text","text":"after migration"}')`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	select {
	case ev := <-events:
		if ev.Prompt != "after migration" {
			t.Fatalf("unexpected event: %+v", ev)
		}
	case err := <-done:
		t.Fatalf("poller exited: %v", err)
	case <-time.After(4 * time.Second):
		t.Fatal("poller did not record after migration")
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("poller did not stop")
	}
}

// OpenCode 2.x: the prompt is on the user message, tools name themselves in
// "name" with a relative "path", parts are keyed by message and position, and
// an idle message ends the turn.
func TestPollOpenCodeV2Layout(t *testing.T) {
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "fixture.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, q := range []string{
		`CREATE TABLE session_v2 (id TEXT PRIMARY KEY, directory TEXT)`,
		`CREATE TABLE session_message (id TEXT PRIMARY KEY, session_id TEXT, type TEXT, seq INTEGER, time_created INTEGER, time_updated INTEGER, data TEXT)`,
		`CREATE TABLE session_part (message_id TEXT, session_id TEXT, ordinal INTEGER, type TEXT, call_id TEXT, time_created INTEGER, time_updated INTEGER, data TEXT)`,
		`INSERT INTO session_v2 VALUES ('s','` + testpath.Abs(testpath.Abs("/repo")) + `'),('other','` + testpath.Abs("/other") + `')`,
		`INSERT INTO session_message VALUES ('u','s','user',1,1,1,'{"text":"fix","files":[]}'),('a','s','assistant',2,2,2,'{"agent":"build"}'),('x','other','user',1,1,1,'{"text":"other"}')`,
		`INSERT INTO session_part VALUES ('a','s',0,'reasoning',NULL,2,3,'{"type":"reasoning","text":"plan","time":{"start":2,"end":3}}')`,
		`INSERT INTO session_part VALUES ('a','s',1,'tool','c1',3,4,'{"type":"tool","name":"write","state":{"status":"completed","input":{"path":"main.go","content":"x"}}}')`,
		`INSERT INTO session_part VALUES ('a','s',2,'tool','c2',4,5,'{"type":"tool","name":"shell","state":{"status":"completed","input":{"command":"go test"}}}')`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	var cursor pollCursor
	if err := initializeCursor(context.Background(), db, testpath.Abs("/repo"), &cursor); err != nil {
		t.Fatal(err)
	}
	if !cursor.v2 {
		t.Fatal("OpenCode 2.x layout not detected")
	}
	cursor = pollCursor{v2: true}
	var got []event.Event
	consume := func(ev event.Event) error { got = append(got, ev); return nil }
	if err := poll(context.Background(), db, testpath.Abs("/repo"), &cursor, consume); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO session_message VALUES ('i','s','idle',3,6,6,'{"outcome":"succeeded"}')`); err != nil {
		t.Fatal(err)
	}
	if err := poll(context.Background(), db, testpath.Abs("/repo"), &cursor, consume); err != nil {
		t.Fatal(err)
	}
	var kinds []string
	for _, ev := range got {
		kinds = append(kinds, string(ev.Kind))
	}
	want := []string{string(event.TurnStart), string(event.TurnContext), string(event.ToolEdit), string(event.ToolEdit), string(event.TurnEnd)}
	if !slices.Equal(kinds, want) {
		t.Fatalf("events %v, want %v", kinds, want)
	}
	if got[0].Prompt != "fix" || got[2].ToolName != "write" || len(got[2].Paths) != 1 || got[2].Paths[0] != testpath.Abs("/repo/main.go") || got[3].ToolName != "bash" {
		t.Fatalf("events: %+v", got)
	}
}

func TestPollOpenCodeV1TokensCostAndParentSession(t *testing.T) {
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "fixture.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	repoDir := testpath.Abs("/repo")
	for _, q := range []string{
		`CREATE TABLE session (id TEXT PRIMARY KEY, directory TEXT, parent_id TEXT)`,
		`CREATE TABLE message (id TEXT PRIMARY KEY, session_id TEXT, data TEXT)`,
		`CREATE TABLE part (id TEXT PRIMARY KEY, session_id TEXT, message_id TEXT, time_updated INTEGER, data TEXT)`,
		`INSERT INTO session VALUES ('parent-s','` + repoDir + `',''), ('child-s','` + repoDir + `','parent-s')`,
		`INSERT INTO message VALUES ('m1','child-s','{"role":"user"}'), ('m2','child-s','{"role":"assistant","modelID":"claude-sonnet-4-5-20250929"}')`,
		`INSERT INTO part VALUES ('p1','child-s','m1',10,'{"type":"text","text":"subtask prompt"}')`,
		`INSERT INTO part VALUES ('p2','child-s','m2',20,'{"type":"step-finish","reason":"stop","cost":0.042,"tokens":{"input":1200,"output":300,"reasoning":80,"cache":{"read":500,"write":100}}}')`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	var cursor pollCursor
	if err := initializeCursor(context.Background(), db, repoDir, &cursor); err != nil {
		t.Fatal(err)
	}
	if !cursor.hasParent {
		t.Fatal("expected parent_id column to be detected")
	}
	cursor.seen = map[string]seenPart{}
	cursor.updated = 0
	var got []event.Event
	if err := poll(context.Background(), db, repoDir, &cursor, func(ev event.Event) error {
		got = append(got, ev)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("got %d events: %+v", len(got), got)
	}
	if got[0].ParentSessionID != "parent-s" {
		t.Fatalf("TurnStart ParentSessionID = %q, want parent-s", got[0].ParentSessionID)
	}
	end := got[1]
	if end.Kind != event.TurnEnd || end.Model != "claude-sonnet-4-5-20250929" || end.TokensIn != 1200 || end.TokensOut != 300 || end.CacheReadTokens != 500 || end.CacheWriteTokens != 100 || end.ReasoningTokens != 80 || end.CostUSD != 0.042 || end.ParentSessionID != "parent-s" {
		t.Fatalf("unexpected OpenCode TurnEnd: %+v", end)
	}
}
