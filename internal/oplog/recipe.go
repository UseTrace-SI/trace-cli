package oplog

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"sort"
	"strings"
)

// Recipe kinds. Rows and delete-rows are restored by this package; config,
// sync-auto and rewind are restored by the CLI, which owns those files and the
// rewind engine.
const (
	RecipeRows       = "rows"
	RecipeDeleteRows = "delete-rows"
	RecipeConfig     = "config"
	RecipeSyncAuto   = "sync-auto"
	RecipeRewind     = "rewind"
)

// Recipe is the tested inverse of one operation.
type Recipe struct {
	Type       string              `json:"type"`
	Changes    []RowChange         `json:"changes,omitempty"`
	Tables     map[string][]string `json:"tables,omitempty"`
	Key        string              `json:"key,omitempty"`
	Before     string              `json:"before,omitempty"`
	SafetyStep int64               `json:"safety_step,omitempty"`
	AutoSync   *bool               `json:"auto_sync,omitempty"`
}

// DecodeRecipe parses a stored recipe, keeping JSON numbers exact enough to
// put integer columns back as integers.
func DecodeRecipe(encoded string) (Recipe, error) {
	if encoded == "" {
		return Recipe{}, errors.New("operation has no restore recipe")
	}
	decoder := json.NewDecoder(strings.NewReader(encoded))
	decoder.UseNumber()
	var recipe Recipe
	if err := decoder.Decode(&recipe); err != nil {
		return Recipe{}, fmt.Errorf("invalid operation recipe: %w", err)
	}
	for i := range recipe.Changes {
		change := &recipe.Changes[i]
		change.KeyValues = normalizeValues(change.KeyValues)
		change.BeforeValues = normalizeValues(change.BeforeValues)
		change.AfterValues = normalizeValues(change.AfterValues)
	}
	return recipe, nil
}

// Snapshot is one row read before or after a mutation.
type Snapshot struct {
	Columns []string
	Values  []any
	Exists  bool
}

// RowChange records one row's before and after state.
type RowChange struct {
	Table         string   `json:"table"`
	Key           []string `json:"key"`
	KeyValues     []any    `json:"key_values"`
	ExistedBefore bool     `json:"existed_before"`
	BeforeColumns []string `json:"before_columns,omitempty"`
	BeforeValues  []any    `json:"before_values,omitempty"`
	ExistsAfter   bool     `json:"exists_after"`
	AfterColumns  []string `json:"after_columns,omitempty"`
	AfterValues   []any    `json:"after_values,omitempty"`
}

// restorableTables is the closed set a recipe may touch. It deliberately
// excludes tables that own content-addressed blobs or that another process
// (the daemon) may be appending to concurrently.
var restorableTables = map[string]bool{
	"sessions": true, "turns": true, "messages": true,
	"trails": true, "trail_findings": true, "trail_evals": true,
}

// Change builds a RowChange. key names the primary key columns.
func Change(table string, key []string, before, after Snapshot) RowChange {
	change := RowChange{Table: table, Key: key, ExistedBefore: before.Exists, ExistsAfter: after.Exists,
		BeforeColumns: before.Columns, BeforeValues: before.Values, AfterColumns: after.Columns, AfterValues: after.Values}
	source := after
	if !after.Exists {
		source = before
	}
	for _, column := range key {
		index := slices.Index(source.Columns, column)
		if index < 0 {
			continue
		}
		change.KeyValues = append(change.KeyValues, source.Values[index])
	}
	return change
}

// SnapshotRow reads one row by primary key. A missing row is not an error.
func SnapshotRow(ctx context.Context, q Execer, table string, key map[string]any) (Snapshot, error) {
	columns, err := tableColumns(ctx, q, table)
	if err != nil {
		return Snapshot{}, err
	}
	names := make([]string, 0, len(key))
	for name := range key {
		names = append(names, name)
	}
	sort.Strings(names)
	values := make([]any, len(names))
	for i, name := range names {
		values[i] = key[name]
	}
	return readRow(ctx, q, table, columns, names, values)
}

func tableColumns(ctx context.Context, q Execer, table string) ([]string, error) {
	if !restorableTables[table] {
		return nil, fmt.Errorf("cannot log rows of table %s", table)
	}
	rows, err := q.QueryContext(ctx, "PRAGMA table_info("+table+")")
	if err != nil {
		return nil, fmt.Errorf("reading columns of %s: %w", table, err)
	}
	defer rows.Close()
	var columns []string
	for rows.Next() {
		var cid, notNull, pk int
		var name, columnType string
		var defaultValue any
		if err := rows.Scan(&cid, &name, &columnType, &notNull, &defaultValue, &pk); err != nil {
			return nil, fmt.Errorf("reading columns of %s: %w", table, err)
		}
		columns = append(columns, name)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("reading columns of %s: %w", table, err)
	}
	return columns, nil
}

