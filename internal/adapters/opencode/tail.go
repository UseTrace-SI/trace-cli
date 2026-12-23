package opencode

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"

	"github.com/UseTrace-SI/trace-cli/internal/event"
	"github.com/UseTrace-SI/trace-cli/internal/platform"
)

// pollCursor retains fingerprints in an overlap window to tolerate updates
// committed out of timestamp order, including within the same millisecond.
type pollCursor struct {
	updated int64
	seen    map[string]seenPart
	// v2 is OpenCode 2.x's layout (session_v2, session_message, session_part).
	v2        bool
	hasParent bool
	// failed counts how often a part could not be recorded.
	failed map[string]int
}

// maxAttempts is how often a part is tried before the session goes on
// without it.
const maxAttempts = 5

// Row queries return id, session, update time, JSON data, directory, role,
// optional model and optional parent session ID (?1 is the repository root,
// ?2 the cutoff). OpenCode 2.x keeps the prompt on the user message and ends a
// turn with an idle message; its parts have no id of their own and are keyed
// by message and position.
const (
	v1Rows = `SELECT p.id, p.session_id, p.time_updated, p.data, s.directory, COALESCE(json_extract(m.data,'$.role'),''), COALESCE(json_extract(m.data,'$.modelID'),''), ''
        FROM part p JOIN session s ON s.id=p.session_id LEFT JOIN message m ON m.id=p.message_id
        WHERE p.time_updated >= ?2 AND s.directory = ?1 ORDER BY p.time_updated, p.id`
	v1RowsWithParent = `SELECT p.id, p.session_id, p.time_updated, p.data, s.directory, COALESCE(json_extract(m.data,'$.role'),''), COALESCE(json_extract(m.data,'$.modelID'),''), COALESCE(s.parent_id,'')
        FROM part p JOIN session s ON s.id=p.session_id LEFT JOIN message m ON m.id=p.message_id
        WHERE p.time_updated >= ?2 AND s.directory = ?1 ORDER BY p.time_updated, p.id`
	v1Latest = `SELECT COALESCE(MAX(p.time_updated),0) FROM part p JOIN session s ON s.id=p.session_id WHERE s.directory=?1`
	v2Rows   = `SELECT * FROM (
        SELECT 'm:'||m.id AS id, m.session_id, m.time_updated, m.data, s.directory, m.type AS role, COALESCE(json_extract(m.data,'$.modelID'),'') AS model, '' AS parent_id
          FROM session_message m JOIN session_v2 s ON s.id=m.session_id
          WHERE m.type IN ('user','idle') AND m.time_updated >= ?2 AND s.directory = ?1
        UNION ALL
        SELECT 'p:'||p.message_id||':'||p.ordinal, p.session_id, p.time_updated, p.data, s.directory, '', '', ''
          FROM session_part p JOIN session_v2 s ON s.id=p.session_id
          WHERE p.time_updated >= ?2 AND s.directory = ?1)
        ORDER BY time_updated, id`
	v2RowsWithParent = `SELECT * FROM (
        SELECT 'm:'||m.id AS id, m.session_id, m.time_updated, m.data, s.directory, m.type AS role, COALESCE(json_extract(m.data,'$.modelID'),'') AS model, COALESCE(s.parent_id,'') AS parent_id
          FROM session_message m JOIN session_v2 s ON s.id=m.session_id
          WHERE m.type IN ('user','idle') AND m.time_updated >= ?2 AND s.directory = ?1
        UNION ALL
        SELECT 'p:'||p.message_id||':'||p.ordinal, p.session_id, p.time_updated, p.data, s.directory, '', '', COALESCE(s.parent_id,'')
          FROM session_part p JOIN session_v2 s ON s.id=p.session_id
          WHERE p.time_updated >= ?2 AND s.directory = ?1)
        ORDER BY time_updated, id`
	v2Latest = `SELECT MAX(
        COALESCE((SELECT MAX(m.time_updated) FROM session_message m JOIN session_v2 s ON s.id=m.session_id WHERE s.directory=?1),0),
        COALESCE((SELECT MAX(p.time_updated) FROM session_part p JOIN session_v2 s ON s.id=p.session_id WHERE s.directory=?1),0))`
)

