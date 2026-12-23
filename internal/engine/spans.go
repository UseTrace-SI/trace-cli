package engine

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/UseTrace-SI/trace-cli/internal/event"
)

// OTLP SpanKind and StatusCode numeric values per the OTLP specification.
const (
	spanKindInternal = 1
	spanKindClient   = 3

	spanStatusUnset = 0
	spanStatusOK    = 1
)

func randomHex(nBytes int) (string, error) {
	b := make([]byte, nBytes)
	for {
		if _, err := rand.Read(b); err != nil {
			return "", fmt.Errorf("generating span id: %w", err)
		}
		nonZero := false
		for _, v := range b {
			if v != 0 {
				nonZero = true
				break
			}
		}
		if nonZero {
			return hex.EncodeToString(b), nil
		}
	}
}

func (e *Engine) resolveParentSessionID(parent string) string {
	parent = strings.TrimSpace(parent)
	if parent == "" {
		return ""
	}
	var resolved string
	if err := e.DB.QueryRow("SELECT id FROM sessions WHERE id=? LIMIT 1", parent).Scan(&resolved); err == nil {
		return resolved
	}
	if err := e.DB.QueryRow("SELECT id FROM sessions WHERE agent_sid=? AND worktree=? ORDER BY started_at DESC LIMIT 1", parent, e.Root).Scan(&resolved); err == nil {
		return resolved
	}
	return parent
}

func (e *Engine) ensureSessionSpan(sessionID, parentSessionID, agent, traceparent string, startedAt int64) (traceID, spanID string, err error) {
	err = e.DB.QueryRow(`SELECT trace_id, span_id FROM spans WHERE session_id=? AND turn_id='' AND operation='invoke_agent' ORDER BY start_ms ASC LIMIT 1`, sessionID).Scan(&traceID, &spanID)
	if err == nil {
		return traceID, spanID, nil
	}
	if err != sql.ErrNoRows {
		return "", "", fmt.Errorf("finding session span: %w", err)
	}
	var parentSpanID string
	if tpTrace, tpParent, ok := event.ParseTraceparent(traceparent); ok {
		traceID, parentSpanID = tpTrace, tpParent
	} else if parentSessionID != "" {
		var pTrace, pSpan string
		if perr := e.DB.QueryRow(`SELECT trace_id, span_id FROM spans WHERE session_id=? AND turn_id='' AND operation='invoke_agent' ORDER BY start_ms ASC LIMIT 1`, parentSessionID).Scan(&pTrace, &pSpan); perr == nil {
			traceID, parentSpanID = pTrace, pSpan
		}
	}
	if traceID == "" {
		traceID, err = randomHex(16)
		if err != nil {
			return "", "", err
		}
	}
	spanID, err = randomHex(8)
	if err != nil {
		return "", "", err
	}
	name := "invoke_agent"
	if agent != "" {
		name += " " + agent
	}
	attrs := map[string]any{
		"gen_ai.operation.name":  "invoke_agent",
		"gen_ai.conversation.id": sessionID,
	}
	if agent != "" {
		attrs["gen_ai.agent.name"] = agent
	}
	if parentSessionID != "" {
		attrs["trace.parent_session_id"] = parentSessionID
	}
	attrsJSON, err := json.Marshal(attrs)
	if err != nil {
		return "", "", err
	}
	_, err = e.DB.Exec(`INSERT INTO spans(span_id,trace_id,parent_span_id,session_id,turn_id,kind,name,operation,status_code,start_ms,end_ms,attrs_json)
		VALUES(?,?,?,?,?,?,?,?,?,?,0,?)`,
		spanID, traceID, parentSpanID, sessionID, "", spanKindInternal, name, "invoke_agent", spanStatusUnset, startedAt, string(attrsJSON))
	if err != nil {
		return "", "", fmt.Errorf("creating session span: %w", err)
	}
	return traceID, spanID, nil
}

// agentTurnAttr is the agent's own ID of the turn. Only the span of an open
// turn has it.
const agentTurnAttr = "trace.agent.turn_id"

