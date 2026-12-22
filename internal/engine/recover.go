package engine

import (
	"database/sql"
	"errors"
	"fmt"

	"github.com/UseTrace-SI/trace-cli/internal/adapters"
	"github.com/UseTrace-SI/trace-cli/internal/event"
	"github.com/UseTrace-SI/trace-cli/internal/id"
	"github.com/UseTrace-SI/trace-cli/internal/pricing"
	"github.com/UseTrace-SI/trace-cli/internal/store"
)

// toolTurn returns the turn a tool call belongs to, or sql.ErrNoRows. A call
// that comes without one opens a turn: its start was lost, and dropping the
// call would credit the agent's edits to a person.
func (e *Engine) toolTurn(ev event.Event) (string, error) {
	if ev.SubagentID != "" {
		return e.subagentTurn(ev)
	}
	tid, err := e.openTurn(ev)
	if err != sql.ErrNoRows || ev.ToolName == "" {
		return tid, err
	}
	var ended int64
	err = e.DB.QueryRow(`SELECT COALESCE(MAX(t.ended_at),0) FROM sessions s JOIN turns t ON t.session_id=s.id
		WHERE s.agent=? AND s.agent_sid=? AND s.worktree=?`, ev.Agent, ev.AgentSessionID, e.Root).Scan(&ended)
	if err != nil {
		return "", fmt.Errorf("finding the session's last turn: %w", err)
	}
	if ev.AgentSessionID == "" || ev.At <= ended+settleTime {
		return "", sql.ErrNoRows // a late report of the turn that just ended
	}
	sid, err := e.session(ev)
	if err != nil {
		return "", err
	}
	var prompt string
	if transcript, ok := transcriptReader(ev); ok {
		var known int
		if err := e.DB.QueryRow("SELECT COUNT(*) FROM transcript_offsets WHERE session_id=? AND path=?", sid, ev.TranscriptPath).Scan(&known); err != nil {
			return "", fmt.Errorf("finding transcript offset: %w", err)
		}
		// After the session's last turn the transcript shows the lost prompt.
		// In a session Trace has not seen before, everything earlier belongs
		// to turns it did not record.
		if known == 0 {
			var offset int64
			prompt, offset = transcript.TranscriptStart(ev.TranscriptPath, 0, ev.At)
			if err := e.startTranscript(sid, ev.TranscriptPath, offset); err != nil {
				return "", err
			}
		}
	}
	return e.newTurn(sid, ev, prompt, max(ended+1, ev.At-max(ev.DurationMS, 0)-settleTime))
}

// newTurn starts a turn. An empty prompt is one Trace does not know; when the
// turn ends it is taken from the agent's transcript if that has it.
func (e *Engine) newTurn(sid string, ev event.Event, prompt string, at int64) (string, error) {
	tid, err := id.New()
	if err != nil {
		return "", err
	}
	if _, err := e.DB.Exec("INSERT INTO turns(id,session_id,seq,prompt,started_at) VALUES(?,?,(SELECT COALESCE(MAX(seq),0)+1 FROM turns),?,?)", tid, sid, e.Redactor.Text(prompt), at); err != nil {
		return "", fmt.Errorf("creating turn: %w", err)
	}
	if err := e.startTurnSpan(sid, tid, ev, at); err != nil {
		return "", err
	}
	if prompt != "" {
		if err := e.recordMessage(sid, tid, "user", prompt, at); err != nil {
			return "", fmt.Errorf("recording user message: %w", err)
		}
	}
	return tid, nil
}

// setPrompt adds a prompt to an open turn: one whose start was reported
// without it, or one that got another message while its agent worked.
func (e *Engine) setPrompt(sid, tid, prompt string, at int64) error {
	if _, err := e.DB.Exec(`UPDATE turns SET prompt=CASE WHEN COALESCE(prompt,'')='' THEN ?1 ELSE prompt||char(10,10)||?1 END WHERE id=?2`, e.Redactor.Text(prompt), tid); err != nil {
		return fmt.Errorf("saving the prompt: %w", err)
	}
	if err := e.recordMessage(sid, tid, "user", prompt, at); err != nil {
		return fmt.Errorf("recording user message: %w", err)
	}
	return nil
}

// isAgentTurn reports whether an open turn is the one its agent calls id.
func (e *Engine) isAgentTurn(tid, id string) (bool, error) {
	known, err := e.agentTurnID(tid)
	return id != "" && known == id, err
}