func (c *pollCursor) queries() (rows, latest string) {
	if c.v2 {
		if c.hasParent {
			return v2RowsWithParent, v2Latest
		}
		return v2Rows, v2Latest
	}
	if c.hasParent {
		return v1RowsWithParent, v1Latest
	}
	return v1Rows, v1Latest
}

// fromV2 rewrites an OpenCode 2.x record into the 1.x part shape poll reads.
// Its tool paths may be relative to the repository root.
func fromV2(id, role, root string, d map[string]any) (map[string]any, string) {
	if strings.HasPrefix(id, "m:") {
		switch role {
		case "user":
			return map[string]any{"type": "text", "text": d["text"]}, "user"
		case "idle":
			return map[string]any{"type": "step-finish", "reason": "stop"}, ""
		}
		return map[string]any{}, ""
	}
	if d["type"] == "tool" {
		if _, ok := d["tool"]; !ok {
			d["tool"] = d["name"]
		}
		if d["tool"] == "shell" {
			d["tool"] = "bash"
		}
		if state, ok := d["state"].(map[string]any); ok {
			if input, ok := state["input"].(map[string]any); ok {
				if _, ok := input["filePath"]; !ok {
					if path, ok := input["path"].(string); ok && path != "" && !filepath.IsAbs(path) {
						input["filePath"] = filepath.Join(root, path)
					} else {
						input["filePath"] = input["path"]
					}
				}
			}
		}
	}
	return d, ""
}

type seenPart struct {
	updated int64
	hash    [32]byte
}

const overlapMillis = int64(time.Minute / time.Millisecond)

func (c *pollCursor) cutoff() int64 {
	if c.updated <= overlapMillis {
		return 0
	}
	return c.updated - overlapMillis
}

// Run reads OpenCode's session database until ctx ends.
func Run(ctx context.Context, root, dbPath string, logger *slog.Logger, process func(event.Event) error) error {
	if dbPath == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return fmt.Errorf("resolving home: %w", err)
		}
		data := os.Getenv("XDG_DATA_HOME")
		if data == "" {
			data = filepath.Join(home, ".local", "share")
		}
		if !filepath.IsAbs(data) {
			return fmt.Errorf("XDG_DATA_HOME must be absolute")
		}
		dbPath = filepath.Join(data, "opencode", "opencode.db")
	}
	if !filepath.IsAbs(dbPath) {
		return fmt.Errorf("OpenCode database path must be absolute")
	}
	for {
		info, err := os.Stat(dbPath)
		if err == nil {
			if !info.Mode().IsRegular() {
				return fmt.Errorf("OpenCode database is not a regular file")
			}
			break
		}
		if !os.IsNotExist(err) {
			return fmt.Errorf("checking OpenCode database: %w", err)
		}
		timer := time.NewTimer(time.Second)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil
		case <-timer.C:
		}
	}
	db, err := sql.Open("sqlite", platform.FileURI(dbPath, "mode=ro"))
	if err != nil {
		return fmt.Errorf("opening OpenCode db: %w", err)
	}
	defer db.Close()

	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	var cursor pollCursor
	// A problem that lasts would fill the log, so each is reported once until
	// a poll succeeds.
	var reported string
	report := func(err error) {
		if err == nil {
			reported = ""
		} else if ctx.Err() == nil && logger != nil && err.Error() != reported {
			reported = err.Error()
			logger.Warn("reading OpenCode sessions failed; will retry", "error", err)
		}
	}
	// Database files can appear before OpenCode's migrations finish. Retry
	// initialization until the required schema is available or we stop.
	for {
		err := initializeCursor(ctx, db, root, &cursor)
		report(err)
		if err == nil {
			break
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			report(poll(ctx, db, root, &cursor, process))
		}
	}
}

