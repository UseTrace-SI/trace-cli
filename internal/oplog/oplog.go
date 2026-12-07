// Package oplog records mutating local operations in an append-only SQLite
// table so they can be inspected and, where a tested inverse exists, undone.
// It is local to one checkout: the table is not in store.HistoryTables, so it
// is never synced or exported, and it never touches Git history.
package oplog

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/UseTrace-SI/trace-cli/internal/id"
)

// DefaultRetention is how many entries are kept. Older entries are pruned
// after each append; the newest operation, and so the one trace undo targets,
// is always kept.
const DefaultRetention = 500

// ErrNothingToUndo is returned when no reversible operation is left.
var ErrNothingToUndo = errors.New("nothing to undo")

// Execer is the subset shared by *sql.DB and *sql.Tx.
type Execer interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

// Entry is one logged operation. Recipe is internal and omitted from JSON.
type Entry struct {
	ID         string `json:"id"`
	At         int64  `json:"at"`
	Command    string `json:"command"`
	Kind       string `json:"kind"`
	Summary    string `json:"summary"`
	Reversible bool   `json:"reversible"`
	TargetID   string `json:"target_id,omitempty"`
	UndoneBy   string `json:"undone_by,omitempty"`
	Recipe     string `json:"-"`
}

// Input is a new operation to append.
type Input struct {
	Command    string
	Kind       string
	Summary    string
	Reversible bool
	Recipe     any
	TargetID   string
}

// Record appends one operation and trims the log to its retention limit.
func Record(ctx context.Context, db Execer, in Input) (string, error) {
	entryID, err := id.New()
	if err != nil {
		return "", err
	}
	recipe := ""
	if in.Recipe != nil {
		encoded, err := json.Marshal(in.Recipe)
		if err != nil {
			return "", fmt.Errorf("encoding operation recipe: %w", err)
		}
		recipe = string(encoded)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO oplog(id,at,command,kind,summary,reversible,recipe,target_id)
		VALUES(?,?,?,?,?,?,?,?)`, entryID, time.Now().UnixMilli(), in.Command, in.Kind, in.Summary, in.Reversible, recipe, in.TargetID); err != nil {
		return "", fmt.Errorf("recording operation: %w", err)
	}
	if err := Trim(ctx, db, DefaultRetention); err != nil {
		return entryID, err
	}
	return entryID, nil
}

// Trim keeps the newest keep entries. It is the only deletion from the log.
func Trim(ctx context.Context, db Execer, keep int) error {
	if keep <= 0 {
		keep = DefaultRetention
	}
	if _, err := db.ExecContext(ctx, `DELETE FROM oplog WHERE id NOT IN (SELECT id FROM oplog ORDER BY id DESC LIMIT ?)`, keep); err != nil {
		return fmt.Errorf("trimming operation log: %w", err)
	}
	return nil
}

const entryColumns = `o.id,o.at,o.command,o.kind,o.summary,o.reversible,o.target_id,
	COALESCE((SELECT u.id FROM oplog u WHERE u.target_id=o.id ORDER BY u.id DESC LIMIT 1),''),o.recipe`

func scanEntry(row interface{ Scan(...any) error }) (Entry, error) {
	var e Entry
	var reversible int
	if err := row.Scan(&e.ID, &e.At, &e.Command, &e.Kind, &e.Summary, &reversible, &e.TargetID, &e.UndoneBy, &e.Recipe); err != nil {
		return Entry{}, err
	}
	e.Reversible = reversible != 0
	return e, nil
}

// List returns entries newest first.
func List(ctx context.Context, db Execer, limit int) ([]Entry, error) {
	if limit <= 0 {
		limit = 20
	}
	rows, err := db.QueryContext(ctx, "SELECT "+entryColumns+" FROM oplog o ORDER BY o.id DESC LIMIT ?", limit)
	if err != nil {
		return nil, fmt.Errorf("listing operation log: %w", err)
	}
	defer rows.Close()
	entries := []Entry{}
	for rows.Next() {
		entry, err := scanEntry(rows)
		if err != nil {
			return nil, fmt.Errorf("reading operation log: %w", err)
		}
		entries = append(entries, entry)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("reading operation log: %w", err)
	}
	return entries, nil
}

// Get returns one entry.
func Get(ctx context.Context, db Execer, entryID string) (Entry, error) {
	entry, err := scanEntry(db.QueryRowContext(ctx, "SELECT "+entryColumns+" FROM oplog o WHERE o.id=?", entryID))
	if errors.Is(err, sql.ErrNoRows) {
		return Entry{}, fmt.Errorf("operation not found: %s", entryID)
	}
	if err != nil {
		return Entry{}, fmt.Errorf("reading operation: %w", err)
	}
	return entry, nil
}

// LatestReversible returns the newest reversible operation that no undo entry
// targets yet.
func LatestReversible(ctx context.Context, db Execer) (Entry, error) {
	entry, err := scanEntry(db.QueryRowContext(ctx, "SELECT "+entryColumns+` FROM oplog o
		WHERE o.reversible=1 AND o.kind<>'undo'
		AND NOT EXISTS(SELECT 1 FROM oplog u WHERE u.target_id=o.id)
		ORDER BY o.id DESC LIMIT 1`))
	if errors.Is(err, sql.ErrNoRows) {
		return Entry{}, ErrNothingToUndo
	}
	if err != nil {
		return Entry{}, fmt.Errorf("finding the last reversible operation: %w", err)
	}
	return entry, nil
}
