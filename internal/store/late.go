package store

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
)

// Uploads read each table in order of position and continue after the last row
// the server confirmed. An import adds rows at any position, so it records the
// lowest one of each table here, in the same transaction, and the next upload
// goes back to it.

// ImportedStream ends the name of the part of a table that holds rows whose
// IDs Trace derived from another tool's history. Those IDs sort after all the
// others, so an upload keeps a position of its own for them.
const ImportedStream = "/imported"

// IDs of such rows are at least importedFrom and below importedTo.
const (
	importedFrom = "import-"
	importedTo   = "import."
)

// ImportedID reports whether Trace derived id from another tool's history.
func ImportedID(id string) bool { return id >= importedFrom && id < importedTo }

// StreamRange is the condition on id for the rows of a stream, and the table
// they are in.
func StreamRange(stream string) (table, condition string) {
	table, imported := strings.CutSuffix(stream, ImportedStream)
	if imported {
		return table, "id>='" + importedFrom + "' AND id<'" + importedTo + "'"
	}
	return table, "(id<'" + importedFrom + "' OR id>='" + importedTo + "')"
}

// CommitPosition is where a commit is in the order commits are uploaded in.
func CommitPosition(at int64, sha string) string { return fmt.Sprintf("%020d:%s", at, sha) }

// lateSource starts the names of the entries in imported_refs.
const lateSource = "upload-from/"

// LateRows holds, for each stream, the lowest position of the rows that were
// added since an upload last looked.
type LateRows map[string]string

// Add notes a row of a table other than commits.
func (l LateRows) Add(table, id string) {
	if ImportedID(id) {
		table += ImportedStream
	}
	l.lower(table, id)
}

// AddCommit notes a commit.
func (l LateRows) AddCommit(at int64, sha string) { l.lower("commits", CommitPosition(at, sha)) }

func (l LateRows) lower(stream, position string) {
	if have, ok := l[stream]; !ok || position < have {
		l[stream] = position
	}
}

// Record saves l in the transaction that adds the rows.
func (l LateRows) Record(ctx context.Context, tx *sql.Tx) error {
	for stream, position := range l {
		if _, err := tx.ExecContext(ctx, `INSERT INTO imported_refs(source,tip,imported_at) VALUES(?,?,0)
			ON CONFLICT(source) DO UPDATE SET tip=min(tip,excluded.tip)`, lateSource+stream, position); err != nil {
			return fmt.Errorf("noting imported rows for the next upload: %w", err)
		}
	}
	return nil
}

// ReadLateRows reads what was recorded.
func ReadLateRows(ctx context.Context, db *sql.DB) (LateRows, error) {
	rows, err := db.QueryContext(ctx, "SELECT source,tip FROM imported_refs WHERE substr(source,1,?)=?", len(lateSource), lateSource)
	if err != nil {
		return nil, fmt.Errorf("reading imported rows to upload: %w", err)
	}
	defer rows.Close()
	late := LateRows{}
	for rows.Next() {
		var source, position string
		if err := rows.Scan(&source, &position); err != nil {
			return nil, err
		}
		late[strings.TrimPrefix(source, lateSource)] = position
	}
	return late, rows.Err()
}

// Clear forgets l once an upload saved that it went back to it. An import that
// ended meanwhile either lowered the position, which then stays recorded, or
// added rows above it, which the upload has yet to reach.
func (l LateRows) Clear(ctx context.Context, db *sql.DB) error {
	for stream, position := range l {
		if _, err := db.ExecContext(ctx, "DELETE FROM imported_refs WHERE source=? AND tip=?", lateSource+stream, position); err != nil {
			return fmt.Errorf("clearing imported rows to upload: %w", err)
		}
	}
	return nil
}