// endsEarlierTurn reports whether the end of a turn is not that of the open
// one, but of one before it.
func (e *Engine) endsEarlierTurn(tid string, ev event.Event) (bool, error) {
	known, err := e.agentTurnID(tid)
	if err != nil {
		return false, err
	}
	if ev.AgentTurnID != "" && known != "" {
		return ev.AgentTurnID != known, nil
	}
	var startedAt int64
	if err := e.DB.QueryRow("SELECT started_at FROM turns WHERE id=?", tid).Scan(&startedAt); err != nil {
		return false, fmt.Errorf("finding the start of the open turn: %w", err)
	}
	return ev.At < startedAt, nil
}

// agentTurnID is what the agent itself calls an open turn, or "".
func (e *Engine) agentTurnID(tid string) (string, error) {
	var id string
	err := e.DB.QueryRow(`SELECT COALESCE(MAX(json_extract(attrs_json,'$."`+agentTurnAttr+`"')),'') FROM spans WHERE turn_id=? AND operation='chat'`, tid).Scan(&id)
	if err != nil {
		return "", fmt.Errorf("finding the agent's turn: %w", err)
	}
	return id, nil
}

// addMessage adds what the user wrote while the agent worked to its turn, once
// if both a hook and the session file report it.
func (e *Engine) addMessage(sid, tid string, ev event.Event) error {
	var known bool
	if err := e.DB.QueryRow("SELECT EXISTS(SELECT 1 FROM messages WHERE turn_id=? AND role='user' AND content=? AND at>=?)",
		tid, e.Redactor.Text(ev.Prompt), ev.At-sameReport).Scan(&known); err != nil {
		return fmt.Errorf("finding a repeated message: %w", err)
	}
	if known {
		return nil
	}
	return e.setPrompt(sid, tid, ev.Prompt, ev.At)
}

// transcriptOffset is where the part of a transcript ends that belongs to the
// session's earlier turns.
func (e *Engine) transcriptOffset(sid, path string) (offset int64, err error) {
	err = e.DB.QueryRow("SELECT offset FROM transcript_offsets WHERE session_id=? AND path=?", sid, path).Scan(&offset)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return 0, fmt.Errorf("finding transcript offset: %w", err)
	}
	return offset, nil
}

// startTranscript remembers where the session's transcript continues, so that
// the turn reads only its own part of it.
func (e *Engine) startTranscript(sid, path string, offset int64) error {
	if _, err := e.DB.Exec(`INSERT INTO transcript_offsets(session_id,path,offset,last_entry_id) VALUES(?,?,?,'')
		ON CONFLICT(session_id) DO UPDATE SET path=excluded.path,offset=excluded.offset,
		last_entry_id=CASE WHEN transcript_offsets.path=excluded.path THEN transcript_offsets.last_entry_id ELSE '' END`, sid, path, offset); err != nil {
		return fmt.Errorf("recording transcript offset: %w", err)
	}
	return nil
}

// recoverFinishedTurn records a turn whose end is the first Trace hears of it,
// when the agent's transcript shows the request. It reports whether it did.
func (e *Engine) recoverFinishedTurn(ev event.Event) (bool, error) {
	transcript, ok := transcriptReader(ev)
	if !ok || ev.AgentSessionID == "" || ev.SubagentID != "" {
		return false, nil
	}
	var sid, path string
	var offset int64
	err := e.DB.QueryRow(`SELECT s.id,o.path,o.offset FROM sessions s JOIN transcript_offsets o ON o.session_id=s.id
		WHERE s.agent=? AND s.agent_sid=? AND s.worktree=? ORDER BY s.started_at DESC LIMIT 1`, ev.Agent, ev.AgentSessionID, e.Root).Scan(&sid, &path, &offset)
	if errors.Is(err, sql.ErrNoRows) || err == nil && path != ev.TranscriptPath {
		return false, nil // nothing says where this turn begins
	}
	if err != nil {
		return false, fmt.Errorf("finding transcript offset: %w", err)
	}
	turn, _ := transcript.ReadTranscript(ev.TranscriptPath, offset, ev.At, e.Root)
	if turn.Prompt == "" || turn.PromptAt == 0 || turn.PromptAt > ev.At {
		return false, nil
	}
	var recorded bool
	if err := e.DB.QueryRow("SELECT EXISTS(SELECT 1 FROM turns WHERE session_id=? AND ended_at>=?)", sid, turn.PromptAt).Scan(&recorded); err != nil {
		return false, fmt.Errorf("finding the turn of a transcript: %w", err)
	}
	if recorded {
		return false, nil // its end was reported twice
	}
	if _, err := e.session(ev); err != nil {
		return false, err
	}
	_, err = e.newTurn(sid, ev, turn.Prompt, turn.PromptAt)
	return err == nil, err
}