func readRow(ctx context.Context, q Execer, table string, columns, key []string, keyValues []any) (Snapshot, error) {
	for _, name := range append(append([]string{}, columns...), key...) {
		if !safeIdentifier(name) {
			return Snapshot{}, errors.New("invalid operation recipe identifier")
		}
	}
	where := make([]string, len(key))
	for i, name := range key {
		where[i] = name + "=?"
	}
	values := make([]any, len(columns))
	pointers := make([]any, len(columns))
	for i := range values {
		pointers[i] = &values[i]
	}
	snapshot := Snapshot{Columns: columns}
	err := q.QueryRowContext(ctx, "SELECT "+strings.Join(columns, ",")+" FROM "+table+" WHERE "+strings.Join(where, " AND "), keyValues...).Scan(pointers...)
	if errors.Is(err, sql.ErrNoRows) {
		return snapshot, nil
	}
	if err != nil {
		return Snapshot{}, fmt.Errorf("reading %s row: %w", table, err)
	}
	snapshot.Exists, snapshot.Values = true, values
	return snapshot, nil
}

// RestoreRows puts each recorded row back. Before writing, it checks that the
// row still looks like it did after the operation, so restoring an old entry
// cannot silently overwrite newer work.
func RestoreRows(ctx context.Context, tx *sql.Tx, changes []RowChange) error {
	for _, change := range changes {
		if !restorableTables[change.Table] || len(change.Key) == 0 || len(change.Key) != len(change.KeyValues) {
			return errors.New("invalid operation recipe")
		}
		current, err := readRow(ctx, tx, change.Table, columnsFor(change), change.Key, change.KeyValues)
		if err != nil {
			return err
		}
		if current.Exists != change.ExistsAfter || (current.Exists && !reflect.DeepEqual(current.Values, change.AfterValues)) {
			return fmt.Errorf("%s row changed after that operation; refusing to restore it", change.Table)
		}
		if !change.ExistedBefore {
			where := make([]string, len(change.Key))
			for i, name := range change.Key {
				where[i] = name + "=?"
			}
			if _, err := tx.ExecContext(ctx, "DELETE FROM "+change.Table+" WHERE "+strings.Join(where, " AND "), change.KeyValues...); err != nil {
				return fmt.Errorf("removing %s row (newer rows may reference it; undo newer operations first): %w", change.Table, err)
			}
			continue
		}
		if len(change.BeforeColumns) == 0 || len(change.BeforeColumns) != len(change.BeforeValues) {
			return errors.New("invalid operation recipe")
		}
		columns := make([]string, len(change.BeforeColumns))
		marks := make([]string, len(change.BeforeColumns))
		for i, name := range change.BeforeColumns {
			if !safeIdentifier(name) {
				return errors.New("invalid operation recipe identifier")
			}
			columns[i], marks[i] = name, "?"
		}
		if _, err := tx.ExecContext(ctx, "INSERT OR REPLACE INTO "+change.Table+"("+strings.Join(columns, ",")+") VALUES("+strings.Join(marks, ",")+")", change.BeforeValues...); err != nil {
			return fmt.Errorf("restoring %s row: %w", change.Table, err)
		}
	}
	return nil
}

// columnsFor returns the columns needed to read a changed row: the after
// snapshot when the row exists now, otherwise the before snapshot.
func columnsFor(change RowChange) []string {
	if change.ExistsAfter {
		return change.AfterColumns
	}
	if len(change.BeforeColumns) > 0 {
		return change.BeforeColumns
	}
	return change.AfterColumns
}

// DeleteRows removes rows created by an operation, in reference order
// (messages, turns, sessions).
func DeleteRows(ctx context.Context, tx *sql.Tx, tables map[string][]string) error {
	order := []string{"messages", "turns", "sessions"}
	for table := range tables {
		if !slices.Contains(order, table) {
			return fmt.Errorf("cannot remove rows of table %s", table)
		}
	}
	for _, table := range order {
		for _, rowID := range tables[table] {
			if rowID == "" || len(rowID) > 200 {
				return errors.New("invalid row ID in operation recipe")
			}
			if _, err := tx.ExecContext(ctx, "DELETE FROM "+table+" WHERE id=?", rowID); err != nil {
				return fmt.Errorf("removing imported %s row: %w", table, err)
			}
		}
	}
	return nil
}

func normalizeValues(values []any) []any {
	out := make([]any, len(values))
	for i, value := range values {
		switch v := value.(type) {
		case json.Number:
			if n, err := v.Int64(); err == nil {
				out[i] = n
			} else if f, err := v.Float64(); err == nil {
				out[i] = f
			} else {
				out[i] = string(v)
			}
		case []any:
			out[i] = normalizeValues(v)
		default:
			out[i] = value
		}
	}
	return out
}

func safeIdentifier(name string) bool {
	if name == "" || len(name) > 64 {
		return false
	}
	for i, r := range name {
		if !(r >= 'a' && r <= 'z' || r == '_' || i > 0 && r >= '0' && r <= '9') {
			return false
		}
	}
	return true
}