func (e *Engine) startTurnSpan(sessionID, turnID string, ev event.Event, startedAt int64) error {
	agent, traceparent := ev.Agent, ev.Traceparent
	var parentSessionID string
	_ = e.DB.QueryRow("SELECT COALESCE(parent_session_id,'') FROM sessions WHERE id=?", sessionID).Scan(&parentSessionID)
	traceID, sessionSpanID, err := e.ensureSessionSpan(sessionID, parentSessionID, agent, traceparent, startedAt)
	if err != nil {
		return err
	}
	spanID, err := randomHex(8)
	if err != nil {
		return err
	}
	name := "chat"
	if agent != "" {
		name += " " + agent
	}
	attrs := map[string]any{
		"gen_ai.operation.name":  "chat",
		"gen_ai.conversation.id": sessionID,
		"trace.turn_id":          turnID,
	}
	if agent != "" {
		attrs["gen_ai.agent.name"] = agent
	}
	if ev.AgentTurnID != "" {
		attrs[agentTurnAttr] = ev.AgentTurnID
	}
	attrsJSON, err := json.Marshal(attrs)
	if err != nil {
		return err
	}
	_, err = e.DB.Exec(`INSERT INTO spans(span_id,trace_id,parent_span_id,session_id,turn_id,kind,name,operation,status_code,start_ms,end_ms,attrs_json)
		VALUES(?,?,?,?,?,?,?,?,?,?,0,?)`,
		spanID, traceID, sessionSpanID, sessionID, turnID, spanKindInternal, name, "chat", spanStatusUnset, startedAt, string(attrsJSON))
	if err != nil {
		return fmt.Errorf("creating turn span: %w", err)
	}
	return nil
}

func (e *Engine) recordToolSpan(sessionID, turnID, toolName, subagentID, source string, fileCount int, start, end int64) error {
	if toolName == "" {
		return nil
	}
	var traceID, parentSpanID string
	err := e.DB.QueryRow(`SELECT trace_id, span_id FROM spans WHERE turn_id=? AND operation='chat' ORDER BY start_ms ASC LIMIT 1`, turnID).Scan(&traceID, &parentSpanID)
	if err == sql.ErrNoRows {
		err = e.DB.QueryRow(`SELECT trace_id, span_id FROM spans WHERE session_id=? AND turn_id='' AND operation='invoke_agent' ORDER BY start_ms ASC LIMIT 1`, sessionID).Scan(&traceID, &parentSpanID)
	}
	if err == sql.ErrNoRows {
		var agent, parentSID string
		_ = e.DB.QueryRow("SELECT COALESCE(agent,''), COALESCE(parent_session_id,'') FROM sessions WHERE id=?", sessionID).Scan(&agent, &parentSID)
		traceID, parentSpanID, err = e.ensureSessionSpan(sessionID, parentSID, agent, "", start)
	}
	if err != nil {
		return fmt.Errorf("resolving tool span parent: %w", err)
	}
	spanID, err := randomHex(8)
	if err != nil {
		return err
	}
	attrs := map[string]any{
		"gen_ai.operation.name":  "execute_tool",
		"gen_ai.conversation.id": sessionID,
		"gen_ai.tool.name":       toolName,
		"gen_ai.tool.type":       "function",
		"trace.tool.source":      source,
		"trace.files.count":      fileCount,
	}
	if subagentID != "" {
		attrs["trace.subagent.id"] = subagentID
	}
	attrsJSON, err := json.Marshal(attrs)
	if err != nil {
		return err
	}
	_, err = e.DB.Exec(`INSERT INTO spans(span_id,trace_id,parent_span_id,session_id,turn_id,kind,name,operation,status_code,start_ms,end_ms,attrs_json)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`,
		spanID, traceID, parentSpanID, sessionID, turnID, spanKindInternal, "execute_tool "+toolName, "execute_tool", spanStatusOK, start, end, string(attrsJSON))
	if err != nil {
		return fmt.Errorf("recording tool span: %w", err)
	}
	return nil
}

type turnSpanMeta struct {
	SessionID       string
	TurnID          string
	Agent           string
	Model           string
	StartedAt       int64
	EndedAt         int64
	TokensIn        int64
	TokensOut       int64
	CacheRead       int64
	CacheWrite      int64
	ReasoningTokens int64
	CostUSD         float64
	PricingSource   string
	GitHead         string
	FilesChanged    int
}

