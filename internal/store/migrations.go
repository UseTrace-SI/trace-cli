package store

import (
	"database/sql"
	"fmt"
)

// hasColumn reports whether table already has column. It is used to make
// ALTER-based migrations idempotent: a crash between an ALTER and its schema
// version insert in an older build could leave the column present while the
// version was missing, which otherwise made the database unopenable forever.
func hasColumn(tx *sql.Tx, table, column string) (bool, error) {
	rows, err := tx.Query("PRAGMA table_info(" + table + ")")
	if err != nil {
		return false, fmt.Errorf("inspecting columns of %s: %w", table, err)
	}
	defer rows.Close()
	for rows.Next() {
		var cid, notNull, pk int
		var name, columnType string
		var defaultValue any
		if err := rows.Scan(&cid, &name, &columnType, &notNull, &defaultValue, &pk); err != nil {
			return false, fmt.Errorf("reading columns of %s: %w", table, err)
		}
		if name == column {
			return true, nil
		}
	}
	if err := rows.Err(); err != nil {
		return false, fmt.Errorf("reading columns of %s: %w", table, err)
	}
	return false, nil
}

// migrateVersion runs a migration and records its schema version in the same
// transaction, so a crash can never leave the schema change applied without
// the matching version (or the reverse).
func migrateVersion(db *sql.DB, version int, fn func(*sql.Tx) error) error {
	tx, err := db.Begin()
	if err != nil {
		return fmt.Errorf("beginning migration %d: %w", version, err)
	}
	defer tx.Rollback()
	if err := fn(tx); err != nil {
		return err
	}
	if _, err := tx.Exec("INSERT OR IGNORE INTO schema_version(version) VALUES(?)", version); err != nil {
		return fmt.Errorf("recording migration %d: %w", version, err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("committing migration %d: %w", version, err)
	}
	return nil
}

// latestSchemaVersion is the last migration below. An existing database gets
// only the migrations up to it.
const latestSchemaVersion = 35

func hasSchemaVersion(db *sql.DB, version int) (bool, error) {
	var n int
	if err := db.QueryRow("SELECT COUNT(*) FROM schema_version WHERE version=?", version).Scan(&n); err != nil {
		return false, err
	}
	return n > 0, nil
}

func isSchemaCurrent(db *sql.DB) bool {
	var count int
	err := db.QueryRow("SELECT COUNT(*) FROM schema_version WHERE version BETWEEN 1 AND ?", latestSchemaVersion).Scan(&count)
	return err == nil && count == latestSchemaVersion-1 // there is no version 2
}

func migrate(db *sql.DB) error {
	if isSchemaCurrent(db) {
		return nil
	}
	const schema = `
CREATE TABLE IF NOT EXISTS schema_version (version INTEGER PRIMARY KEY);
INSERT OR IGNORE INTO schema_version(version) VALUES (1);
CREATE TABLE IF NOT EXISTS sessions (id TEXT PRIMARY KEY, agent TEXT NOT NULL, agent_sid TEXT,
  worktree TEXT NOT NULL, started_at INTEGER NOT NULL, ended_at INTEGER, forked_from TEXT);
CREATE TABLE IF NOT EXISTS turns (id TEXT PRIMARY KEY, session_id TEXT NOT NULL REFERENCES sessions(id),
  seq INTEGER NOT NULL UNIQUE, prompt TEXT, reasoning TEXT, tool_calls TEXT, files_read TEXT,
  started_at INTEGER NOT NULL, ended_at INTEGER);
CREATE TABLE IF NOT EXISTS keyframes (id TEXT PRIMARY KEY, turn_id TEXT REFERENCES turns(id),
  seq INTEGER NOT NULL UNIQUE, manifest_hash TEXT NOT NULL, git_head TEXT,
  tag TEXT, created_at INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS ops (id TEXT PRIMARY KEY, turn_id TEXT REFERENCES turns(id), session_id TEXT,
  path TEXT NOT NULL, kind TEXT NOT NULL, start_line INTEGER, end_line INTEGER,
  before_hash TEXT, after_hash TEXT, source TEXT NOT NULL, at INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS ops_path ON ops(path, at);
CREATE INDEX IF NOT EXISTS ops_turn_path ON ops(turn_id, path);
CREATE TABLE IF NOT EXISTS commits (sha TEXT PRIMARY KEY, keyframe_id TEXT REFERENCES keyframes(id),
  at INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS commits_at_sha ON commits(at, sha);
`
	if _, err := db.Exec(schema); err != nil {
		return fmt.Errorf("migrating database: %w", err)
	}
	var n int
	if err := db.QueryRow("SELECT COUNT(*) FROM schema_version WHERE version=3").Scan(&n); err != nil {
		return fmt.Errorf("checking search migration: %w", err)
	}
	if n == 0 {
		const fts = `
CREATE VIRTUAL TABLE IF NOT EXISTS turn_fts USING fts5(prompt, reasoning, content='turns', content_rowid='rowid');
CREATE TRIGGER IF NOT EXISTS turns_ai AFTER INSERT ON turns BEGIN
  INSERT INTO turn_fts(rowid,prompt,reasoning) VALUES(new.rowid,new.prompt,new.reasoning);
END;
CREATE TRIGGER IF NOT EXISTS turns_ad AFTER DELETE ON turns BEGIN
  INSERT INTO turn_fts(turn_fts,rowid,prompt,reasoning) VALUES('delete',old.rowid,old.prompt,old.reasoning);
END;
CREATE TRIGGER IF NOT EXISTS turns_au AFTER UPDATE ON turns BEGIN
  INSERT INTO turn_fts(turn_fts,rowid,prompt,reasoning) VALUES('delete',old.rowid,old.prompt,old.reasoning);
  INSERT INTO turn_fts(rowid,prompt,reasoning) VALUES(new.rowid,new.prompt,new.reasoning);
END;`
		if _, err := db.Exec(fts); err != nil {
			return fmt.Errorf("creating history search: %w", err)
		}
		if _, err := db.Exec("INSERT INTO turn_fts(turn_fts) VALUES('rebuild')"); err != nil {
			return fmt.Errorf("indexing history: %w", err)
		}
		if _, err := db.Exec("INSERT INTO schema_version(version) VALUES(3)"); err != nil {
			return fmt.Errorf("recording search migration: %w", err)
		}
	}
	if err := db.QueryRow("SELECT COUNT(*) FROM schema_version WHERE version=4").Scan(&n); err != nil {
		return fmt.Errorf("checking structural migration: %w", err)
	}
	if n == 0 {
		if err := migrateVersion(db, 4, func(tx *sql.Tx) error {
			present, err := hasColumn(tx, "ops", "detail")
			if err != nil {
				return err
			}
			if present {
				return nil
			}
			if _, err := tx.Exec("ALTER TABLE ops ADD COLUMN detail TEXT"); err != nil {
				return fmt.Errorf("adding structural detail: %w", err)
			}
			return nil
		}); err != nil {
			return err
		}
	}
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS transcript_offsets (
  session_id TEXT PRIMARY KEY REFERENCES sessions(id),
  path TEXT NOT NULL,
  offset INTEGER NOT NULL
 )`); err != nil {
		return fmt.Errorf("creating transcript offsets: %w", err)
	}
	if _, err := db.Exec("INSERT OR IGNORE INTO schema_version(version) VALUES(5)"); err != nil {
		return fmt.Errorf("recording transcript migration: %w", err)
	}
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS sync_updates (
  id TEXT PRIMARY KEY,
  table_name TEXT NOT NULL,
  row_id TEXT NOT NULL,
  data TEXT NOT NULL
 )`); err != nil {
		return fmt.Errorf("creating sync updates: %w", err)
	}
	if _, err := db.Exec("INSERT OR IGNORE INTO schema_version(version) VALUES(6)"); err != nil {
		return fmt.Errorf("recording sync update migration: %w", err)
	}
	var n7 int
	if err := db.QueryRow("SELECT COUNT(*) FROM schema_version WHERE version=7").Scan(&n7); err != nil {
		return fmt.Errorf("checking actor migration: %w", err)
	}
	if n7 == 0 {
		if err := migrateVersion(db, 7, func(tx *sql.Tx) error {
			present, err := hasColumn(tx, "ops", "actor")
			if err != nil {
				return err
			}
			if present {
				return nil
			}
			if _, err := tx.Exec("ALTER TABLE ops ADD COLUMN actor TEXT"); err != nil {
				return fmt.Errorf("adding actor column: %w", err)
			}
			return nil
		}); err != nil {
			return err
		}
	}
	var n8 int
	if err := db.QueryRow("SELECT COUNT(*) FROM schema_version WHERE version=8").Scan(&n8); err != nil {
		return fmt.Errorf("checking messages migration: %w", err)
	}
	if n8 == 0 {
		const msgs = `
CREATE TABLE IF NOT EXISTS messages (id TEXT PRIMARY KEY, session_id TEXT REFERENCES sessions(id),
  turn_id TEXT REFERENCES turns(id), role TEXT NOT NULL, content TEXT, at INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS messages_session ON messages(session_id, at);`
		if _, err := db.Exec(msgs); err != nil {
			return fmt.Errorf("creating messages table: %w", err)
		}
		if _, err := db.Exec("INSERT INTO schema_version(version) VALUES(8)"); err != nil {
			return fmt.Errorf("recording messages migration: %w", err)
		}
	}
	if _, err := db.Exec("CREATE INDEX IF NOT EXISTS messages_turn ON messages(turn_id, at)"); err != nil {
		return fmt.Errorf("indexing messages by turn: %w", err)
	}
	var n9 int
	if err := db.QueryRow("SELECT COUNT(*) FROM schema_version WHERE version=9").Scan(&n9); err != nil {
		return fmt.Errorf("checking message search migration: %w", err)
	}
	if n9 == 0 {
		const messageFTS = `
CREATE VIRTUAL TABLE IF NOT EXISTS message_fts USING fts5(content, content='messages', content_rowid='rowid');
CREATE TRIGGER IF NOT EXISTS messages_ai AFTER INSERT ON messages BEGIN
  INSERT INTO message_fts(rowid,content) VALUES(new.rowid,new.content);
END;
CREATE TRIGGER IF NOT EXISTS messages_ad AFTER DELETE ON messages BEGIN
  INSERT INTO message_fts(message_fts,rowid,content) VALUES('delete',old.rowid,old.content);
END;
CREATE TRIGGER IF NOT EXISTS messages_au AFTER UPDATE ON messages BEGIN
  INSERT INTO message_fts(message_fts,rowid,content) VALUES('delete',old.rowid,old.content);
  INSERT INTO message_fts(rowid,content) VALUES(new.rowid,new.content);
END;`
		if _, err := db.Exec(messageFTS); err != nil {
			return fmt.Errorf("creating message search: %w", err)
		}
		if _, err := db.Exec("INSERT INTO message_fts(message_fts) VALUES('rebuild')"); err != nil {
			return fmt.Errorf("indexing messages: %w", err)
		}
		if _, err := db.Exec("INSERT INTO schema_version(version) VALUES(9)"); err != nil {
			return fmt.Errorf("recording message search migration: %w", err)
		}
	}
	var n10 int
	if err := db.QueryRow("SELECT COUNT(*) FROM schema_version WHERE version=10").Scan(&n10); err != nil {
		return fmt.Errorf("checking trails migration: %w", err)
	}
	if n10 == 0 {
		const trails = `
CREATE TABLE IF NOT EXISTS trails (id TEXT PRIMARY KEY, title TEXT NOT NULL, kind TEXT NOT NULL,
  base_step INTEGER NOT NULL, head_step INTEGER NOT NULL, created_at INTEGER NOT NULL);`
		if _, err := db.Exec(trails); err != nil {
			return fmt.Errorf("creating trails table: %w", err)
		}
		if _, err := db.Exec("INSERT INTO schema_version(version) VALUES(10)"); err != nil {
			return fmt.Errorf("recording trails migration: %w", err)
		}
	}
	var n11 int
	if err := db.QueryRow("SELECT COUNT(*) FROM schema_version WHERE version=11").Scan(&n11); err != nil {
		return fmt.Errorf("checking usage migration: %w", err)
	}
	if n11 == 0 {
		if err := migrateVersion(db, 11, func(tx *sql.Tx) error {
			for _, column := range []string{"tokens_in", "tokens_out", "cost_usd"} {
				present, err := hasColumn(tx, "turns", column)
				if err != nil {
					return err
				}
				if present {
					continue
				}
				kind := "INTEGER"
				if column == "cost_usd" {
					kind = "REAL"
				}
				if _, err := tx.Exec("ALTER TABLE turns ADD COLUMN " + column + " " + kind); err != nil {
					return fmt.Errorf("adding usage columns: %w", err)
				}
			}
			return nil
		}); err != nil {
			return err
		}
	}
	var n12 int
	if err := db.QueryRow("SELECT COUNT(*) FROM schema_version WHERE version=12").Scan(&n12); err != nil {
		return fmt.Errorf("checking comments migration: %w", err)
	}
	if n12 == 0 {
		const comments = `
CREATE TABLE IF NOT EXISTS comments (id TEXT PRIMARY KEY, file TEXT NOT NULL, line INTEGER NOT NULL,
  body TEXT NOT NULL, turn_id TEXT REFERENCES turns(id), session_id TEXT, at INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS comments_file ON comments(file, line);`
		if _, err := db.Exec(comments); err != nil {
			return fmt.Errorf("creating comments table: %w", err)
		}
		if _, err := db.Exec("INSERT INTO schema_version(version) VALUES(12)"); err != nil {
			return fmt.Errorf("recording comments migration: %w", err)
		}
	}
	var n13 int
	if err := db.QueryRow("SELECT COUNT(*) FROM schema_version WHERE version=13").Scan(&n13); err != nil {
		return fmt.Errorf("checking causal migration: %w", err)
	}
	if n13 == 0 {
		if err := migrateVersion(db, 13, func(tx *sql.Tx) error {
			present, err := hasColumn(tx, "ops", "parent_op_id")
			if err != nil {
				return err
			}
			if !present {
				if _, err := tx.Exec("ALTER TABLE ops ADD COLUMN parent_op_id TEXT REFERENCES ops(id)"); err != nil {
					return fmt.Errorf("adding parent_op_id: %w", err)
				}
			}
			if _, err := tx.Exec("CREATE INDEX IF NOT EXISTS ops_parent ON ops(parent_op_id)"); err != nil {
				return fmt.Errorf("indexing parent ops: %w", err)
			}
			return nil
		}); err != nil {
			return err
		}
	}
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS context_snapshots (
    id TEXT PRIMARY KEY, source_step INTEGER NOT NULL, created_at INTEGER NOT NULL,
    payload TEXT NOT NULL, fingerprint TEXT NOT NULL UNIQUE);
    INSERT OR IGNORE INTO schema_version(version) VALUES(14);`); err != nil {
		return fmt.Errorf("creating companion snapshots: %w", err)
	}
	var n15 int
	if err := db.QueryRow("SELECT COUNT(*) FROM schema_version WHERE version=15").Scan(&n15); err != nil {
		return fmt.Errorf("checking rewrite migration: %w", err)
	}
	if n15 == 0 {
		// Commit rows gain what was known when the commit was observed: its
		// patch ID, the commits it rewrote and the attribution of the lines it
		// introduced. commit_rewrites keeps post-rewrite pairs locally.
		if err := migrateVersion(db, 15, func(tx *sql.Tx) error {
			for _, column := range []string{"patch_id", "rewrite_kind", "rewritten_from", "attribution"} {
				present, err := hasColumn(tx, "commits", column)
				if err != nil {
					return err
				}
				if present {
					continue
				}
				if _, err := tx.Exec("ALTER TABLE commits ADD COLUMN " + column + " TEXT"); err != nil {
					return fmt.Errorf("adding commit %s: %w", column, err)
				}
			}
			for _, statement := range []string{
				"CREATE INDEX IF NOT EXISTS commits_patch_id ON commits(patch_id)",
				`CREATE TABLE IF NOT EXISTS commit_rewrites (id TEXT PRIMARY KEY, old_sha TEXT NOT NULL,
  new_sha TEXT NOT NULL, kind TEXT NOT NULL, at INTEGER NOT NULL)`,
				"CREATE INDEX IF NOT EXISTS commit_rewrites_new ON commit_rewrites(new_sha)",
			} {
				if _, err := tx.Exec(statement); err != nil {
					return fmt.Errorf("creating rewrite history: %w", err)
				}
			}
			return nil
		}); err != nil {
			return err
		}
	}
	// Attribution hints read from other tools' Git metadata (trace import
	// --from git-ai). They are local, re-importable and not synced.
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS imported_attributions (source TEXT NOT NULL,
  commit_sha TEXT NOT NULL, path TEXT NOT NULL, start_line INTEGER NOT NULL, end_line INTEGER NOT NULL,
  contributor TEXT NOT NULL, tool TEXT NOT NULL DEFAULT '', model TEXT NOT NULL DEFAULT '',
  conversation TEXT NOT NULL DEFAULT '', imported_at INTEGER NOT NULL,
  PRIMARY KEY(source, commit_sha, path, start_line, end_line, conversation));
INSERT OR IGNORE INTO schema_version(version) VALUES(16);`); err != nil {
		return fmt.Errorf("creating imported attributions: %w", err)
	}
	// Rewind plans refer to a specific local working tree and its Git ref.
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS rewind_plans (
  safety_id TEXT PRIMARY KEY REFERENCES keyframes(id) ON DELETE CASCADE,
  target_hash TEXT NOT NULL, git_ref TEXT NOT NULL,
  pending INTEGER NOT NULL CHECK(pending IN (0,1)));
