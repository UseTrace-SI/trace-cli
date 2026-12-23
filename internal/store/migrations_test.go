package store

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"testing"
	"time"
)

func countColumn(t *testing.T, db *sql.DB, table, column string) int {
	t.Helper()
	var n int
	if err := db.QueryRow("SELECT COUNT(*) FROM pragma_table_info('"+table+"') WHERE name=?", column).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestTrailFindingsMigration(t *testing.T) {
	path := filepath.Join(t.TempDir(), "trace.db")
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	check := func(db *DB) {
		t.Helper()
		var n int
		if err := db.QueryRow("SELECT COUNT(*) FROM schema_version WHERE version=19").Scan(&n); err != nil || n != 1 {
			t.Fatalf("version 19 not recorded: %d, %v", n, err)
		}
		if err := db.QueryRow("SELECT COUNT(*) FROM schema_version WHERE version=20").Scan(&n); err != nil || n != 1 {
			t.Fatalf("version 20 not recorded: %d, %v", n, err)
		}
		if err := db.QueryRow("SELECT COUNT(*) FROM schema_version WHERE version=21").Scan(&n); err != nil || n != 1 {
			t.Fatalf("version 21 not recorded: %d, %v", n, err)
		}
		if err := db.QueryRow("SELECT COUNT(*) FROM schema_version WHERE version=22").Scan(&n); err != nil || n != 1 {
			t.Fatalf("version 22 not recorded: %d, %v", n, err)
		}
		rows, err := db.Query("PRAGMA table_info(trail_findings)")
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var pk []string
		columns := map[string]bool{}
		for rows.Next() {
			var cid, notNull, primary int
			var name, typ string
			var def any
			if err := rows.Scan(&cid, &name, &typ, &notNull, &def, &primary); err != nil {
				t.Fatal(err)
			}
			columns[name] = true
			if primary > 0 {
				pk = append(pk, name)
			}
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		if err := rows.Close(); err != nil {
			t.Fatal(err)
		}
		if len(pk) != 2 || pk[0] != "trail_id" || pk[1] != "finding_id" {
			t.Fatalf("trail_findings primary key = %v", pk)
		}
		for _, name := range []string{"review_head", "review_repository", "review_pull_number", "addressed_head", "addressed_at", "rule", "agent"} {
			if !columns[name] {
				t.Fatalf("trail_findings is missing %s: %v", name, columns)
			}
		}
		if err := db.QueryRow("SELECT COUNT(*) FROM pragma_table_info('trail_evals')").Scan(&n); err != nil || n != 13 {
			t.Fatalf("trail_evals table: %d, %v", n, err)
		}
	}
	check(db)
	// A crash before the version insert replays the create-table and
	// add-column migrations.
	if _, err := db.Exec("DELETE FROM schema_version WHERE version IN (19,20,21,22)"); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = Open(path)
	if err != nil {
		t.Fatalf("replaying migration 19: %v", err)
	}
	defer db.Close()
	check(db)
}

func TestPartialAlterMigrationIsReplayedIdempotently(t *testing.T) {
	for _, tc := range []struct {
		version       int
		table, column string
	}{
		{4, "ops", "detail"},
		{7, "ops", "actor"},
		{11, "turns", "tokens_in"},
		{13, "ops", "parent_op_id"},
		{23, "sessions", "source"},
		{25, "turns", "model"},
		{30, "turns", "cache_read_tokens"},
	} {
		t.Run(fmt.Sprintf("v%d", tc.version), func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "trace.db")
			db, err := Open(path)
			if err != nil {
				t.Fatal(err)
			}
			// Simulate an older build that applied the ALTER but crashed before
			// recording the version. The column already exists.
			if _, err := db.Exec("DELETE FROM schema_version WHERE version=?", tc.version); err != nil {
				t.Fatal(err)
			}
			if err := db.Close(); err != nil {
				t.Fatal(err)
			}
			db, err = Open(path)
			if err != nil {
				t.Fatalf("reopening a partially migrated database: %v", err)
			}
			defer db.Close()
			var n int
			if err := db.QueryRow("SELECT COUNT(*) FROM schema_version WHERE version=?", tc.version).Scan(&n); err != nil || n != 1 {
				t.Fatalf("version %d not recorded: %d, %v", tc.version, n, err)
			}
			if got := countColumn(t, db.DB, tc.table, tc.column); got != 1 {
				t.Fatalf("column %s count = %d, want 1", tc.column, got)
			}
		})
	}
}