func finishTurnSpan(tx *sql.Tx, meta turnSpanMeta) error {
	attrs := map[string]any{
		"gen_ai.operation.name":  "chat",
		"gen_ai.conversation.id": meta.SessionID,
		"trace.turn_id":          meta.TurnID,
		"trace.files.changed":    meta.FilesChanged,
	}
	if meta.Agent != "" {
		attrs["gen_ai.agent.name"] = meta.Agent
	}
	if meta.Model != "" {
		attrs["gen_ai.request.model"] = meta.Model
		attrs["gen_ai.response.model"] = meta.Model
	}
	if meta.TokensIn > 0 {
		attrs["gen_ai.usage.input_tokens"] = meta.TokensIn
	}
	if meta.TokensOut > 0 {
		attrs["gen_ai.usage.output_tokens"] = meta.TokensOut
	}
	if meta.CacheRead > 0 {
		attrs["gen_ai.usage.cache_read.input_tokens"] = meta.CacheRead
	}
	if meta.CacheWrite > 0 {
		attrs["gen_ai.usage.cache_creation.input_tokens"] = meta.CacheWrite
	}
	if meta.ReasoningTokens > 0 {
		attrs["gen_ai.usage.reasoning.output_tokens"] = meta.ReasoningTokens
	}
	if meta.CostUSD > 0 {
		attrs["trace.cost.usd"] = meta.CostUSD
	}
	if meta.PricingSource != "" {
		attrs["trace.pricing.source"] = meta.PricingSource
	}
	if meta.GitHead != "" {
		attrs["vcs.ref.head.revision"] = meta.GitHead
	}
	attrsJSON, err := json.Marshal(attrs)
	if err != nil {
		return err
	}
	kind := spanKindInternal
	name := "chat"
	if meta.Model != "" {
		kind = spanKindClient
		name = "chat " + meta.Model
	} else if meta.Agent != "" {
		name = "chat " + meta.Agent
	}
	res, err := tx.Exec(`UPDATE spans SET kind=?, name=?, status_code=?, end_ms=?, attrs_json=?
		WHERE turn_id=? AND operation='chat'`,
		kind, name, spanStatusOK, meta.EndedAt, string(attrsJSON), meta.TurnID)
	if err != nil {
		return fmt.Errorf("finishing turn span: %w", err)
	}
	if n, _ := res.RowsAffected(); n > 0 {
		return nil
	}
	// Turn started prior to spans table creation: synthesize a matching turn span.
	var traceID, parentSpanID string
	if err := tx.QueryRow(`SELECT trace_id, span_id FROM spans WHERE session_id=? AND turn_id='' AND operation='invoke_agent' ORDER BY start_ms ASC LIMIT 1`, meta.SessionID).Scan(&traceID, &parentSpanID); err != nil {
		if err != sql.ErrNoRows {
			return fmt.Errorf("finding session span for turn end: %w", err)
		}
		traceID, err = randomHex(16)
		if err != nil {
			return err
		}
	}
	spanID, err := randomHex(8)
	if err != nil {
		return err
	}
	_, err = tx.Exec(`INSERT INTO spans(span_id,trace_id,parent_span_id,session_id,turn_id,kind,name,operation,status_code,start_ms,end_ms,attrs_json)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`,
		spanID, traceID, parentSpanID, meta.SessionID, meta.TurnID, kind, name, "chat", spanStatusOK, meta.StartedAt, meta.EndedAt, string(attrsJSON))
	if err != nil {
		return fmt.Errorf("inserting finished turn span: %w", err)
	}
	return nil
}

func finishSessionSpan(tx *sql.Tx, sessionID string, endedAt int64) error {
	_, err := tx.Exec(`UPDATE spans SET end_ms=?, status_code=? WHERE session_id=? AND turn_id='' AND operation='invoke_agent'`,
		endedAt, spanStatusOK, sessionID)
	if err != nil {
		return fmt.Errorf("finishing session span: %w", err)
	}
	return nil
}
