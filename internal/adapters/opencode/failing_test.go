package opencode

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"

	"github.com/UseTrace-SI/trace-cli/internal/event"
	_ "modernc.org/sqlite"
)

// A part that cannot be recorded holds up its own session for a few attempts.
func TestAFailingPartHoldsUpOnlyItsSession(t *testing.T) {
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "o.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, q := range []string{
		`CREATE TABLE session(id TEXT, directory TEXT)`,
		`CREATE TABLE message(id TEXT, session_id TEXT, data TEXT)`,
		`CREATE TABLE part(id TEXT, message_id TEXT, session_id TEXT, time_updated INTEGER, data TEXT)`,
		`INSERT INTO session VALUES('s1','/r'),('s2','/r')`,
		`INSERT INTO message VALUES('m1','s1','{"role":"user"}'),('m2','s2','{"role":"user"}')`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	var c pollCursor
	if err := initializeCursor(context.Background(), db, "/r", &c); err != nil {
		t.Fatal(err)
	}
	db.Exec(`INSERT INTO part VALUES('p1','m1','s1',100000,'{"type":"text","text":"bad"}'),('p2','m2','s2',100001,'{"type":"text","text":"good"}')`)
	var got []string
	var last error
	for range 5 {
		last = poll(context.Background(), db, "/r", &c, func(ev event.Event) error {
			if ev.Prompt == "bad" {
				return errors.New("cannot record")
			}
			got = append(got, ev.Prompt)
			return nil
		})
	}
	if len(got) == 0 {
		t.Errorf("part of another session never delivered; error (discarded by Run): %v", last)
	}
}
