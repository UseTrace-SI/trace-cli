package oplog

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/UseTrace-SI/trace-cli/internal/store"
)

func testDB(t *testing.T) *store.DB {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "trace.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func TestRecordListLatestAndTrim(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()
	first, err := Record(ctx, db.DB, Input{Command: "one", Kind: "rows", Summary: "first", Reversible: true})
	if err != nil {
		t.Fatal(err)
	}
	second, err := Record(ctx, db.DB, Input{Command: "two", Kind: "rows", Summary: "second", Reversible: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Record(ctx, db.DB, Input{Command: "three", Kind: "sync", Summary: "not reversible"}); err != nil {
		t.Fatal(err)
	}
	entries, err := List(ctx, db.DB, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 3 || entries[0].Command != "three" || entries[1].Command != "two" || entries[2].Command != "one" {
		t.Fatalf("entries = %+v", entries)
	}
	latest, err := LatestReversible(ctx, db.DB)
	if err != nil {
		t.Fatal(err)
	}
	if latest.ID != second {
		t.Fatalf("latest = %s, want %s", latest.ID, second)
	}
	if _, err := Record(ctx, db.DB, Input{Command: "undo", Kind: "undo", Summary: "undo two", TargetID: second}); err != nil {
		t.Fatal(err)
	}
	latest, err = LatestReversible(ctx, db.DB)
	if err != nil {
		t.Fatal(err)
	}
	if latest.ID != first {
		t.Fatalf("latest after undo = %s, want %s", latest.ID, first)
	}
	undone, err := Get(ctx, db.DB, second)
	if err != nil {
		t.Fatal(err)
	}
	if undone.UndoneBy == "" {
		t.Fatal("undone entry has no undo marker")
	}
	if err := Trim(ctx, db.DB, 2); err != nil {
		t.Fatal(err)
	}
	if _, err := LatestReversible(ctx, db.DB); !errors.Is(err, ErrNothingToUndo) {
		t.Fatalf("after trim err = %v, want nothing to undo", err)
	}
}

func TestRestoreRows(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()
	if _, err := db.Exec(`INSERT INTO trails(id,title,kind,base_step,head_step,created_at,goal,status,updated_at)
		VALUES('trail-1','before','feature',0,1,10,'goal','open',10)`); err != nil {
		t.Fatal(err)
	}
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	before, err := SnapshotRow(ctx, tx, "trails", map[string]any{"id": "trail-1"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec("UPDATE trails SET title='after',status='done',updated_at=20 WHERE id='trail-1'"); err != nil {
		t.Fatal(err)
	}
	after, err := SnapshotRow(ctx, tx, "trails", map[string]any{"id": "trail-1"})
	if err != nil {
		t.Fatal(err)
	}
	encoded := Recipe{Type: RecipeRows, Changes: []RowChange{Change("trails", []string{"id"}, before, after)}}
	if _, err := Record(ctx, tx, Input{Command: "test", Kind: "rows", Summary: "update", Reversible: true, Recipe: encoded}); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	latest, err := LatestReversible(ctx, db.DB)
	if err != nil {
		t.Fatal(err)
	}
	recipe, err := DecodeRecipe(latest.Recipe)
	if err != nil {
		t.Fatal(err)
	}
	tx, err = db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if err := RestoreRows(ctx, tx, recipe.Changes); err != nil {
		t.Fatal(err)
	}
	var title, status string
	if err := tx.QueryRow("SELECT title,status FROM trails WHERE id='trail-1'").Scan(&title, &status); err != nil {
		t.Fatal(err)
	}
	if title != "before" || status != "open" {
		t.Fatalf("restored = %s/%s", title, status)
	}
	// A row changed after the operation is not silently overwritten.
	if _, err := tx.Exec("UPDATE trails SET title='newer' WHERE id='trail-1'"); err != nil {
		t.Fatal(err)
	}
	if err := RestoreRows(ctx, tx, recipe.Changes); err == nil {
		t.Fatal("restore overwrote a newer change")
	}
}

func TestRestoreInsertedRow(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	// An open transaction keeps its connection, and so the database file,
	// open past db.Close; Windows cannot then remove the temporary directory.
	defer tx.Rollback()
	before, err := SnapshotRow(ctx, tx, "trails", map[string]any{"id": "trail-2"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(`INSERT INTO trails(id,title,kind,base_step,head_step,created_at) VALUES('trail-2','t','feature',0,0,1)`); err != nil {
		t.Fatal(err)
	}
	after, err := SnapshotRow(ctx, tx, "trails", map[string]any{"id": "trail-2"})
	if err != nil {
		t.Fatal(err)
	}
	if err := RestoreRows(ctx, tx, []RowChange{Change("trails", []string{"id"}, before, after)}); err != nil {
		t.Fatal(err)
	}
	var exists int
	if err := tx.QueryRow("SELECT COUNT(*) FROM trails WHERE id='trail-2'").Scan(&exists); err != nil {
		t.Fatal(err)
	}
	if exists != 0 {
		t.Fatal("inserted row was not removed")
	}
}