func initializeCursor(ctx context.Context, db *sql.DB, root string, cursor *pollCursor) error {
	// Use a read transaction so the high-water mark and fingerprints describe
	// the same snapshot. Other repositories must not move this cursor forward.
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return fmt.Errorf("starting OpenCode cursor: %w", err)
	}
	defer tx.Rollback()
	var start pollCursor
	var tables int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_master WHERE type='table' AND name='session_v2'`).Scan(&tables); err != nil {
		return fmt.Errorf("detecting OpenCode schema: %w", err)
	}
	start.v2 = tables > 0
	sessionTable := "session"
	if start.v2 {
		sessionTable = "session_v2"
	}
	var parentCols int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM pragma_table_info('`+sessionTable+`') WHERE name='parent_id'`).Scan(&parentCols); err == nil {
		start.hasParent = parentCols > 0
	}
	rowsQuery, latestQuery := start.queries()
	if err := tx.QueryRowContext(ctx, latestQuery, root).Scan(&start.updated); err != nil {
		return fmt.Errorf("finding latest OpenCode part: %w", err)
	}
	start.seen = make(map[string]seenPart)
	rows, err := tx.QueryContext(ctx, rowsQuery, root, start.cutoff())
	if err != nil {
		return fmt.Errorf("reading OpenCode starting cursor: %w", err)
	}
	for rows.Next() {
		var id, session, data, dir, role, model, parentID string
		var updated int64
		if err := rows.Scan(&id, &session, &updated, &data, &dir, &role, &model, &parentID); err != nil {
			rows.Close()
			return fmt.Errorf("reading OpenCode starting row: %w", err)
		}
		start.seen[id] = seenPart{updated, sha256.Sum256([]byte(data))}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return fmt.Errorf("reading OpenCode starting rows: %w", err)
	}
	if err := rows.Close(); err != nil {
		return fmt.Errorf("closing OpenCode starting rows: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("finishing OpenCode cursor: %w", err)
	}
	*cursor = start
	return nil
}

