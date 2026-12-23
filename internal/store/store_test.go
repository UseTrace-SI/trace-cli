package store

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

func TestWriteTransactionKeepsItsSnapshotWhileOtherConnectionsWrite(t *testing.T) {
	path := filepath.Join(t.TempDir(), "trace.db")
	first, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	second, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	if _, err := first.Exec("CREATE TABLE contention(value TEXT)"); err != nil {
		t.Fatal(err)
	}
	if _, err := second.Exec("PRAGMA busy_timeout=1"); err != nil {
		t.Fatal(err)
	}
	tx, err := first.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	var count int
	if err := tx.QueryRow("SELECT count(*) FROM contention").Scan(&count); err != nil {
		t.Fatal(err)
	}
	_, competingErr := second.Exec("INSERT INTO contention VALUES('other writer')")
	if _, err := tx.Exec("INSERT INTO contention VALUES('recorded event')"); err != nil {
		t.Fatalf("recording after a competing write invalidated the transaction: %v", err)
	}
	var busy *sqlite.Error
	if !errors.As(competingErr, &busy) || busy.Code()&0xff != sqlite3.SQLITE_BUSY {
		t.Fatalf("competing writer was not held behind the transaction: %v", competingErr)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if _, err := second.Exec("INSERT INTO contention VALUES('other writer')"); err != nil {
		t.Fatal(err)
	}
	if err := first.QueryRow("SELECT count(*) FROM contention").Scan(&count); err != nil || count != 2 {
		t.Fatalf("retained writes = %d, %v", count, err)
	}
	read, err := first.BeginTx(context.Background(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	defer read.Rollback()
	if err := read.QueryRow("SELECT count(*) FROM contention").Scan(&count); err != nil {
		t.Fatal(err)
	}
	if _, err := second.Exec("INSERT INTO contention VALUES('writer beside reader')"); err != nil {
		t.Fatalf("read-only transaction blocked a writer: %v", err)
	}
}

func TestOpenConfiguresReplacementConnections(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "trace.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxIdleConns(0)
	for pragma, want := range map[string]int{"foreign_keys": 1, "busy_timeout": 30000} {
		var got int
		if err := db.QueryRow("PRAGMA " + pragma).Scan(&got); err != nil || got != want {
			t.Fatalf("replacement connection %s = %d, want %d: %v", pragma, got, want, err)
		}
	}
}

func TestOpenPreservesSpecialCharactersInDatabasePaths(t *testing.T) {
	name := "project #?% &"
	if runtime.GOOS == "windows" {
		// A Windows file name cannot contain "?".
		name = "project #% &"
	}
	path := filepath.Join(t.TempDir(), name, "trace.db")
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("database was not created at the exact path: %v", err)
	}
}

func TestOpenTwice(t *testing.T) {
	p := filepath.Join(t.TempDir(), "trace.db")
	for i := 0; i < 2; i++ {
		db, err := Open(p)
		if err != nil {
			t.Fatal(err)
		}
		var n int
		if err := db.QueryRow("SELECT count(*) FROM schema_version").Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n != 34 {
			t.Fatalf("schema versions: %d", n)
		}
		if err := db.QueryRow("SELECT count(*) FROM pragma_table_info('spans')").Scan(&n); err != nil || n != 12 {
			t.Fatalf("spans table columns: %d, %v", n, err)
		}
		if err := db.QueryRow("SELECT count(*) FROM pragma_table_info('turns') WHERE name IN ('cache_read_tokens','cache_write_tokens','reasoning_tokens','pricing_source')").Scan(&n); err != nil || n != 4 {
			t.Fatalf("turn analytics columns: %d, %v", n, err)
		}
		if err := db.QueryRow("SELECT count(*) FROM pragma_table_info('sessions') WHERE name='parent_session_id'").Scan(&n); err != nil || n != 1 {
			t.Fatalf("session parent_session_id column: %d, %v", n, err)
		}
		if err := db.QueryRow("SELECT count(*) FROM pragma_table_info('transcript_offsets') WHERE name='last_entry_id'").Scan(&n); err != nil || n != 1 {
			t.Fatalf("transcript_offsets last_entry_id column: %d, %v", n, err)
		}
		if err := db.QueryRow("SELECT count(*) FROM pragma_table_info('rewind_plans')").Scan(&n); err != nil || n != 4 {
			t.Fatalf("rewind plans table: %d, %v", n, err)
		}
		if err := db.QueryRow("SELECT count(*) FROM pragma_table_info('trail_findings')").Scan(&n); err != nil || n != 16 {
			t.Fatalf("trail findings table: %d, %v", n, err)
		}
		if err := db.QueryRow("SELECT count(*) FROM pragma_table_info('trail_evals')").Scan(&n); err != nil || n != 13 {
			t.Fatalf("trail evals table: %d, %v", n, err)
		}
		if err := db.QueryRow("SELECT count(*) FROM pragma_table_info('commits') WHERE name IN ('patch_id','rewrite_kind','rewritten_from','attribution')").Scan(&n); err != nil || n != 4 {
			t.Fatalf("commit rewrite columns: %d, %v", n, err)
		}
		if err := db.QueryRow("SELECT count(*) FROM pragma_table_info('commit_rewrites')").Scan(&n); err != nil || n != 5 {
			t.Fatalf("commit rewrites table: %d, %v", n, err)
		}
		if err := db.QueryRow("SELECT count(*) FROM pragma_table_info('ops') WHERE name='detail'").Scan(&n); err != nil || n != 1 {
			t.Fatalf("structural detail column: %d, %v", n, err)
		}
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestMessageSearchMigrationRebuildsAndTracksChanges(t *testing.T) {
	p := filepath.Join(t.TempDir(), "trace.db")
	db, err := Open(p)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO sessions(id,agent,worktree,started_at) VALUES('s','codex','.',1)"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO turns(id,session_id,seq,started_at) VALUES('t','s',1,1)"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO messages(id,session_id,turn_id,role,content,at) VALUES('m','s','t','user','migration needle',1)"); err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		"DROP TRIGGER messages_ai", "DROP TRIGGER messages_ad", "DROP TRIGGER messages_au",
		"DROP TABLE message_fts", "DELETE FROM schema_version WHERE version=9",
	} {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = Open(p)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	count := func(term string) int {
		t.Helper()
		var n int
		if err := db.QueryRow("SELECT COUNT(*) FROM message_fts WHERE message_fts MATCH ?", term).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if got := count("needle"); got != 1 {
		t.Fatalf("rebuild found %d messages, want 1", got)
	}
	if _, err := db.Exec("UPDATE messages SET content='updated signal' WHERE id='m'"); err != nil {
		t.Fatal(err)
	}
	if got := count("needle"); got != 0 {
		t.Fatalf("stale message index has %d hits", got)
	}
	if got := count("signal"); got != 1 {
		t.Fatalf("updated message index has %d hits", got)
	}
	if _, err := db.Exec("DELETE FROM messages WHERE id='m'"); err != nil {
		t.Fatal(err)
	}
	if got := count("signal"); got != 0 {
		t.Fatalf("deleted message index has %d hits", got)
	}
}

func TestConcurrentReadsWhileWriteTransactionOpen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "trace.db")
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec("INSERT INTO sessions(id,agent,worktree,started_at) VALUES('s1','codex','.',1)"); err != nil {
		t.Fatal(err)
	}
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.Exec("INSERT INTO sessions(id,agent,worktree,started_at) VALUES('s2','codex','.',2)"); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var count int
			if err := db.QueryRow("SELECT COUNT(*) FROM sessions").Scan(&count); err != nil {
				errs <- err
				return
			}
			if count != 1 {
				errs <- errors.New("reader saw uncommitted write or wrong count")
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent WAL read while write tx open failed: %v", err)
	}
}
