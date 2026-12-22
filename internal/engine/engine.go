package engine

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/UseTrace-SI/trace-cli/internal/adapters"
	"github.com/UseTrace-SI/trace-cli/internal/attribution"
	"github.com/UseTrace-SI/trace-cli/internal/blob"
	"github.com/UseTrace-SI/trace-cli/internal/event"
	"github.com/UseTrace-SI/trace-cli/internal/gitx"
	"github.com/UseTrace-SI/trace-cli/internal/id"
	"github.com/UseTrace-SI/trace-cli/internal/manifest"
	"github.com/UseTrace-SI/trace-cli/internal/pricing"
	"github.com/UseTrace-SI/trace-cli/internal/redact"
	"github.com/UseTrace-SI/trace-cli/internal/repo"
	"github.com/UseTrace-SI/trace-cli/internal/restore"
	"github.com/UseTrace-SI/trace-cli/internal/store"
	"github.com/UseTrace-SI/trace-cli/internal/textutil"
)

type Engine struct {
	mu       sync.Mutex
	current  manifest.Manifest
	Root     string
	DB       *store.DB
	Blobs    *blob.Store
	Redactor redact.Redactor
}

func Open(root string) (*Engine, error) {
	dir := repo.TraceDir(root)
	if info, err := os.Lstat(dir); err == nil && !info.IsDir() {
		return nil, fmt.Errorf("trace state path is not a real directory")
	} else if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	db, err := store.Open(filepath.Join(dir, "trace.db"))
	if err != nil {
		return nil, err
	}
	bs, err := blob.Open(filepath.Join(dir, "objects"))
	if err != nil {
		db.Close()
		return nil, err
	}
	e := &Engine{Root: root, DB: db, Blobs: bs}
	var lastHash string
	err = db.QueryRow("SELECT manifest_hash FROM keyframes ORDER BY seq DESC LIMIT 1").Scan(&lastHash)
	if err == nil {
		e.current, err = manifest.Load(blob.Hash(lastHash), bs)
		if err != nil {
			db.Close()
			return nil, err
		}
	} else if err != sql.ErrNoRows {
		db.Close()
		return nil, fmt.Errorf("loading latest keyframe: %w", err)
	}
	return e, nil
}

func (e *Engine) Close() error { return e.DB.Close() }

func (e *Engine) Baseline() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	var n int
	if err := e.DB.QueryRow("SELECT COUNT(*) FROM keyframes WHERE seq=0").Scan(&n); err != nil {
		return fmt.Errorf("checking baseline: %w", err)
	}
	if n > 0 {
		return nil
	}
	m, err := manifest.Scan(e.Root, nil, e.Blobs)
	if err != nil {
		return err
	}
	h, err := m.Save(e.Blobs)
	if err != nil {
		return err
	}
	keyID, err := id.New()
	if err != nil {
		return err
	}
	_, err = e.DB.Exec("INSERT INTO keyframes(id,seq,manifest_hash,git_head,tag,created_at) VALUES(?,0,?,?,?,?)", keyID, h, e.head(), "baseline", time.Now().UnixMilli())
	if err != nil {
		return fmt.Errorf("saving baseline: %w", err)
	}
	e.current = m
	return nil
}

func (e *Engine) head() string {
	out, err := exec.Command("git", "-C", e.Root, "rev-parse", "HEAD").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func (e *Engine) Process(ev event.Event) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	ev = ev.Sanitized()
	switch ev.Kind {
	case event.SessionStart:
		_, err := e.session(ev)
		return err
	case event.TurnStart:
		return e.turnStart(ev)
	case event.ToolEdit:
		return e.toolEdit(ev)
	case event.FileRead:
		return e.fileRead(ev)
	case event.TurnContext:
		return e.turnContext(ev)
	case event.TurnEnd:
		return e.turnEnd(ev)
	case event.SessionEnd:
		return e.endSession(ev)
	case event.GitCommit:
		return e.gitCommit(ev)
	case event.GitRewrite:
		return e.gitRewrite(ev)
	default:
		return nil
	}
}

func markSessionEnded(tx *sql.Tx, id string, at int64) error {
	if _, err := tx.Exec("UPDATE sessions SET ended_at=? WHERE id=?", at, id); err != nil {
		return fmt.Errorf("ending session: %w", err)
	}
	if err := finishSessionSpan(tx, id, at); err != nil {
		return err
	}
	if err := store.RecordUpdate(tx, "sessions", id); err != nil {
		return fmt.Errorf("recording session end: %w", err)
	}
	return nil
}

// EndSessions marks the active session id, or every active session when id is
// empty, as ended and returns the ones it changed.
func (e *Engine) EndSessions(ctx context.Context, id string, at int64) ([]string, error) {
	ids, err := e.sessionIDs("SELECT id FROM sessions WHERE ended_at IS NULL AND (?='' OR id=?) ORDER BY started_at,id", id, id)
	if err != nil || len(ids) == 0 {
		return nil, err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, id := range ids {
		ev := event.Event{Kind: event.SessionEnd, At: at}
		if err := e.DB.QueryRowContext(ctx, "SELECT agent,COALESCE(agent_sid,'') FROM sessions WHERE id=?", id).Scan(&ev.Agent, &ev.AgentSessionID); err != nil {
			return nil, fmt.Errorf("reading session %s: %w", id, err)
		}
		if err := e.finishTurn(ev, TagInterrupted); err != nil {
			return nil, err
		}
	}
	tx, err := e.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("beginning session end: %w", err)
	}
	defer tx.Rollback()
	for _, id := range ids {
		if err := markSessionEnded(tx, id, at); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("committing session end: %w", err)
	}
	return ids, nil
}