// subagentStarted notes which turn a subagent works for.
func (e *Engine) subagentStarted(child string, ev event.Event) error {
	parent := ev
	parent.AgentSessionID = ev.ParentSessionID
	tid, err := e.openTurn(parent)
	if err == sql.ErrNoRows {
		return nil
	}
	if err != nil {
		return fmt.Errorf("finding the turn that started a subagent: %w", err)
	}
	if e.startedBy == nil {
		e.startedBy = map[string]string{}
	}
	e.startedBy[child] = tid
	return nil
}

// openSubagents returns an event for each unfinished subagent of a session.
func (e *Engine) openSubagents(parent event.Event) ([]event.Event, error) {
	prefix := parent.AgentSessionID + ":"
	rows, err := e.DB.Query(`SELECT agent_sid FROM sessions WHERE agent=? AND worktree=? AND ended_at IS NULL
		AND substr(agent_sid,1,?)=? ORDER BY started_at`, parent.Agent, e.Root, len(prefix), prefix)
	if err != nil {
		return nil, fmt.Errorf("finding subagents: %w", err)
	}
	defer rows.Close()
	var children []event.Event
	for rows.Next() {
		child := event.Event{Kind: event.SessionEnd, Agent: parent.Agent, ParentSessionID: parent.AgentSessionID, Worktree: parent.Worktree, At: parent.At}
		if err := rows.Scan(&child.AgentSessionID); err != nil {
			return nil, fmt.Errorf("reading subagents: %w", err)
		}
		child.SubagentID = child.AgentSessionID[len(prefix):]
		children = append(children, child)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("reading subagents: %w", err)
	}
	return children, nil
}

type subagent struct {
	session string // its own session, "" when its start was not reported
	turn    string // the turn it works for
	open    bool   // that turn is still running
}

func (e *Engine) findSubagent(ev event.Event) (subagent, error) {
	var a subagent
	var startedAt int64
	var parent string
	err := e.DB.QueryRow(`SELECT id,started_at,COALESCE(parent_session_id,'') FROM sessions WHERE agent=? AND agent_sid=? AND worktree=?
		ORDER BY started_at DESC LIMIT 1`, ev.Agent, subagentSession(ev), e.Root).Scan(&a.session, &startedAt, &parent)
	if err == sql.ErrNoRows {
		return a, nil
	}
	if err != nil {
		return a, fmt.Errorf("finding subagent session: %w", err)
	}
	if turn := e.startedBy[a.session]; turn != "" {
		err = e.DB.QueryRow("SELECT id,ended_at IS NULL FROM turns WHERE id=?", turn).Scan(&a.turn, &a.open)
	} else {
		// After a restart the turn that was running when it started has to do.
		err = e.DB.QueryRow(`SELECT id,ended_at IS NULL FROM turns WHERE session_id=? AND started_at<=?
			ORDER BY started_at DESC LIMIT 1`, parent, startedAt).Scan(&a.turn, &a.open)
	}
	if err != nil && err != sql.ErrNoRows {
		return a, fmt.Errorf("finding the turn that started a subagent: %w", err)
	}
	return a, nil
}

// subagentSession is the session ID of a subagent. Its tool calls name the
// main session, its start and end its own.
func subagentSession(ev event.Event) string {
	if ev.ParentSessionID != "" {
		return ev.AgentSessionID
	}
	return ev.AgentSessionID + ":" + ev.SubagentID
}

// subagentTurn returns the turn for a subagent's tool call. Its work belongs
// to the turn that started it. A background subagent can outlive that turn;
// what it does afterwards gets a turn of its own.
func (e *Engine) subagentTurn(ev event.Event) (string, error) {
	own := ev
	own.AgentSessionID = subagentSession(ev)
	tid, err := e.openTurn(own)
	if err != sql.ErrNoRows {
		return tid, err
	}
	if ev.ToolName == "" {
		return "", sql.ErrNoRows
	}
	a, err := e.findSubagent(ev)
	if err != nil {
		return "", err
	}
	if a.open {
		return a.turn, nil
	}
	if a.session == "" {
		// Its start was not reported. The session's running turn is the only
		// one known to be possible.
		if tid, err := e.openTurn(ev); err != sql.ErrNoRows {
			return tid, err
		}
		own.ParentSessionID = ev.AgentSessionID
	}
	sid, err := e.session(own)
	if err != nil {
		return "", err
	}
	var prompt string
	if a.turn != "" {
		if err := e.DB.QueryRow("SELECT COALESCE(prompt,'') FROM turns WHERE id=?", a.turn).Scan(&prompt); err != nil {
			return "", fmt.Errorf("reading the prompt a subagent works for: %w", err)
		}
	}
	return e.newTurn(sid, own, backgroundPrompt(prompt), ev.At-max(ev.DurationMS, 0)-settleTime)
}