INSERT OR IGNORE INTO schema_version(version) VALUES(17);`); err != nil {
		return fmt.Errorf("creating local rewind plans: %w", err)
	}
	var n18 int
	if err := db.QueryRow("SELECT COUNT(*) FROM schema_version WHERE version=18").Scan(&n18); err != nil {
		return fmt.Errorf("checking trail metadata migration: %w", err)
	}
	if n18 == 0 {
		// A trail becomes a review unit: it carries the goal of the work and a
		// lifecycle status. The columns are additive; sync keeps copying the
		// columns it knows about.
		if err := migrateVersion(db, 18, func(tx *sql.Tx) error {
			for _, column := range []struct{ name, definition string }{
				{"goal", "TEXT NOT NULL DEFAULT ''"},
				{"status", "TEXT NOT NULL DEFAULT 'open'"},
				{"updated_at", "INTEGER NOT NULL DEFAULT 0"},
			} {
				present, err := hasColumn(tx, "trails", column.name)
				if err != nil {
					return err
				}
				if present {
					continue
				}
				if _, err := tx.Exec("ALTER TABLE trails ADD COLUMN " + column.name + " " + column.definition); err != nil {
					return fmt.Errorf("adding trail %s: %w", column.name, err)
				}
			}
			return nil
		}); err != nil {
			return err
		}
	}
	var n19 int
	if err := db.QueryRow("SELECT COUNT(*) FROM schema_version WHERE version=19").Scan(&n19); err != nil {
		return fmt.Errorf("checking trail findings migration: %w", err)
	}
	if n19 == 0 {
		// Findings attached to a trail by `trail review`. (trail_id,
		// finding_id) is the identity: a re-review updates the same row
		// instead of duplicating a finding, and its status survives.
		if err := migrateVersion(db, 19, func(tx *sql.Tx) error {
			if _, err := tx.Exec(`CREATE TABLE IF NOT EXISTS trail_findings (
  trail_id TEXT NOT NULL REFERENCES trails(id),
  finding_id TEXT NOT NULL,
  severity TEXT NOT NULL,
  summary TEXT NOT NULL,
  file TEXT,
  line INTEGER,
  status TEXT NOT NULL,
  PRIMARY KEY (trail_id, finding_id)
)`); err != nil {
				return fmt.Errorf("creating trail findings: %w", err)
			}
			return nil
		}); err != nil {
			return err
		}
	}
	var n20 int
	if err := db.QueryRow("SELECT COUNT(*) FROM schema_version WHERE version=20").Scan(&n20); err != nil {
		return fmt.Errorf("checking trail finding lifecycle migration: %w", err)
	}
	if n20 == 0 {
		// The review that recorded a finding is its evidence baseline. A
		// follow-up review can mark it addressed, and only then may its
		// GitHub thread be resolved by an explicit command.
		if err := migrateVersion(db, 20, func(tx *sql.Tx) error {
			for _, column := range []struct{ name, definition string }{
				{"review_head", "TEXT NOT NULL DEFAULT ''"},
				{"review_repository", "TEXT NOT NULL DEFAULT ''"},
				{"review_pull_number", "INTEGER NOT NULL DEFAULT 0"},
				{"addressed_head", "TEXT NOT NULL DEFAULT ''"},
				{"addressed_at", "INTEGER NOT NULL DEFAULT 0"},
			} {
				present, err := hasColumn(tx, "trail_findings", column.name)
				if err != nil {
					return err
				}
				if present {
					continue
				}
				if _, err := tx.Exec("ALTER TABLE trail_findings ADD COLUMN " + column.name + " " + column.definition); err != nil {
					return fmt.Errorf("adding trail finding %s: %w", column.name, err)
				}
			}
			return nil
		}); err != nil {
			return err
		}
	}
	var n21 int
	if err := db.QueryRow("SELECT COUNT(*) FROM schema_version WHERE version=21").Scan(&n21); err != nil {
		return fmt.Errorf("checking trail eval migration: %w", err)
	}
	if n21 == 0 {
		// Eval evidence is append-only: every run is its own row, linked to
		// the commit it measured. The gate reads the latest required row for
		// each eval name.
		if err := migrateVersion(db, 21, func(tx *sql.Tx) error {
			if _, err := tx.Exec(`CREATE TABLE IF NOT EXISTS trail_evals (
  id TEXT PRIMARY KEY,
  trail_id TEXT NOT NULL REFERENCES trails(id),
  name TEXT NOT NULL,
  status TEXT NOT NULL,
  exit_code INTEGER NOT NULL,
  duration_ms INTEGER NOT NULL,
  command TEXT NOT NULL,
  head TEXT NOT NULL DEFAULT '',
  step INTEGER NOT NULL DEFAULT 0,
  required INTEGER NOT NULL DEFAULT 1,
  created_at INTEGER NOT NULL
)`); err != nil {
				return fmt.Errorf("creating trail evals: %w", err)
			}
			if _, err := tx.Exec(`CREATE INDEX IF NOT EXISTS trail_evals_trail ON trail_evals(trail_id,name,created_at)`); err != nil {
				return fmt.Errorf("indexing trail evals: %w", err)
			}
			return nil
		}); err != nil {
			return err
		}
	}
	var n22 int
	if err := db.QueryRow("SELECT COUNT(*) FROM schema_version WHERE version=22").Scan(&n22); err != nil {
		return fmt.Errorf("checking trail finding attribution migration: %w", err)
	}
	if n22 == 0 {
		// Acceptance statistics group findings by the scoped rule that
		// governed their path and by the agent that reported them.
		if err := migrateVersion(db, 22, func(tx *sql.Tx) error {
			for _, column := range []struct{ name, definition string }{
				{"rule", "TEXT NOT NULL DEFAULT ''"},
				{"agent", "TEXT NOT NULL DEFAULT ''"},
			} {
				present, err := hasColumn(tx, "trail_findings", column.name)
				if err != nil {
					return err
				}
				if present {
					continue
				}
				if _, err := tx.Exec("ALTER TABLE trail_findings ADD COLUMN " + column.name + " " + column.definition); err != nil {
					return fmt.Errorf("adding trail finding %s: %w", column.name, err)
				}
			}
			return nil
		}); err != nil {
			return err
		}
	}
	var n23 int
	if err := db.QueryRow("SELECT COUNT(*) FROM schema_version WHERE version=23").Scan(&n23); err != nil {
		return fmt.Errorf("checking session source migration: %w", err)
	}
	if n23 == 0 {
		// Imported chat histories keep where they came from. Local sessions
		// leave it empty; the column is additive for sync and bundles.
		if err := migrateVersion(db, 23, func(tx *sql.Tx) error {
			present, err := hasColumn(tx, "sessions", "source")
			if err != nil {
				return err
			}
			if present {
				return nil
			}
			if _, err := tx.Exec("ALTER TABLE sessions ADD COLUMN source TEXT"); err != nil {
				return fmt.Errorf("adding session source: %w", err)
			}
			return nil
		}); err != nil {
			return err
		}
	}
	// The operation log is appended after every mutating local command and is
	// never synced or exported. Entries older than the retention limit are
	// removed by oplog.Trim; rows are otherwise never updated or deleted.
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS oplog (
  id TEXT PRIMARY KEY,
  at INTEGER NOT NULL,
  command TEXT NOT NULL,
  kind TEXT NOT NULL,
  summary TEXT NOT NULL,
  reversible INTEGER NOT NULL DEFAULT 0,
  recipe TEXT NOT NULL DEFAULT '',
  target_id TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS oplog_target ON oplog(target_id);
INSERT OR IGNORE INTO schema_version(version) VALUES(24);`); err != nil {
		return fmt.Errorf("creating operation log: %w", err)
	}
	var n25 int
	if err := db.QueryRow("SELECT COUNT(*) FROM schema_version WHERE version=25").Scan(&n25); err != nil {
		return fmt.Errorf("checking turn model migration: %w", err)
	}
	if n25 == 0 {
		// The model an agent reported for a turn. Empty when the agent does
		// not report one; the column is additive for sync and bundles.
		if err := migrateVersion(db, 25, func(tx *sql.Tx) error {
			present, err := hasColumn(tx, "turns", "model")
			if err != nil {
				return err
			}
			if present {
				return nil
			}
			if _, err := tx.Exec("ALTER TABLE turns ADD COLUMN model TEXT"); err != nil {
				return fmt.Errorf("adding turn model: %w", err)
			}
			return nil
		}); err != nil {
			return err
		}
	}
	// The notes ref tip each imported source was last read at, so a refresh
	// reads the notes again only after the ref moves. Local and not synced.
	ok26, err := hasSchemaVersion(db, 26)
	if err != nil {
		return fmt.Errorf("checking imported ref tips migration: %w", err)
	}
	if !ok26 {
		if err := migrateVersion(db, 26, func(tx *sql.Tx) error {
			_, err := tx.Exec(`CREATE TABLE IF NOT EXISTS imported_refs (source TEXT PRIMARY KEY,
  tip TEXT NOT NULL, imported_at INTEGER NOT NULL)`)
			return err
		}); err != nil {
			return fmt.Errorf("creating imported ref tips: %w", err)
		}
	}
	// The signature status and signer of the Trace note a hint came from.
	ok27, err := hasSchemaVersion(db, 27)
	if err != nil {
		return fmt.Errorf("checking imported note signatures migration: %w", err)
	}
	if !ok27 {
		if err := migrateVersion(db, 27, func(tx *sql.Tx) error {
			for _, column := range []string{"signature", "signer"} {
				present, err := hasColumn(tx, "imported_attributions", column)
				if err != nil {
					return err
				}
				if !present {
					if _, err := tx.Exec("ALTER TABLE imported_attributions ADD COLUMN " + column + " TEXT NOT NULL DEFAULT ''"); err != nil {
						return err
					}
				}
			}
			// Hints imported before signatures were checked are read again.
			_, err := tx.Exec(`DELETE FROM imported_refs WHERE source='trace-notes'`)
			return err
		}); err != nil {
			return fmt.Errorf("adding imported note signatures: %w", err)
		}
	}
	// The pull request commit a carried Trace note took a range from.
	ok28, err := hasSchemaVersion(db, 28)
	if err != nil {
		return fmt.Errorf("checking carried note sources migration: %w", err)
	}
	if !ok28 {
		if err := migrateVersion(db, 28, func(tx *sql.Tx) error {
			present, err := hasColumn(tx, "imported_attributions", "carried_from")
			if err != nil {
				return err
			}
			if !present {
				if _, err := tx.Exec("ALTER TABLE imported_attributions ADD COLUMN carried_from TEXT NOT NULL DEFAULT ''"); err != nil {
					return err
				}
			}
			_, err = tx.Exec(`DELETE FROM imported_refs WHERE source='trace-notes'`)
			return err
		}); err != nil {
			return fmt.Errorf("adding carried note sources: %w", err)
		}
	}
	// The one-line turn intent a Trace note can carry.
	ok29, err := hasSchemaVersion(db, 29)
	if err != nil {
		return fmt.Errorf("checking imported turn intents migration: %w", err)
	}
	if !ok29 {
		if err := migrateVersion(db, 29, func(tx *sql.Tx) error {
			present, err := hasColumn(tx, "imported_attributions", "intent")
			if err != nil {
				return err
			}
			if !present {
				if _, err := tx.Exec("ALTER TABLE imported_attributions ADD COLUMN intent TEXT NOT NULL DEFAULT ''"); err != nil {
					return err
				}
			}
			_, err = tx.Exec(`DELETE FROM imported_refs WHERE source='trace-notes'`)
			return err
		}); err != nil {
			return fmt.Errorf("adding imported turn intents: %w", err)
		}
	}
	// Cache/reasoning token usage, pricing provenance, parent session hierarchy
	// and transcript cursor entry ID (to prevent double-counting on shrink).
	var n30 int
	if err := db.QueryRow("SELECT COUNT(*) FROM schema_version WHERE version=30").Scan(&n30); err != nil {
		return fmt.Errorf("checking token/cost analytics migration: %w", err)
	}
	if n30 == 0 {
		if err := migrateVersion(db, 30, func(tx *sql.Tx) error {
			for _, col := range []struct{ table, name, def string }{
				{"turns", "cache_read_tokens", "INTEGER"},
				{"turns", "cache_write_tokens", "INTEGER"},
				{"turns", "reasoning_tokens", "INTEGER"},
				{"turns", "pricing_source", "TEXT"},
				{"sessions", "parent_session_id", "TEXT"},
				{"transcript_offsets", "last_entry_id", "TEXT NOT NULL DEFAULT ''"},
			} {
				present, err := hasColumn(tx, col.table, col.name)
				if err != nil {
					return err
				}
				if present {
					continue
				}
				if _, err := tx.Exec("ALTER TABLE " + col.table + " ADD COLUMN " + col.name + " " + col.def); err != nil {
					return fmt.Errorf("adding %s.%s: %w", col.table, col.name, err)
				}
			}
			return nil
		}); err != nil {
			return err
		}
	}
	// Structured local OpenTelemetry-compatible execution spans and parent
	// session index for hierarchical subagent trees.
	var n31 int
	if err := db.QueryRow("SELECT COUNT(*) FROM schema_version WHERE version=31").Scan(&n31); err != nil {
		return fmt.Errorf("checking spans migration: %w", err)
	}
	if n31 == 0 {
		if err := migrateVersion(db, 31, func(tx *sql.Tx) error {
			for _, stmt := range []string{
				`CREATE TABLE IF NOT EXISTS spans (
  span_id TEXT PRIMARY KEY,
  trace_id TEXT NOT NULL,
  parent_span_id TEXT NOT NULL DEFAULT '',
  session_id TEXT NOT NULL DEFAULT '',
  turn_id TEXT NOT NULL DEFAULT '',
  kind INTEGER NOT NULL DEFAULT 1,
  name TEXT NOT NULL,
  operation TEXT NOT NULL DEFAULT '',
  status_code INTEGER NOT NULL DEFAULT 0,
  start_ms INTEGER NOT NULL,
  end_ms INTEGER NOT NULL DEFAULT 0,
  attrs_json TEXT NOT NULL DEFAULT '{}'
)`,
				`CREATE INDEX IF NOT EXISTS idx_spans_session ON spans(session_id, start_ms)`,
				`CREATE INDEX IF NOT EXISTS idx_spans_trace ON spans(trace_id, start_ms)`,
				`CREATE INDEX IF NOT EXISTS idx_spans_turn ON spans(turn_id)`,
				`CREATE INDEX IF NOT EXISTS idx_sessions_parent ON sessions(parent_session_id)`,
			} {
				if _, err := tx.Exec(stmt); err != nil {
					return fmt.Errorf("creating spans schema: %w", err)
				}
			}
			return nil
		}); err != nil {
			return err
		}
	}
	// Whether an eval read exactly the committed files. Rows written before
	// this stay empty: strict verification does not accept them.
	ok32, err := hasSchemaVersion(db, 32)
	if err != nil {
		return fmt.Errorf("checking eval input state migration: %w", err)
	}
	if !ok32 {
		if err := migrateVersion(db, 32, func(tx *sql.Tx) error {
			present, err := hasColumn(tx, "trail_evals", "input_state")
			if err != nil || present {
				return err
			}
			_, err = tx.Exec("ALTER TABLE trail_evals ADD COLUMN input_state TEXT NOT NULL DEFAULT ''")
			return err
		}); err != nil {
			return fmt.Errorf("adding eval input state: %w", err)
		}
	}
	// Every hook looks up a session's turns, and the end of a turn the changes
	// made while it ran and the files that could not be stored. Rows of turns
	// are long, so a full scan is slow. Notes can say that a line is tied to a
	// turn only by when it changed.
	ok33, err := hasSchemaVersion(db, 33)
	if err != nil {
		return fmt.Errorf("checking turn index migration: %w", err)
	}
	if !ok33 {
		if err := migrateVersion(db, 33, func(tx *sql.Tx) error {
			if _, err := tx.Exec(`CREATE INDEX IF NOT EXISTS turns_session ON turns(session_id,started_at,ended_at);
				CREATE INDEX IF NOT EXISTS ops_at ON ops(at);
				CREATE INDEX IF NOT EXISTS ops_unrecorded ON ops(path,at) WHERE source='unrecorded';`); err != nil {
				return err
			}
			present, err := hasColumn(tx, "imported_attributions", "evidence")
			if err != nil || present {
				return err
			}
			_, err = tx.Exec("ALTER TABLE imported_attributions ADD COLUMN evidence TEXT NOT NULL DEFAULT ''")
			return err
		}); err != nil {
			return fmt.Errorf("adding turn indexes and note evidence: %w", err)
		}
	}
	// The results of single tests that an eval's reports gave, packed. Rows
	// without any stay empty.
	ok34, err := hasSchemaVersion(db, 34)
	if err != nil {
		return fmt.Errorf("checking eval results migration: %w", err)
	}
	if !ok34 {
		if err := migrateVersion(db, 34, func(tx *sql.Tx) error {
			present, err := hasColumn(tx, "trail_evals", "results")
			if err != nil || present {
				return err
			}
			_, err = tx.Exec("ALTER TABLE trail_evals ADD COLUMN results TEXT NOT NULL DEFAULT ''")
			return err
		}); err != nil {
			return fmt.Errorf("adding eval results: %w", err)
		}
	}
	// Review evidence that a team can share, and why and at which commit a
	// finding was closed.
	ok35, err := hasSchemaVersion(db, 35)
	if err != nil {
		return fmt.Errorf("checking shared evidence migration: %w", err)
	}
	if !ok35 {
		if err := migrateVersion(db, 35, addEvidence); err != nil {
			return fmt.Errorf("adding shared evidence: %w", err)
		}
	}
	return nil
}