func (e *Engine) endSession(ev event.Event) error {
	if err := e.finishTurn(ev, TagInterrupted); err != nil { // does nothing without an open turn
		return err
	}
	tx, err := e.DB.Begin()
	if err != nil {
		return fmt.Errorf("beginning session end: %w", err)
	}
	defer tx.Rollback()
	rows, err := tx.Query("SELECT id FROM sessions WHERE agent=? AND agent_sid=? AND worktree=? AND ended_at IS NULL", ev.Agent, ev.AgentSessionID, e.Root)
	if err != nil {
		return fmt.Errorf("finding open sessions: %w", err)
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return fmt.Errorf("reading open session: %w", err)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return fmt.Errorf("reading open sessions: %w", err)
	}
	rows.Close()
	for _, id := range ids {
		if err := markSessionEnded(tx, id, ev.At); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("committing session end: %w", err)
	}
	// Opt-in auto-cleanup of Trace-created worktrees on session end.
	if os.Getenv("TRACE_AUTO_CLEANUP_WORKTREES") == "1" {
		if _, err := os.Stat(filepath.Join(repo.TraceDir(e.Root), "forked-from")); err == nil {
			if gitx.IsClean(e.Root) {
				if main, err := gitx.MainRepoRoot(e.Root); err == nil && main != e.Root {
					_ = gitx.WorktreeRemove(main, e.Root, false)
				}
			}
		}
	}
	return nil
}

func (e *Engine) session(ev event.Event) (string, error) {
	parentSID := e.resolveParentSessionID(ev.ParentSessionID)
	var sid string
	err := e.DB.QueryRow("SELECT id FROM sessions WHERE agent=? AND agent_sid=? AND worktree=? AND ended_at IS NULL ORDER BY started_at DESC LIMIT 1", ev.Agent, ev.AgentSessionID, e.Root).Scan(&sid)
	if err == nil {
		if err := e.continueSession(sid, parentSID, ev); err != nil {
			return "", err
		}
		return sid, nil
	}
	if err != sql.ErrNoRows {
		return "", fmt.Errorf("finding session: %w", err)
	}
	// An ended session that sends more events, such as Codex rollout lines
	// read after its SessionEnd hook or a resumed agent session, continues
	// the same row instead of starting a duplicate one.
	err = e.DB.QueryRow("SELECT id FROM sessions WHERE agent=? AND agent_sid=? AND worktree=? AND agent_sid<>'' ORDER BY started_at DESC LIMIT 1", ev.Agent, ev.AgentSessionID, e.Root).Scan(&sid)
	if err == nil {
		if err := e.continueSession(sid, parentSID, ev); err != nil {
			return "", err
		}
		return sid, e.reopenSession(sid)
	}
	if err != sql.ErrNoRows {
		return "", fmt.Errorf("finding ended session: %w", err)
	}
	sid, err = id.New()
	if err != nil {
		return "", err
	}
	forkedFrom, readErr := os.ReadFile(filepath.Join(repo.TraceDir(e.Root), "forked-from"))
	if readErr != nil && !os.IsNotExist(readErr) {
		return "", fmt.Errorf("reading fork origin: %w", readErr)
	}
	if parentSID == sid {
		parentSID = ""
	}
	_, err = e.DB.Exec("INSERT INTO sessions(id,agent,agent_sid,worktree,started_at,forked_from,parent_session_id) VALUES(?,?,?,?,?,?,NULLIF(?,''))", sid, ev.Agent, ev.AgentSessionID, e.Root, ev.At, strings.TrimSpace(string(forkedFrom)), parentSID)
	if err != nil {
		return "", fmt.Errorf("creating session: %w", err)
	}
	if _, _, err := e.ensureSessionSpan(sid, parentSID, ev.Agent, ev.Traceparent, ev.At); err != nil {
		return "", err
	}
	return sid, nil
}

// continueSession fills in what an existing session is still missing: its
// parent, when a later event names it, and its span.
func (e *Engine) continueSession(sid, parentSID string, ev event.Event) error {
	if parentSID != "" && parentSID != sid {
		if _, err := e.DB.Exec("UPDATE sessions SET parent_session_id=? WHERE id=? AND COALESCE(parent_session_id,'')=''", parentSID, sid); err != nil {
			return fmt.Errorf("saving parent session: %w", err)
		}
	}
	_, _, err := e.ensureSessionSpan(sid, parentSID, ev.Agent, ev.Traceparent, ev.At)
	return err
}