func TestAlterMigrationRollsBackWithoutVersionInsert(t *testing.T) {
	for _, tc := range []struct {
		version       int
		table, column string
		undo          []string
	}{
		{4, "ops", "detail", []string{"ALTER TABLE ops DROP COLUMN detail"}},
		{7, "ops", "actor", []string{"ALTER TABLE ops DROP COLUMN actor"}},
		{11, "turns", "tokens_in", []string{
			"ALTER TABLE turns DROP COLUMN tokens_in",
			"ALTER TABLE turns DROP COLUMN tokens_out",
			"ALTER TABLE turns DROP COLUMN cost_usd",
		}},
		{13, "ops", "parent_op_id", []string{
			"DROP INDEX ops_parent",
			"ALTER TABLE ops DROP COLUMN parent_op_id",
		}},
	} {
		t.Run(fmt.Sprintf("v%d", tc.version), func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "trace.db")
			db, err := Open(path)
			if err != nil {
				t.Fatal(err)
			}
			for _, stmt := range tc.undo {
				if _, err := db.Exec(stmt); err != nil {
					t.Fatalf("%s: %v", stmt, err)
				}
			}
			if _, err := db.Exec("DELETE FROM schema_version WHERE version=?", tc.version); err != nil {
				t.Fatal(err)
			}
			if _, err := db.Exec(fmt.Sprintf("CREATE TRIGGER block_version BEFORE INSERT ON schema_version WHEN NEW.version=%d BEGIN SELECT RAISE(ABORT, 'blocked'); END;", tc.version)); err != nil {
				t.Fatal(err)
			}
			if err := db.Close(); err != nil {
				t.Fatal(err)
			}
			if _, err := Open(path); err == nil {
				t.Fatal("migration succeeded even though its version insert failed")
			}
			raw, err := sql.Open("sqlite", path)
			if err != nil {
				t.Fatal(err)
			}
			var n int
			if err := raw.QueryRow("SELECT COUNT(*) FROM schema_version WHERE version=?", tc.version).Scan(&n); err != nil || n != 0 {
				t.Fatalf("version %d was recorded after failure: %d, %v", tc.version, n, err)
			}
			if got := countColumn(t, raw, tc.table, tc.column); got != 0 {
				t.Fatalf("column %s survived a rolled back migration: %d", tc.column, got)
			}
			if _, err := raw.Exec("DROP TRIGGER block_version"); err != nil {
				t.Fatal(err)
			}
			if err := raw.Close(); err != nil {
				t.Fatal(err)
			}
			db, err = Open(path)
			if err != nil {
				t.Fatalf("reopening after the failure was cleared: %v", err)
			}
			defer db.Close()
			if got := countColumn(t, db.DB, tc.table, tc.column); got != 1 {
				t.Fatalf("column %s was not added on retry: %d", tc.column, got)
			}
		})
	}
}

func TestTurnModelMigrationUpgradesExistingDatabase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "trace.db")
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	// Recreate a version-24 database: turns without the model column.
	for _, stmt := range []string{
		"INSERT INTO sessions(id,agent,worktree,started_at) VALUES('s','claude-code','/r',1)",
		"INSERT INTO turns(id,session_id,seq,started_at) VALUES('t','s',1,1)",
		"ALTER TABLE turns DROP COLUMN model",
		"DELETE FROM schema_version WHERE version=25",
	} {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = Open(path)
	if err != nil {
		t.Fatalf("upgrading: %v", err)
	}
	defer db.Close()
	var model sql.NullString
	if err := db.QueryRow("SELECT model FROM turns WHERE id='t'").Scan(&model); err != nil || model.Valid {
		t.Fatalf("existing turn model = %v, %v", model, err)
	}
}

