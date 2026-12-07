package store

import (
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"testing"
)

func TestPortableHistoryCoversEveryColumn(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "trace.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, table := range ImportTables() {
		rows, err := db.Query("PRAGMA table_info(" + table + ")")
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for rows.Next() {
			var cid, nn, pk int
			var name, typ string
			var def any
			if err := rows.Scan(&cid, &name, &typ, &nn, &def, &pk); err != nil {
				t.Fatal(err)
			}
			got = append(got, name)
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		rows.Close()
		want := append([]string(nil), HistoryColumns[table]...)
		sort.Strings(got)
		sort.Strings(want)
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("%s recovery schema omits data: got %v want %v", table, want, got)
		}
	}
}

// Trail findings are part of a portable history, but the sync server does not
// know them yet, so they must not be uploaded.
func TestTrailFindingsTravelWithoutSync(t *testing.T) {
	if slices.Contains(HistoryTables, "trail_findings") {
		t.Fatal("trail_findings must not be uploaded before the sync payload supports it")
	}
	if !slices.Contains(LocalHistoryTables, "trail_findings") || !slices.Contains(ImportTables(), "trail_findings") {
		t.Fatal("trail_findings must travel with bundles and imports")
	}
}