const backgroundPrefix = "[background subagent] "

func backgroundPrompt(prompt string) string {
	if prompt == "" {
		return ""
	}
	return backgroundPrefix + prompt
}

// subagentEnd adds what a subagent used to the turn it worked for, unless it
// has a turn of its own that finishTurn can end. It reports whether it did.
func (e *Engine) subagentEnd(ev event.Event) (bool, error) {
	if _, err := e.openTurn(ev); err != sql.ErrNoRows {
		return false, err
	}
	a, err := e.findSubagent(ev)
	if err != nil || a.turn == "" {
		return false, err
	}
	used := adapters.TranscriptTurn{Model: ev.Model, TokensIn: ev.TokensIn, TokensOut: ev.TokensOut, CostUSD: ev.CostUSD,
		CacheReadTokens: ev.CacheReadTokens, CacheWriteTokens: ev.CacheWriteTokens, ReasoningTokens: ev.ReasoningTokens}
	var next int64
	if transcript, ok := transcriptReader(ev); ok {
		// A subagent can be resumed and stop again: read only what is new.
		var offset int64
		var path string
		if err := e.DB.QueryRow("SELECT path,offset FROM transcript_offsets WHERE session_id=?", a.session).Scan(&path, &offset); err != nil && err != sql.ErrNoRows {
			return false, fmt.Errorf("finding subagent transcript offset: %w", err)
		}
		if path != ev.TranscriptPath {
			offset = 0
		}
		if used, next = transcript.ReadTranscript(ev.TranscriptPath, offset, 0, e.Root); next == offset {
			return true, nil
		}
	} else if used.TokensIn+used.TokensOut+used.CacheReadTokens+used.CacheWriteTokens == 0 && used.CostUSD == 0 {
		return false, nil
	}
	cost, source := used.CostUSD, pricing.SourceReported
	if cost == 0 {
		source = ""
		if estimate, from, ok := pricing.Estimate(e.Root, event.CleanModel(used.Model), pricing.Usage{InputTokens: used.TokensIn, OutputTokens: used.TokensOut,
			CacheReadTokens: used.CacheReadTokens, CacheWriteTokens: used.CacheWriteTokens, ReasoningTokens: used.ReasoningTokens}); ok {
			cost, source = estimate, from
		}
	}
	tx, err := e.DB.Begin()
	if err != nil {
		return false, fmt.Errorf("beginning subagent usage: %w", err)
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`UPDATE turns SET tokens_in=COALESCE(tokens_in,0)+?,tokens_out=COALESCE(tokens_out,0)+?,
		cache_read_tokens=COALESCE(cache_read_tokens,0)+?,cache_write_tokens=COALESCE(cache_write_tokens,0)+?,
		reasoning_tokens=COALESCE(reasoning_tokens,0)+?,cost_usd=COALESCE(cost_usd,0)+?,
		pricing_source=COALESCE(NULLIF(pricing_source,''),NULLIF(?,'')) WHERE id=?`,
		used.TokensIn, used.TokensOut, used.CacheReadTokens, used.CacheWriteTokens, used.ReasoningTokens, cost, source, a.turn); err != nil {
		return false, fmt.Errorf("adding subagent usage: %w", err)
	}
	if next > 0 {
		if _, err := tx.Exec(`INSERT INTO transcript_offsets(session_id,path,offset,last_entry_id) VALUES(?,?,?,'')
			ON CONFLICT(session_id) DO UPDATE SET path=excluded.path,offset=excluded.offset`, a.session, ev.TranscriptPath, next); err != nil {
			return false, fmt.Errorf("saving subagent transcript offset: %w", err)
		}
	}
	if err := store.RecordUpdate(tx, "turns", a.turn); err != nil {
		return false, fmt.Errorf("recording subagent usage: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("committing subagent usage: %w", err)
	}
	return true, nil
}
