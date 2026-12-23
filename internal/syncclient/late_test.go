package syncclient

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/UseTrace-SI/trace-cli/internal/blob"
	"github.com/UseTrace-SI/trace-cli/internal/interop"
	"github.com/UseTrace-SI/trace-cli/internal/store"
)

type uploads struct {
	*Client
	t    *testing.T
	db   *store.DB
	got  map[string]int
	fail error
}

func newUploads(t *testing.T) *uploads {
	t.Helper()
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "trace.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	bs, err := blob.Open(filepath.Join(dir, "objects"))
	if err != nil {
		t.Fatal(err)
	}
	u := &uploads{t: t, db: db, got: map[string]int{}}
	u.Client = &Client{Config: Config{Endpoint: "https://sync.example", Remote: "o/r", Mode: "team"}, Token: "t", TraceDir: dir, DB: db.DB, Blobs: bs}
	u.HTTP = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		b, _ := io.ReadAll(r.Body)
		if r.URL.Path == "/v1/sync/rows" {
			if u.fail != nil {
				return nil, u.fail
			}
			var v struct{ Rows []Row }
			if err := json.Unmarshal(b, &v); err != nil {
				t.Error(err)
			}
			for _, row := range v.Rows {
				u.got[row.Table+":"+row.ID]++
			}
		}
		return response(`{}`), nil
	})}
	return u
}

func (u *uploads) sync() int {
	u.t.Helper()
	_, n, err := u.Sync(context.Background())
	if err != nil {
		u.t.Fatal(err)
	}
	return n
}

func (u *uploads) exec(query string, args ...any) {
	u.t.Helper()
	if _, err := u.db.Exec(query, args...); err != nil {
		u.t.Fatal(err)
	}
}

func (u *uploads) session(id string) {
	u.t.Helper()
	u.exec("INSERT INTO sessions(id,agent,worktree,started_at) VALUES(?,'codex','/w',2)", id)
}

func (u *uploads) importChat(ref string) string {
	u.t.Helper()
	report, err := interop.ImportConversations(context.Background(), u.db.DB, "/w", []interop.ImportedConversation{{Source: "aider", Ref: ref,
		StartedAt: 1, Turns: []interop.ImportedTurn{{Prompt: "hi", Response: "yo", At: 1}}}})
	if err != nil || report.Sessions != 1 {
		u.t.Fatal(report, err)
	}
	return report.Inserted["sessions"][0]
}

func TestSyncUploadsWorkRecordedAfterAnImport(t *testing.T) {
	u := newUploads(t)
	u.importChat("x")
	if n := u.sync(); n != 4 {
		t.Fatalf("the import: %d rows", n)
	}
	u.session("01B")
	u.exec("INSERT INTO turns(id,session_id,seq,prompt,started_at) VALUES('01C','01B',99,'new work',2)")
	if n := u.sync(); n != 2 || u.got["sessions:01B"] != 1 || u.got["turns:01C"] != 1 {
		t.Fatalf("%d rows: %v", n, u.got)
	}
	// The IDs of imported rows are hashes, so half of them sort before others.
	for _, ref := range []string{"a", "b", "c", "d", "e", "f", "g", "h"} {
		id := u.importChat(ref)
		u.sync()
		if u.got["sessions:"+id] == 0 {
			t.Fatalf("%s was not uploaded", ref)
		}
	}
	if n := u.sync(); n != 0 {
		t.Fatalf("%d rows were sent again", n)
	}
}

func TestSyncRecoversFromACursorOnAnImportedRow(t *testing.T) {
	u := newUploads(t)
	imported := u.importChat("x")
	u.sync()
	u.session("01B")
	state := State{Target: u.Config.target(), Cursors: map[string]string{"sessions": imported}}
	if err := saveState(filepath.Join(u.TraceDir, "sync-state.json"), state); err != nil {
		t.Fatal(err)
	}
	if u.sync(); u.got["sessions:01B"] != 1 {
		t.Fatalf("a session behind the old cursor was not uploaded: %v", u.got)
	}
}

func TestSyncGoesBackToMergedRows(t *testing.T) {
	ctx := context.Background()
	u := newUploads(t)
	u.session("01B")
	u.exec("INSERT INTO commits(sha,at) VALUES('bb',2000)")
	u.sync()
	merge := func(session, sha string, at int64) {
		t.Helper()
		tx, err := u.db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		if _, err := tx.Exec("INSERT INTO sessions(id,agent,worktree,started_at) VALUES(?,'codex','/w',1)", session); err != nil {
			t.Fatal(err)
		}
		if _, err := tx.Exec("INSERT INTO commits(sha,at) VALUES(?,?)", sha, at); err != nil {
			t.Fatal(err)
		}
		late := store.LateRows{}
		late.Add("sessions", session)
		late.AddCommit(at, sha)
		if err := late.Record(ctx, tx); err != nil {
			t.Fatal(err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
	}
	merge("01A5", "aa", 1000)
	merge("01A7", "ab", 1500) // the lower of the two merges counts
	state, err := ReadState(ctx, u.db.DB, u.TraceDir, u.Config)
	if err != nil || state.TurnURL(u.Config, "01B", "01B") != "" {
		t.Fatalf("a session after merged ones is called uploaded: %v %v", state, err)
	}

	// An upload that fails must go back again.
	u.fail = errors.New("offline")
	if _, _, err := u.Sync(ctx); err == nil {
		t.Fatal("the upload did not fail")
	}
	u.fail = nil
	u.sync()
	for _, row := range []string{"sessions:01A5", "sessions:01A7", "commits:aa", "commits:ab"} {
		if u.got[row] != 1 {
			t.Errorf("%s was sent %d times", row, u.got[row])
		}
	}
	if n := u.sync(); n != 0 {
		t.Errorf("%d rows were sent again", n)
	}
}

func TestSyncWaitsForAnotherUpload(t *testing.T) {
	u := newUploads(t)
	u.session("01B")
	unlock, err := lockUploads(context.Background(), u.TraceDir)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	if _, _, err := u.Sync(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("a second upload did not wait: %v", err)
	}
	unlock()
	if n := u.sync(); n != 1 {
		t.Fatalf("%d rows", n)
	}
	if _, err := os.Stat(filepath.Join(u.TraceDir, "sync.lock")); err != nil {
		t.Fatal(err)
	}
}