func poll(ctx context.Context, db *sql.DB, root string, cursor *pollCursor, process func(event.Event) error) error {
	rowsQuery, _ := cursor.queries()
	rows, err := db.QueryContext(ctx, rowsQuery, root, cursor.cutoff())
	if err != nil {
		return err
	}
	defer rows.Close()
	type row struct {
		id, sessionID, data, dir, role, model, parentID string
		timeCreated                                     int64
	}
	var collected []row
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.id, &r.sessionID, &r.timeCreated, &r.data, &r.dir, &r.role, &r.model, &r.parentID); err != nil {
			return fmt.Errorf("reading OpenCode part: %w", err)
		}
		collected = append(collected, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return fmt.Errorf("reading OpenCode parts: %w", err)
	}
	rows.Close()
	record := func(r row, d map[string]any) error {
		typ, _ := d["type"].(string)
		switch typ {
		case "text":
			// user prompt? only emit if the message role is user
			if r.role == "user" {
				text, _ := d["text"].(string)
				if text != "" {
					ev := event.Event{Kind: event.TurnStart, Agent: "opencode", AgentSessionID: r.sessionID, ParentSessionID: r.parentID, Worktree: root, At: r.timeCreated, Prompt: text}
					if err := process(ev); err != nil {
						return err
					}
				}
			}
		case "tool":
			tool, _ := d["tool"].(string)
			state, _ := d["state"].(map[string]any)
			status, _ := state["status"].(string)
			if status != "completed" {
				break
			}
			input, _ := state["input"].(map[string]any)
			path, _ := input["filePath"].(string)
			if tool == "edit" || tool == "write" {
				if path != "" {
					ev := event.Event{Kind: event.ToolEdit, Agent: "opencode", AgentSessionID: r.sessionID, Worktree: root, At: r.timeCreated, ToolName: tool, Paths: []string{path}}
					if err := process(ev); err != nil {
						return err
					}
				}
			} else if tool == "bash" {
				ev := event.Event{Kind: event.ToolEdit, Agent: "opencode", AgentSessionID: r.sessionID, Worktree: root, At: r.timeCreated, ToolName: tool}
				if err := process(ev); err != nil {
					return err
				}
			}
		case "step-finish":
			reason, _ := d["reason"].(string)
			if reason != "stop" {
				break
			}
			ev := event.Event{
				Kind:            event.TurnEnd,
				Agent:           "opencode",
				AgentSessionID:  r.sessionID,
				ParentSessionID: r.parentID,
				Worktree:        root,
				At:              r.timeCreated,
				Model:           event.CleanModel(r.model),
			}
			if m, ok := d["model"].(string); ok && ev.Model == "" {
				ev.Model = event.CleanModel(m)
			}
			if cost, ok := d["cost"].(float64); ok && cost > 0 {
				ev.CostUSD = cost
			}
			if tok, ok := d["tokens"].(map[string]any); ok {
				ev.TokensIn = int64FromAny(tok["input"])
				ev.TokensOut = int64FromAny(tok["output"])
				ev.ReasoningTokens = int64FromAny(tok["reasoning"])
				if cache, ok := tok["cache"].(map[string]any); ok {
					ev.CacheReadTokens = int64FromAny(cache["read"])
					ev.CacheWriteTokens = int64FromAny(cache["write"])
				}
			}
			if err := process(ev); err != nil {
				return err
			}
		case "reasoning":
			text, _ := d["text"].(string)
			partTime, _ := d["time"].(map[string]any)
			if text != "" && partTime["end"] != nil {
				ev := event.Event{Kind: event.TurnContext, Agent: "opencode", AgentSessionID: r.sessionID, Worktree: root, At: r.timeCreated, Text: text, ContextType: "thinking"}
				if err := process(ev); err != nil {
					return err
				}
			}
		}
		return nil
	}
	// A session waits for a part that fails, because its events have an order.
	// Others go on.
	waiting := map[string]bool{}
	var failure error
	newest, oldest := cursor.updated, int64(math.MaxInt64)
	for _, r := range collected {
		if waiting[r.sessionID] {
			oldest = min(oldest, r.timeCreated)
			continue
		}
		fingerprint := sha256.Sum256([]byte(r.data))
		if previous, ok := cursor.seen[r.id]; ok && previous.hash == fingerprint && previous.updated == r.timeCreated {
			continue
		}
		if cursor.seen == nil {
			cursor.seen = make(map[string]seenPart)
		}
		var d map[string]any
		if err := json.Unmarshal([]byte(r.data), &d); err != nil {
			cursor.seen[r.id] = seenPart{r.timeCreated, fingerprint}
			newest = max(newest, r.timeCreated)
			continue
		}
		if cursor.v2 {
			d, r.role = fromV2(r.id, r.role, root, d)
		}
		if err := record(r, d); err != nil {
			if ctx.Err() != nil {
				return err
			}
			failure = errors.Join(failure, fmt.Errorf("part %s: %w", r.id, err))
			if cursor.failed == nil {
				cursor.failed = map[string]int{}
			}
			if cursor.failed[r.id]++; cursor.failed[r.id] < maxAttempts {
				waiting[r.sessionID] = true
				oldest = min(oldest, r.timeCreated)
				continue
			}
		}
		delete(cursor.failed, r.id)
		cursor.seen[r.id] = seenPart{r.timeCreated, fingerprint}
		newest = max(newest, r.timeCreated)
	}
	// What waits must be read again.
	cursor.updated = max(cursor.updated, min(newest, oldest))
	for id, seen := range cursor.seen {
		if seen.updated < cursor.cutoff() {
			delete(cursor.seen, id)
		}
	}
	return failure
}

func int64FromAny(v any) int64 {
	switch n := v.(type) {
	case float64:
		if n > 0 {
			return int64(n)
		}
	case int64:
		if n > 0 {
			return n
		}
	}
	return 0
}