func TestOpenPreservesImportedRefsAndAvoidsWritesWhenMigrated(t *testing.T) {
	path := filepath.Join(t.TempDir(), "trace.db")
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO imported_refs(source, tip, imported_at) VALUES('trace-notes', 'abc123', 42)`); err != nil {
		t.Fatal(err)
	}

	// Hold an active write lock on the already-migrated database. Reopening
	// via Open() must short-circuit migrate() without acquiring a write lock
	// or wiping imported_refs.
	conn, err := db.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(context.Background(), "BEGIN IMMEDIATE"); err != nil {
		conn.Close()
		t.Fatal(err)
	}
	defer func() {
		_, _ = conn.ExecContext(context.Background(), "ROLLBACK")
		_ = conn.Close()
		_ = db.Close()
	}()

	done := make(chan struct {
		db  *DB
		err error
	}, 1)
	go func() {
		reopened, err := Open(path)
		done <- struct {
			db  *DB
			err error
		}{reopened, err}
	}()

	var reopened *DB
	select {
	case res := <-done:
		if res.err != nil {
			t.Fatalf("Open while write lock held failed: %v", res.err)
		}
		reopened = res.db
	case <-time.After(3 * time.Second):
		t.Fatal("Open blocked waiting for write lock on already-migrated DB")
	}
	defer reopened.Close()

	var tip string
	if err := reopened.QueryRow(`SELECT tip FROM imported_refs WHERE source='trace-notes'`).Scan(&tip); err != nil {
		t.Fatalf("imported_refs row was wiped on reopen: %v", err)
	}
	if tip != "abc123" {
		t.Fatalf("imported_refs tip = %q, want abc123", tip)
	}
}

// A database written by a release must get every later migration. The version
// check once stopped at the release's own version.
func TestReleasedDatabaseIsUpgraded(t *testing.T) {
	path := filepath.Join(t.TempDir(), "trace.db")
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	var newest int
	if err := db.QueryRow("SELECT MAX(version) FROM schema_version").Scan(&newest); err != nil {
		t.Fatal(err)
	}
	if newest != latestSchemaVersion {
		t.Fatalf("the last migration is %d, latestSchemaVersion %d", newest, latestSchemaVersion)
	}
	// The schema of 0.0.3.
	if _, err := db.Exec(`DROP INDEX turns_session; DROP INDEX ops_at; DROP INDEX ops_unrecorded;
		ALTER TABLE imported_attributions DROP COLUMN evidence;
		ALTER TABLE trail_evals DROP COLUMN input_state;
		ALTER TABLE trail_evals DROP COLUMN results;
		DROP TRIGGER trail_findings_insert; DROP TRIGGER trail_findings_update; DROP TRIGGER trail_findings_delete; DROP TABLE evidence;
		ALTER TABLE trail_findings DROP COLUMN closed_head;
		ALTER TABLE trail_findings DROP COLUMN reason;
		DELETE FROM schema_version WHERE version>31;
		INSERT INTO trails(id,title,kind,base_step,head_step,created_at,updated_at) VALUES('tr','T','feature',0,0,5,8);
		INSERT INTO trail_findings(trail_id,finding_id,severity,summary,status) VALUES('tr','a','high','one','open'),('tr','b','high','two','resolved');
		INSERT INTO trail_findings(trail_id,finding_id,severity,summary,status,addressed_head,addressed_at) VALUES('tr','c','high','three','addressed','c4',9);
		INSERT INTO sessions(id,agent,worktree,started_at) VALUES('s','codex','/w',1);
		INSERT INTO turns(id,session_id,seq,prompt,started_at) VALUES('t','s',1,'keep me',1);`); err != nil {
		t.Fatal(err)
	}
	if isSchemaCurrent(db.DB) {
		t.Fatal("a 0.0.3 database counts as current")
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		db, err := Open(path)
		if err != nil {
			t.Fatal(err)
		}
		var prompt string
		if err := db.QueryRow("SELECT prompt FROM turns WHERE id='t'").Scan(&prompt); err != nil || prompt != "keep me" {
			t.Fatalf("history after the upgrade: %q, %v", prompt, err)
		}
		var added int
		if err := db.QueryRow(`SELECT (SELECT COUNT(*) FROM pragma_table_info('trail_evals') WHERE name IN ('input_state','results'))
			+(SELECT COUNT(*) FROM pragma_table_info('imported_attributions') WHERE name='evidence')
			+(SELECT COUNT(*) FROM sqlite_master WHERE type='index' AND name IN ('turns_session','ops_at','ops_unrecorded'))`).Scan(&added); err != nil || added != 6 {
			t.Fatalf("%d of 6 schema additions, %v", added, err)
		}
		// Findings from before the evidence log have one version each.
		for id, want := range map[string]string{"a": "open 8 ", "b": "resolved 8 ", "c": "addressed 9 c4"} {
			var got string
			var count int
			if err := db.QueryRow(`SELECT COUNT(*),json_extract(body,'$.finding.status')||' '||at||' '||json_extract(body,'$.finding.closed_revision')
				FROM evidence WHERE subject='tr/'||?`, id).Scan(&count, &got); err != nil || count != 1 || got != want {
				t.Errorf("finding %s has %d versions, %q, want %q (%v)", id, count, got, want, err)
			}
		}
		if !isSchemaCurrent(db.DB) {
			t.Fatal("the upgraded database does not count as current")
		}
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
	}
}