func (e *Engine) reopenSession(sid string) error {
	tx, err := e.DB.Begin()
	if err != nil {
		return fmt.Errorf("beginning session reopen: %w", err)
	}
	defer tx.Rollback()
	if _, err := tx.Exec("UPDATE sessions SET ended_at=NULL WHERE id=?", sid); err != nil {
		return fmt.Errorf("reopening session: %w", err)
	}
	if err := store.RecordUpdate(tx, "sessions", sid); err != nil {
		return fmt.Errorf("recording session reopen: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("committing session reopen: %w", err)
	}
	return nil
}

func (e *Engine) recordMessage(sessionID, turnID, role, content string, at int64) error {
	id, err := id.New()
	if err != nil {
		return err
	}
	_, err = e.DB.Exec("INSERT INTO messages(id,session_id,turn_id,role,content,at) VALUES(?,?,?,?,?,?)",
		id, sessionID, turnID, role, e.Redactor.Text(content), at)
	return err
}

func (e *Engine) turnStart(ev event.Event) error {
	if ev.InitialTurnOnly {
		var exists int
		if err := e.DB.QueryRow(`SELECT EXISTS(SELECT 1 FROM turns t JOIN sessions s ON s.id=t.session_id
			WHERE s.agent=? AND s.agent_sid=? AND s.worktree=?)`, ev.Agent, ev.AgentSessionID, e.Root).Scan(&exists); err != nil {
			return fmt.Errorf("checking initial turn: %w", err)
		}
		if exists != 0 {
			return nil
		}
	}
	sid, err := e.session(ev)
	if err != nil {
		return err
	}
	var openPrompt string
	var openedAt int64
	err = e.DB.QueryRow("SELECT COALESCE(prompt,''),started_at FROM turns WHERE session_id=? AND ended_at IS NULL ORDER BY started_at DESC LIMIT 1", sid).Scan(&openPrompt, &openedAt)
	if err != nil && err != sql.ErrNoRows {
		return fmt.Errorf("checking open turn: %w", err)
	}
	if err == nil {
		if !isNextPrompt(openPrompt, openedAt, e.Redactor.Text(ev.Prompt), ev.At) {
			return nil
		}
		// The agent was stopped, or was given a new prompt, before it
		// reported the end of the turn. Without this the new prompt would be
		// lost and its edits credited to the old one.
		if err := e.finishTurn(ev, TagInterrupted); err != nil {
			return err
		}
	}
	tid, err := id.New()
	if err != nil {
		return err
	}
	prompt := ev.Prompt
	transcript, hasTranscript := transcriptReader(ev)
	var transcriptOffset int64
	if hasTranscript {
		var latest string
		latest, transcriptOffset = transcript.TranscriptStart(ev.TranscriptPath)
		if latest != "" {
			prompt = latest
		}
	}
	_, err = e.DB.Exec("INSERT INTO turns(id,session_id,seq,prompt,started_at) VALUES(?,?,(SELECT COALESCE(MAX(seq),0)+1 FROM turns),?,?)", tid, sid, e.Redactor.Text(prompt), ev.At)
	if err != nil {
		return fmt.Errorf("creating turn: %w", err)
	}
	if err := e.startTurnSpan(sid, tid, ev.Agent, ev.Traceparent, ev.At); err != nil {
		return err
	}
	if prompt != "" {
		if err := e.recordMessage(sid, tid, "user", prompt, ev.At); err != nil {
			return fmt.Errorf("recording user message: %w", err)
		}
	}
	if hasTranscript {
		if _, err := e.DB.Exec(`INSERT INTO transcript_offsets(session_id,path,offset,last_entry_id) VALUES(?,?,?,'')
			ON CONFLICT(session_id) DO UPDATE SET path=excluded.path,offset=excluded.offset,
			last_entry_id=CASE WHEN transcript_offsets.path=excluded.path THEN transcript_offsets.last_entry_id ELSE '' END`, sid, ev.TranscriptPath, transcriptOffset); err != nil {
			return fmt.Errorf("recording Claude transcript offset: %w", err)
		}
	}
	return nil
}

// isNextPrompt tells a new prompt from a second report of the open turn's own
// prompt, which some agents send through two hooks or a hook and a transcript.
func isNextPrompt(open string, openedAt int64, next string, at int64) bool {
	open, next = strings.Join(strings.Fields(open), " "), strings.Join(strings.Fields(next), " ")
	if open == "" || next == "" || open == next || at <= openedAt {
		return false
	}
	const sameReport = 10_000 // milliseconds
	return at-openedAt > sameReport || !strings.Contains(open, next) && !strings.Contains(next, open)
}

// transcriptReader returns the adapter that reads the transcript of the
// event's agent, when the event names a transcript.
func transcriptReader(ev event.Event) (adapters.TranscriptReader, bool) {
	if ev.TranscriptPath == "" {
		return nil, false
	}
	return transcriptAdapter(ev.Agent)
}

func transcriptAdapter(agent string) (adapters.TranscriptReader, bool) {
	a, ok := adapters.Lookup(agent)
	if !ok {
		return nil, false
	}
	reader, ok := a.(adapters.TranscriptReader)
	return reader, ok
}

func (e *Engine) openTurn(ev event.Event) (string, error) {
	var tid string
	err := e.DB.QueryRow(`SELECT t.id FROM turns t JOIN sessions s ON s.id=t.session_id
		WHERE s.agent=? AND s.agent_sid=? AND s.worktree=? AND t.ended_at IS NULL
		ORDER BY t.started_at DESC LIMIT 1`, ev.Agent, ev.AgentSessionID, e.Root).Scan(&tid)
	if err != nil {
		return "", err
	}
	return tid, nil
}

func (e *Engine) toolEdit(ev event.Event) error {
	tid, err := e.openTurn(ev)
	if err == sql.ErrNoRows {
		return nil
	}
	if err != nil {
		return fmt.Errorf("finding open turn: %w", err)
	}
	var sessionID string
	if err := e.DB.QueryRow("SELECT session_id FROM turns WHERE id=?", tid).Scan(&sessionID); err != nil {
		return fmt.Errorf("finding turn session: %w", err)
	}
	paths := ev.Paths
	if len(paths) == 0 {
		paths = []string{""}
	}
	var firstPath string
	for _, p := range paths {
		if p != "" {
			rel, err := repo.RelativePath(e.Root, p)
			if err != nil || manifest.Excluded(rel) {
				continue
			}
			p = rel
			if firstPath == "" {
				firstPath = p
			}
		}
		opID, err := id.New()
		if err != nil {
			return err
		}
		kind := "edit"
		if p != "" {
			contested, err := e.contested(p, sessionID, ev.At)
			if err != nil {
				return err
			}
			if contested {
				kind = "contested"
			}
		}
		actor := ev.Agent
		if actor == "" {
			actor = "agent"
		}
		_, err = e.DB.Exec("INSERT INTO ops(id,turn_id,session_id,path,kind,source,actor,at) VALUES(?,?,?,?,?,?,?,?)", opID, tid, sessionID, p, kind, "tool", actor, ev.At)
		if err != nil {
			return fmt.Errorf("recording tool edit: %w", err)
		}
	}
	if ev.ToolName != "" {
		if err := e.appendToolCall(tid, ev.ToolName, firstPath); err != nil {
			return err
		}
		if err := e.recordToolSpan(sessionID, tid, ev.ToolName, ev.SubagentID, "edit", len(ev.Paths), ev.At); err != nil {
			return err
		}
	}
	return nil
}

const (
	// Tool calls and read paths used to be rewritten in full on every event,
	// which was unbounded and quadratic in a long turn. Keep a bounded array
	// with an explicit overflow marker instead.
	maxTurnToolCalls = 200
	maxTurnFilesRead = 200
)

const (
	filesOverflowPrefix = "⟨overflow:"
	filesOverflowSuffix = " files omitted⟩"
)

type toolCallSummary struct {
	Name      string `json:"name"`
	Path      string `json:"path,omitempty"`
	Truncated *int   `json:"truncated,omitempty"`
}

func (e *Engine) appendToolCall(turnID, name, path string) error {
	var current string
	if err := e.DB.QueryRow("SELECT COALESCE(tool_calls,'') FROM turns WHERE id=?", turnID).Scan(&current); err != nil {
		return fmt.Errorf("reading turn tool calls: %w", err)
	}
	var calls []toolCallSummary
	if current != "" {
		if err := json.Unmarshal([]byte(current), &calls); err != nil {
			return fmt.Errorf("parsing turn tool calls: %w", err)
		}
	}
	if dropped := droppedToolCalls(calls); dropped >= 0 {
		// Keep counting the calls that no longer fit without growing the array.
		dropped++
		calls[len(calls)-1].Truncated = &dropped
	} else if len(calls) >= maxTurnToolCalls {
		dropped := 1
		calls = append(calls, toolCallSummary{Truncated: &dropped})
	} else {
		calls = append(calls, toolCallSummary{Name: e.Redactor.Text(name), Path: path})
	}
	b, err := json.Marshal(calls)
	if err != nil {
		return fmt.Errorf("encoding turn tool calls: %w", err)
	}
	if _, err := e.DB.Exec("UPDATE turns SET tool_calls=? WHERE id=?", string(b), turnID); err != nil {
		return fmt.Errorf("saving turn tool calls: %w", err)
	}
	return nil
}

func droppedToolCalls(calls []toolCallSummary) int {
	if len(calls) == 0 || calls[len(calls)-1].Truncated == nil {
		return -1
	}
	return *calls[len(calls)-1].Truncated
}

func (e *Engine) fileRead(ev event.Event) error {
	tid, err := e.openTurn(ev)
	if err == sql.ErrNoRows {
		return nil
	}
	if err != nil {
		return fmt.Errorf("finding turn for read: %w", err)
	}
	var current string
	if err := e.DB.QueryRow("SELECT COALESCE(files_read,'') FROM turns WHERE id=?", tid).Scan(&current); err != nil {
		return fmt.Errorf("reading turn read paths: %w", err)
	}
	var stored []string
	if current != "" {
		if err := json.Unmarshal([]byte(current), &stored); err != nil {
			return fmt.Errorf("parsing turn read paths: %w", err)
		}
	}
	files, overflow := splitFilesOverflow(stored)
	seen := make(map[string]bool, len(files))
	for _, path := range files {
		seen[path] = true
	}
	for _, path := range ev.Paths {
		rel, err := repo.RelativePath(e.Root, path)
		if err != nil || manifest.Excluded(rel) || seen[rel] {
			continue
		}
		if len(files)+overflow < maxTurnFilesRead {
			seen[rel] = true
			files = append(files, rel)
		} else {
			overflow++
		}
	}
	sort.Strings(files)
	if overflow > 0 {
		files = append(files, fmt.Sprintf("%s%d%s", filesOverflowPrefix, overflow, filesOverflowSuffix))
	}
	b, err := json.Marshal(files)
	if err != nil {
		return fmt.Errorf("encoding turn read paths: %w", err)
	}
	if _, err := e.DB.Exec("UPDATE turns SET files_read=? WHERE id=?", string(b), tid); err != nil {
		return fmt.Errorf("saving turn read paths: %w", err)
	}
	if ev.ToolName != "" {
		var sessionID string
		if err := e.DB.QueryRow("SELECT session_id FROM turns WHERE id=?", tid).Scan(&sessionID); err == nil {
			if err := e.recordToolSpan(sessionID, tid, ev.ToolName, ev.SubagentID, "read", len(ev.Paths), ev.At); err != nil {
				return err
			}
		}
	}
	return nil
}

func splitFilesOverflow(stored []string) (files []string, overflow int) {
	for _, path := range stored {
		if !strings.HasPrefix(path, filesOverflowPrefix) || !strings.HasSuffix(path, filesOverflowSuffix) {
			files = append(files, path)
			continue
		}
		inner := strings.TrimSuffix(strings.TrimPrefix(path, filesOverflowPrefix), filesOverflowSuffix)
		var n int
		if _, err := fmt.Sscanf(inner, "%d", &n); err == nil && n > 0 {
			overflow = n
		}
	}
	return files, overflow
}

const (
	maxTurnContext = 256 << 10
	contextOmitted = "\n\n[... earlier text omitted ...]\n\n"
)

// boundContext keeps the start and the end of a long turn's text: the start
// says what the agent set out to do and the end holds its answer.
func boundContext(text string) string {
	if len(text) <= maxTurnContext {
		return text
	}
	const head = maxTurnContext / 4
	const tail = maxTurnContext - head - len(contextOmitted)
	return textutil.TruncateBytes(text, head) + contextOmitted + strings.ToValidUTF8(text[len(text)-tail:], "")
}

func (e *Engine) turnContext(ev event.Event) error {
	if ev.Text == "" {
		return nil
	}
	tid, err := e.openTurn(ev)
	if err == sql.ErrNoRows {
		return nil
	}
	if err != nil {
		return fmt.Errorf("finding turn for context: %w", err)
	}
	var current string
	if err := e.DB.QueryRow("SELECT COALESCE(reasoning,'') FROM turns WHERE id=?", tid).Scan(&current); err != nil {
		return fmt.Errorf("reading turn context: %w", err)
	}
	label := "Assistant response"
	if ev.ContextType == "thinking" {
		label = "Thinking"
	} else if ev.ContextType == "output" {
		label = "Agent output"
	}
	if current != "" {
		current += "\n\n"
	}
	current = boundContext(current + label + ": " + e.Redactor.Text(ev.Text))
	if _, err := e.DB.Exec("UPDATE turns SET reasoning=? WHERE id=?", current, tid); err != nil {
		return fmt.Errorf("saving turn context: %w", err)
	}
	return nil
}

func (e *Engine) contested(path, sessionID string, at int64) (bool, error) {
	var count int
	err := e.DB.QueryRow(`SELECT COUNT(*) FROM ops WHERE path=? AND session_id IS NOT NULL
		AND session_id<>? AND at>=? AND at<=?`, path, sessionID, at-2000, at).Scan(&count)
	if err != nil {
		return false, fmt.Errorf("checking concurrent edits: %w", err)
	}
	return count > 0, nil
}

// Keyframe tags of a turn. An interrupted turn has no end reported by its
// agent: a new prompt came first, or the session ended. Its files are saved,
// but the agent may not have finished the work.
const (
	TagTurn        = "turn"
	TagInterrupted = "interrupted"
)

func (e *Engine) turnEnd(ev event.Event) error { return e.finishTurn(ev, TagTurn) }

func (e *Engine) finishTurn(ev event.Event, tag string) error {
	tid, err := e.openTurn(ev)
	if err == sql.ErrNoRows {
		return nil
	}
	if err != nil {
		return fmt.Errorf("finding open turn: %w", err)
	}
	var startedAt int64
	var sessionID, recordedContext, recordedPrompt, existingModel string
	if err := e.DB.QueryRow("SELECT started_at,session_id,COALESCE(reasoning,''),COALESCE(prompt,''),COALESCE(model,'') FROM turns WHERE id=?", tid).Scan(&startedAt, &sessionID, &recordedContext, &recordedPrompt, &existingModel); err != nil {
		return fmt.Errorf("finding turn timestamps: %w", err)
	}
	var reasoning, toolCalls, filesRead, transcriptPrompt string
	var writtenPaths []string
	var hasCommand bool
	var transcriptOffset int64
	var transcriptPath, lastEntryID string
	tokensIn, tokensOut := ev.TokensIn, ev.TokensOut
	cacheRead, cacheWrite, reasoningTokens := ev.CacheReadTokens, ev.CacheWriteTokens, ev.ReasoningTokens
	costUSD := ev.CostUSD
	pricingSource := ""
	if costUSD > 0 {
		pricingSource = pricing.SourceReported
	}
	model := event.CleanModel(ev.Model)
	// The transcript is a best-effort source. A missing or unreadable file never
	// prevents a turn from receiving its keyframe.
	if transcript, ok := transcriptReader(ev); ok {
		var savedPath string
		err := e.DB.QueryRow("SELECT path,offset,COALESCE(last_entry_id,'') FROM transcript_offsets WHERE session_id=?", sessionID).Scan(&savedPath, &transcriptOffset, &lastEntryID)
		if err != nil && err != sql.ErrNoRows {
			return fmt.Errorf("reading Claude transcript offset: %w", err)
		}
		transcriptPath = ev.TranscriptPath
		if savedPath != transcriptPath {
			transcriptOffset = 0
			lastEntryID = ""
		}
		var turn adapters.TranscriptTurn
		if cursorReader, ok := transcript.(adapters.CursorTranscriptReader); ok {
			turn, transcriptOffset, lastEntryID = cursorReader.ReadTranscriptCursor(transcriptPath, transcriptOffset, lastEntryID, e.Root)
		} else {
			turn, transcriptOffset = transcript.ReadTranscript(transcriptPath, transcriptOffset, e.Root)
		}
		reasoning, toolCalls, filesRead, transcriptPrompt = turn.Reasoning, turn.ToolCalls, turn.FilesRead, turn.Prompt
		writtenPaths, hasCommand = turn.WrittenPaths, turn.HasCommand
		tokensIn += turn.TokensIn
		tokensOut += turn.TokensOut
		cacheRead += turn.CacheReadTokens
		cacheWrite += turn.CacheWriteTokens
		reasoningTokens += turn.ReasoningTokens
		if costUSD == 0 && turn.CostUSD > 0 {
			costUSD = turn.CostUSD
			pricingSource = pricing.SourceReported
		}
		if m := event.CleanModel(turn.Model); m != "" {
			model = m
		}
	}
	effectiveModel := model
	if effectiveModel == "" {
		effectiveModel = existingModel
	}
	if pricingSource == "" && effectiveModel != "" {
		if est, src, ok := pricing.Estimate(e.Root, effectiveModel, pricing.Usage{
			InputTokens:      tokensIn,
			OutputTokens:     tokensOut,
			CacheReadTokens:  cacheRead,
			CacheWriteTokens: cacheWrite,
			ReasoningTokens:  reasoningTokens,
		}); ok {
			costUSD = est
			pricingSource = src
		}
	}
	if transcript, ok := transcriptAdapter(ev.Agent); ok && transcript.ResponseInReasoning() && ev.Text != "" {
		redactedText := e.Redactor.Text(ev.Text)
		if !strings.Contains(reasoning, redactedText) {
			if reasoning != "" {
				reasoning += "\n\n"
			}
			reasoning += "Assistant response: " + redactedText
		}
	}
	reasoning = mergeTurnContext(recordedContext, reasoning)
	// Edits the transcript shows but no hook reported.
	for _, path := range writtenPaths {
		var exists int
		if err := e.DB.QueryRow("SELECT COUNT(*) FROM ops WHERE turn_id=? AND source='tool' AND path=?", tid, path).Scan(&exists); err != nil {
			return fmt.Errorf("checking Antigravity tool edit: %w", err)
		}
		if exists == 0 {
			if err := e.toolEdit(event.Event{Agent: ev.Agent, AgentSessionID: ev.AgentSessionID, Paths: []string{filepath.Join(e.Root, path)}, At: ev.At}); err != nil {
				return err
			}
		}
	}
	if hasCommand {
		var exists int
		if err := e.DB.QueryRow("SELECT COUNT(*) FROM ops WHERE turn_id=? AND source='tool' AND path=''", tid).Scan(&exists); err != nil {
			return fmt.Errorf("checking Antigravity command: %w", err)
		}
		if exists == 0 {
			if err := e.toolEdit(event.Event{Agent: ev.Agent, AgentSessionID: ev.AgentSessionID, At: ev.At}); err != nil {
				return err
			}
		}
	}
	dirty, unknown, err := e.dirtyForTurn(tid)
	if err != nil {
		return err
	}
	// A watcher event proves only that one path was observed. An unknown-path
	// edit can touch other paths for which no watcher event arrived.
	forcePath := filepath.Join(repo.TraceDir(e.Root), "force-scan")
	_, forceErr := os.Stat(forcePath)
	if forceErr != nil && !os.IsNotExist(forceErr) {
		return fmt.Errorf("checking full-scan marker: %w", forceErr)
	}
	// Scan the repository, hash blobs, compute diffs/symbols, save the
	// content-addressed manifest, and query git HEAD BEFORE acquiring the
	// SQLite IMMEDIATE write lock so concurrent readers and writers never
	// stall behind filesystem or diff work.
	var approxSeq int64
	if err := e.DB.QueryRow("SELECT COALESCE(MAX(seq),0)+1 FROM keyframes").Scan(&approxSeq); err != nil {
		return fmt.Errorf("finding keyframe sequence: %w", err)
	}
	// An interrupted agent may not have reported its last edits.
	full := unknown || approxSeq%50 == 0 || forceErr == nil || tag == TagInterrupted
	m, changes, err := e.prepareChanges(dirty, full)
	if err != nil {
		return err
	}
	h, err := m.Save(e.Blobs)
	if err != nil {
		return err
	}
	gitHead := e.head()
	keyID, err := id.New()
	if err != nil {
		return err
	}
	// Ops, the turn update and the keyframe must commit together. Otherwise a
	// later failure leaves ops without a keyframe and replay duplicates them.
	tx, err := e.DB.Begin()
	if err != nil {
		return fmt.Errorf("beginning keyframe transaction: %w", err)
	}
	defer tx.Rollback()
	var seq int64
	if err := tx.QueryRow("SELECT COALESCE(MAX(seq),0)+1 FROM keyframes").Scan(&seq); err != nil {
		return fmt.Errorf("finding keyframe sequence: %w", err)
	}
	if err := e.writePreparedChanges(tx, changes, tid, sessionID, ev.Agent); err != nil {
		return err
	}
	attributed, err := tx.Query(`UPDATE ops SET turn_id=?,session_id=? WHERE turn_id IS NULL
		AND source='watcher' AND at>=? AND at<=? RETURNING id`, tid, sessionID, startedAt, ev.At)
	if err != nil {
		return fmt.Errorf("attributing queued file changes: %w", err)
	}
	var attributedIDs []string
	for attributed.Next() {
		var opID string
		if err := attributed.Scan(&opID); err != nil {
			attributed.Close()
			return fmt.Errorf("reading attributed file change: %w", err)
		}
		attributedIDs = append(attributedIDs, opID)
	}
	if err := attributed.Err(); err != nil {
		attributed.Close()
		return fmt.Errorf("reading attributed file changes: %w", err)
	}
	attributed.Close()
	if _, err := tx.Exec(`UPDATE turns SET ended_at=?,prompt=CASE WHEN COALESCE(prompt,'')='' THEN ? ELSE prompt END,
		reasoning=COALESCE(NULLIF(?,''),reasoning),tool_calls=COALESCE(NULLIF(?,''),tool_calls),
		files_read=COALESCE(NULLIF(?,''),files_read),
		tokens_in=COALESCE(tokens_in,0)+?,
		tokens_out=COALESCE(tokens_out,0)+?,
		cache_read_tokens=COALESCE(cache_read_tokens,0)+?,
		cache_write_tokens=COALESCE(cache_write_tokens,0)+?,
		reasoning_tokens=COALESCE(reasoning_tokens,0)+?,
		cost_usd=COALESCE(cost_usd,0)+?,
		pricing_source=COALESCE(NULLIF(?,''),pricing_source),
		model=COALESCE(NULLIF(?,''),model) WHERE id=?`,
		ev.At, e.Redactor.Text(transcriptPrompt), reasoning, toolCalls, filesRead,
		tokensIn, tokensOut, cacheRead, cacheWrite, reasoningTokens, costUSD, pricingSource, model, tid); err != nil {
		return fmt.Errorf("finishing turn: %w", err)
	}
	if transcriptPath != "" {
		if _, err := tx.Exec(`INSERT INTO transcript_offsets(session_id,path,offset,last_entry_id) VALUES(?,?,?,?)
			ON CONFLICT(session_id) DO UPDATE SET path=excluded.path,offset=excluded.offset,last_entry_id=excluded.last_entry_id`, sessionID, transcriptPath, transcriptOffset, lastEntryID); err != nil {
			return fmt.Errorf("saving Claude transcript offset: %w", err)
		}
	}
	if _, err := tx.Exec("INSERT INTO keyframes(id,turn_id,seq,manifest_hash,git_head,tag,created_at) VALUES(?,?,?,?,?,?,?)", keyID, tid, seq, h, gitHead, tag, ev.At); err != nil {
		return fmt.Errorf("saving keyframe: %w", err)
	}
	if err := finishTurnSpan(tx, turnSpanMeta{
		SessionID:       sessionID,
		TurnID:          tid,
		Agent:           ev.Agent,
		Model:           model,
		StartedAt:       startedAt,
		EndedAt:         ev.At,
		TokensIn:        tokensIn,
		TokensOut:       tokensOut,
		CacheRead:       cacheRead,
		CacheWrite:      cacheWrite,
		ReasoningTokens: reasoningTokens,
		CostUSD:         costUSD,
		PricingSource:   pricingSource,
		GitHead:         gitHead,
		FilesChanged:    len(changes),
	}); err != nil {
		return err
	}
	if recordedPrompt == "" && transcriptPrompt != "" {
		messageID, err := id.New()
		if err != nil {
			return fmt.Errorf("creating recovered message ID: %w", err)
		}
		if _, err := tx.Exec("INSERT INTO messages(id,session_id,turn_id,role,content,at) VALUES(?,?,?,?,?,?)", messageID, sessionID, tid, "user", e.Redactor.Text(transcriptPrompt), startedAt); err != nil {
			return fmt.Errorf("recording recovered user message: %w", err)
		}
	}
	if reasoning != "" {
		messageID, err := id.New()
		if err != nil {
			return fmt.Errorf("creating assistant message ID: %w", err)
		}
		if _, err := tx.Exec("INSERT INTO messages(id,session_id,turn_id,role,content,at) VALUES(?,?,?,?,?,?)", messageID, sessionID, tid, "assistant", e.Redactor.Text(reasoning), ev.At); err != nil {
			return fmt.Errorf("recording assistant message: %w", err)
		}
	}
	if err := store.RecordUpdate(tx, "turns", tid); err != nil {
		return fmt.Errorf("recording completed turn: %w", err)
	}
	for _, opID := range attributedIDs {
		if err := store.RecordUpdate(tx, "ops", opID); err != nil {
			return fmt.Errorf("recording attributed file change: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("committing keyframe: %w", err)
	}
	e.current = m
	if forceErr == nil {
		if err := os.Remove(forcePath); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("clearing full-scan marker: %w", err)
		}
	}
	return nil
}

func mergeTurnContext(recorded, transcript string) string {
	if recorded == "" || strings.Contains(transcript, recorded) {
		return transcript
	}
	if transcript == "" || strings.Contains(recorded, transcript) {
		return recorded
	}
	return recorded + "\n\n" + transcript
}

func (e *Engine) dirtyForTurn(turnID string) ([]string, bool, error) {
	rows, err := e.DB.Query("SELECT path FROM ops WHERE turn_id=? AND source='tool'", turnID)
	if err != nil {
		return nil, false, fmt.Errorf("finding turn edits: %w", err)
	}
	defer rows.Close()
	var paths []string
	unknown := false
	for rows.Next() {
		var path string
		if err := rows.Scan(&path); err != nil {
			return nil, false, err
		}
		if path == "" {
			unknown = true
		} else {
			paths = append(paths, path)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, false, err
	}
	return paths, unknown, nil
}

func (e *Engine) gitCommit(ev event.Event) error {
	if ev.GitSHA == "" {
		return nil
	}
	return e.recordCommit(attribution.CommitEvent{SHA: ev.GitSHA, Previous: ev.GitPrevious, Action: ev.GitAction,
		Sources: ev.GitSources, At: ev.At})
}

// recordCommit links a commit to the latest keyframe and stores what Trace
// knows about it now: its patch ID, the commits it rewrote and who wrote the
// lines it introduced. The row is immutable once written, so it is only
// described the first time the commit is seen.
func (e *Engine) recordCommit(commit attribution.CommitEvent) error {
	var exists int
	if err := e.DB.QueryRow("SELECT COUNT(*) FROM commits WHERE sha=?", commit.SHA).Scan(&exists); err != nil {
		return fmt.Errorf("checking commit: %w", err)
	}
	if exists > 0 {
		return nil
	}
	var keyID string
	if err := e.DB.QueryRow("SELECT id FROM keyframes ORDER BY seq DESC LIMIT 1").Scan(&keyID); err != nil {
		return fmt.Errorf("finding latest keyframe: %w", err)
	}
	// Attribution is best effort: a commit Git cannot describe (for example
	// one already garbage collected) is still linked.
	d, describeErr := attribution.DescribeCommit(e.DB, e.Blobs, e.Root, commit)
	if describeErr != nil {
		d = attribution.CommitDescription{}
	}
	_, err := e.DB.Exec("INSERT OR IGNORE INTO commits(sha,keyframe_id,at,patch_id,rewrite_kind,rewritten_from,attribution) VALUES(?,?,?,?,?,?,?)",
		commit.SHA, keyID, commit.At, nullable(d.PatchID), nullable(d.Kind), nullable(d.RewrittenFrom), nullable(d.Attribution))
	if err != nil {
		return fmt.Errorf("linking commit: %w", err)
	}
	return nil
}

func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// gitRewrite stores the pairs Git's post-rewrite hook reports for amend and
// rebase. A rewritten commit that no post-commit hook reported is described
// here, with the commits it replaced as its sources.
func (e *Engine) gitRewrite(ev event.Event) error {
	if len(ev.GitRewrites) == 0 {
		return nil
	}
	kind := attribution.KindRebase
	if ev.GitAction == "amend" {
		kind = attribution.KindAmend
	}
	tx, err := e.DB.Begin()
	if err != nil {
		return fmt.Errorf("beginning rewrite record: %w", err)
	}
	defer tx.Rollback()
	sources := map[string][]string{}
	var order []string
	for _, rewrite := range ev.GitRewrites {
		if rewrite.Old == rewrite.New {
			continue
		}
		if _, err := tx.Exec("INSERT OR IGNORE INTO commit_rewrites(id,old_sha,new_sha,kind,at) VALUES(?,?,?,?,?)",
			rewrite.Old+"-"+rewrite.New, rewrite.Old, rewrite.New, kind, ev.At); err != nil {
			return fmt.Errorf("recording rewrite: %w", err)
		}
		if _, ok := sources[rewrite.New]; !ok {
			order = append(order, rewrite.New)
		}
		sources[rewrite.New] = append(sources[rewrite.New], rewrite.Old)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("committing rewrite record: %w", err)
	}
	for _, sha := range order {
		if err := e.recordCommit(attribution.CommitEvent{SHA: sha, At: ev.At, RewriteKind: kind, Rewritten: sources[sha]}); err != nil {
			return err
		}
	}
	return nil
}

func (e *Engine) ManifestAt(seq int64) (manifest.Manifest, error) {
	var h string
	if err := e.DB.QueryRow("SELECT manifest_hash FROM keyframes WHERE seq=?", seq).Scan(&h); err != nil {
		return nil, fmt.Errorf("finding keyframe %d: %w", seq, err)
	}
	return manifest.Load(blob.Hash(h), e.Blobs)
}

func (e *Engine) Rewind(seq int64, glob string, dryRun bool) (int64, []string, error) {
	return e.RewindApproved(seq, glob, dryRun, nil)
}

func (e *Engine) RewindApproved(seq int64, glob string, dryRun bool, approval *RewindApproval) (int64, []string, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if !dryRun {
		lock, err := repo.LockRestore(e.Root)
		if err != nil {
			return 0, nil, err
		}
		defer lock.Close()
	}
	target, err := e.ManifestAt(seq)
	if err != nil {
		return 0, nil, err
	}
	// The restored tree is recorded as the latest keyframe; it must not claim
	// a since-excluded file that the restore leaves alone.
	target = target.WithoutExcluded()
	current, err := manifest.Scan(e.Root, nil, e.Blobs)
	if err != nil {
		return 0, nil, err
	}
	if glob != "" {
		if _, err := path.Match(glob, "test"); err != nil {
			return 0, nil, fmt.Errorf("invalid file glob: %w", err)
		}
		limited := manifest.Manifest{}
		for p, entry := range current {
			limited[p] = entry
		}
		for p := range current {
			if match, _ := path.Match(glob, p); match {
				delete(limited, p)
			}
		}
		for p, entry := range target {
			if match, _ := path.Match(glob, p); match {
				limited[p] = entry
			}
		}
		target = limited
	}
	changed := restore.Plan(current, target)
	// current becomes the safety keyframe; replacing anything it lacks would
	// make the rewind impossible to undo.
	if unsaved := uncapturedTargets(e.Root, current, changed); len(unsaved) > 0 {
		return 0, nil, fmt.Errorf("rewind would replace %s, which the undo step could not restore (ignored, excluded or not a regular file); move it aside or limit the restore with trace rewind --files", strings.Join(unsaved, ", "))
	}
	var ref string
	if approval != nil {
		if err := restore.CheckPaths(target, e.Root, changed); err != nil {
			return 0, nil, err
		}
		ref, err = e.rewindRef()
		if err != nil {
			return 0, nil, err
		}
		if err := approval.check(e.Root, ref, "rewind", seq, current, target, changed); err != nil {
			return 0, nil, err
		}
	}
	if dryRun || len(changed) == 0 {
		return 0, changed, nil
	}
	return e.applyRewind(current, target, changed, ref, "")
}

// uncapturedTargets lists planned paths where the tree holds a file that
// current does not contain: a Git-ignored or .traceignore'd file, a symlink or
// another non-regular file. Directories are left to the restore, which only
// replaces a directory once it is empty. When Lstat fails, nothing reachable
// is there to replace.
func uncapturedTargets(root string, current manifest.Manifest, changed []string) []string {
	var paths []string
	for _, rel := range changed {
		if _, captured := current[rel]; captured {
			continue
		}
		info, err := os.Lstat(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil || info.IsDir() || capturedSpelling(root, current, changed, rel, info) {
			continue
		}
		paths = append(paths, rel)
	}
	return paths
}

// capturedSpelling reports whether info is the file of a planned, captured
// path that differs from rel only in case. On case-insensitive file systems
// (the macOS default) the old name of a case-only rename resolves to it.
func capturedSpelling(root string, current manifest.Manifest, changed []string, rel string, info os.FileInfo) bool {
	for _, other := range changed {
		if _, captured := current[other]; !captured || other == rel || !strings.EqualFold(other, rel) {
			continue
		}
		if otherInfo, err := os.Lstat(filepath.Join(root, filepath.FromSlash(other))); err == nil && os.SameFile(info, otherInfo) {
			return true
		}
	}
	return false
}
