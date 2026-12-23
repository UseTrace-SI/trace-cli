package interop

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/UseTrace-SI/trace-cli/internal/redact"
	"github.com/UseTrace-SI/trace-cli/internal/store"
)

// ImportedConversation is one chat history read from another tool's local
// store, already parsed into Trace's session/turn shape. The importer assigns
// deterministic IDs, so importing the same store twice adds nothing.
type ImportedConversation struct {
	Source    string // tool name stored in sessions.source
	Ref       string // stable reference to the source file/session
	AgentSID  string // the tool's own session ID when it has one
	Title     string
	Worktree  string
	StartedAt int64
	Turns     []ImportedTurn
}

// ImportedTurn is one exchange of an imported conversation.
type ImportedTurn struct {
	Prompt    string
	Response  string
	ToolCalls []string
	FilesRead []string
	At        int64
}

// ConversationImportReport summarizes an import of other agents' histories.
type ConversationImportReport struct {
	Source   string   `json:"source"`
	Files    int      `json:"files"`
	Sessions int      `json:"sessions"`
	Turns    int      `json:"turns"`
	Messages int      `json:"messages"`
	Skipped  int      `json:"skipped"`
	Details  []string `json:"details,omitempty"`
	// Inserted lists the created rows by table so the import can be undone.
	Inserted map[string][]string `json:"-"`
}

// DerivedID returns a stable, ULID-distinct ID for an imported row. The
// lowercase prefix keeps it apart from the Crockford base32 of real ULIDs.
func DerivedID(prefix, ref string, index int) string {
	sum := sha256.Sum256([]byte(ref + "\x00" + strconv.Itoa(index)))
	return prefix + "-" + hex.EncodeToString(sum[:12])
}

const maxImportedText = 1 << 20

// boundedImportText redacts text stored from another tool and bounds it.
func boundedImportText(r redact.Redactor, text string) string {
	text = r.Text(text)
	if len(text) > maxImportedText {
		text = text[:maxImportedText]
	}
	return text
}

// ImportConversations adds parsed conversations to the local history. A
// session that was already imported (same deterministic ID) is skipped, so the
// import is idempotent. No keyframes are created: an imported chat has no
// workspace snapshot to restore.
func ImportConversations(ctx context.Context, db *sql.DB, root string, convs []ImportedConversation) (ConversationImportReport, error) {
	report := ConversationImportReport{Skipped: 0, Inserted: map[string][]string{}}
	if len(convs) > 0 {
		report.Source = convs[0].Source
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return report, fmt.Errorf("beginning import: %w", err)
	}
	defer tx.Rollback()
	var seq int64
	if err := tx.QueryRowContext(ctx, "SELECT COALESCE(MAX(seq),0) FROM turns").Scan(&seq); err != nil {
		return report, fmt.Errorf("finding turn sequence: %w", err)
	}
	r := redact.Redactor{}
	for i, conv := range convs {
		if len(conv.Turns) == 0 {
			report.Skipped++
			continue
		}
		sessionID := DerivedID("import-"+conv.Source, conv.Ref, i)
		agentSID := conv.AgentSID
		if agentSID == "" {
			agentSID = conv.Ref
		}
		agentSID = "import:" + conv.Source + ":" + agentSID
		endedAt := conv.StartedAt
		for _, turn := range conv.Turns {
			if turn.At > endedAt {
				endedAt = turn.At
			}
		}
		res, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO sessions(id,agent,agent_sid,worktree,started_at,ended_at,forked_from,source)
			VALUES(?,?,?,?,?,?,?,?)`, sessionID, conv.Source, agentSID, root, conv.StartedAt, endedAt, "", conv.Source)
		if err != nil {
			return report, fmt.Errorf("importing %s session: %w", conv.Source, err)
		}
		added, err := res.RowsAffected()
		if err != nil {
			return report, err
		}
		if added == 0 {
			report.Skipped++
			continue
		}
		report.Sessions++
		report.Inserted["sessions"] = append(report.Inserted["sessions"], sessionID)
		for j, turn := range conv.Turns {
			seq++
			turnID := DerivedID("import-turn", sessionID, j)
			prompt := boundedImportText(r, turn.Prompt)
			response := boundedImportText(r, turn.Response)
			at := turn.At
			if at == 0 {
				at = conv.StartedAt
			}
			var toolCalls, filesRead any
			if len(turn.ToolCalls) > 0 {
				calls := make([]map[string]string, 0, len(turn.ToolCalls))
				for _, name := range turn.ToolCalls {
					calls = append(calls, map[string]string{"name": boundedImportText(r, name)})
				}
				b, err := json.Marshal(calls)
				if err != nil {
					return report, fmt.Errorf("encoding imported tool calls: %w", err)
				}
				toolCalls = string(b)
			}
			if len(turn.FilesRead) > 0 {
				files := make([]string, 0, len(turn.FilesRead))
				for _, file := range turn.FilesRead {
					files = append(files, boundedImportText(r, file))
				}
				b, err := json.Marshal(files)
				if err != nil {
					return report, fmt.Errorf("encoding imported read paths: %w", err)
				}
				filesRead = string(b)
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO turns(id,session_id,seq,prompt,reasoning,tool_calls,files_read,started_at,ended_at)
				VALUES(?,?,?,?,?,?,?,?,?)`, turnID, sessionID, seq, prompt, response, toolCalls, filesRead, at, at); err != nil {
				return report, fmt.Errorf("importing %s turn: %w", conv.Source, err)
			}
			report.Turns++
			report.Inserted["turns"] = append(report.Inserted["turns"], turnID)
			for k, message := range []struct{ role, content string }{{"user", prompt}, {"assistant", response}} {
				if message.content == "" {
					continue
				}
				messageID := DerivedID("import-msg", turnID, k)
				if _, err := tx.ExecContext(ctx, `INSERT INTO messages(id,session_id,turn_id,role,content,at) VALUES(?,?,?,?,?,?)`,
					messageID, sessionID, turnID, message.role, message.content, at); err != nil {
					return report, fmt.Errorf("importing %s message: %w", conv.Source, err)
				}
				report.Messages++
				report.Inserted["messages"] = append(report.Inserted["messages"], messageID)
			}
		}
	}
	late := store.LateRows{}
	for table, ids := range report.Inserted {
		for _, id := range ids {
			late.Add(table, id)
		}
	}
	if err := late.Record(ctx, tx); err != nil {
		return report, err
	}
	if err := tx.Commit(); err != nil {
		return report, fmt.Errorf("committing imported history: %w", err)
	}
	return report, nil
}

// ImportTimestamp parses the timestamp forms the supported tools write, and
// returns 0 when none matches (an old or partial history is still imported).
func ImportTimestamp(value string) int64 {
	value = strings.TrimSpace(value)
	if value == "" {
		return 0
	}
	for _, layout := range []string{
		"2006-01-02 15:04:05", "2006-01-02 15:04:05.000000", "2006-01-02T15:04:05",
		time.RFC3339, time.RFC3339Nano,
	} {
		if t, err := time.ParseInLocation(layout, value, time.Local); err == nil {
			return t.UnixMilli()
		}
	}
	return 0
}
