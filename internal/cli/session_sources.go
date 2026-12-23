package cli

import (
	"sync"
	"time"

	"github.com/UseTrace-SI/trace-cli/internal/adapters"
	"github.com/UseTrace-SI/trace-cli/internal/event"
)

// hookedTTL bounds how long an observed hook keeps suppressing transcript
// fallback for a session that never sends SessionEnd.
const hookedTTL = 24 * time.Hour

// toolCallTTL bounds how long a delivered tool call suppresses a repeat of
// the same call.
const toolCallTTL = 10 * time.Minute

// maxToolCalls bounds the remembered tool calls; past it expired entries are
// pruned and, if still full, the memory starts over.
const maxToolCalls = 4096

// sessionKey identifies one agent session.
type sessionKey struct{ agent, session string }

// toolCallKey identifies one tool call reported by an agent hook.
type toolCallKey struct {
	agent, session string
	kind           event.Kind
	toolUseID      string
}

// sessionSources gives observed hooks precedence over matching event kinds
// from a session reader, for agents whose adapter reports
// HooksSupersedeSessions (Codex). Different kinds remain eligible for
// fallback, since an agent may let users trust hooks individually.
type sessionSources struct {
	mu        sync.Mutex
	supersede map[string]bool
	hooked    map[sessionKey]map[string]bool
	hookedAt  map[sessionKey]time.Time
	// toolCalls remembers recently delivered tool calls. Claude Code runs
	// every matching hook, so a repository with both project and user-level
	// Trace hooks whose commands differ (for example after the executable
	// path changed) reports each call twice.
	toolCalls map[toolCallKey]time.Time
	process   func(event.Event) error
	// settle returns when the hook events sent so far are processed.
	settle func()
}

func newSessionSources(process func(event.Event) error) *sessionSources {
	s := &sessionSources{supersede: map[string]bool{}, process: process}
	for _, reader := range adapters.SessionReaders() {
		if reader.HooksSupersedeSessions() {
			s.supersede[reader.Name()] = true
		}
	}
	return s
}

func (s *sessionSources) pruneExpired(now time.Time) {
	for session, at := range s.hookedAt {
		if now.Sub(at) > hookedTTL {
			delete(s.hooked, session)
			delete(s.hookedAt, session)
		}
	}
}

// repeatedToolCall reports whether ev repeats a tool call processed within
// toolCallTTL.
func (s *sessionSources) repeatedToolCall(ev event.Event, now time.Time) bool {
	if ev.ToolUseID == "" || ev.AgentSessionID == "" {
		return false
	}
	at, ok := s.toolCalls[toolCallKey{ev.Agent, ev.AgentSessionID, ev.Kind, ev.ToolUseID}]
	return ok && now.Sub(at) <= toolCallTTL
}

// rememberToolCall records a processed tool call. A failed delivery is not
// remembered, so the daemon's retry still processes it.
func (s *sessionSources) rememberToolCall(ev event.Event, now time.Time) {
	if ev.ToolUseID == "" || ev.AgentSessionID == "" {
		return
	}
	if s.toolCalls == nil {
		s.toolCalls = make(map[toolCallKey]time.Time)
	}
	if len(s.toolCalls) >= maxToolCalls {
		for k, at := range s.toolCalls {
			if now.Sub(at) > toolCallTTL {
				delete(s.toolCalls, k)
			}
		}
		if len(s.toolCalls) >= maxToolCalls {
			s.toolCalls = make(map[toolCallKey]time.Time)
		}
	}
	s.toolCalls[toolCallKey{ev.Agent, ev.AgentSessionID, ev.Kind, ev.ToolUseID}] = now
}

func (s *sessionSources) hook(ev event.Event) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	if s.repeatedToolCall(ev, now) {
		return nil
	}
	if err := s.process(ev); err != nil {
		return err
	}
	s.rememberToolCall(ev, now)
	if s.supersede[ev.Agent] && ev.AgentSessionID != "" {
		key := sessionKey{ev.Agent, ev.AgentSessionID}
		s.pruneExpired(now)
		if s.hooked == nil {
			s.hooked = make(map[sessionKey]map[string]bool)
		}
		if s.hookedAt == nil {
			s.hookedAt = make(map[sessionKey]time.Time)
		}
		if ev.Kind == event.SessionEnd {
			// The session is over; its dedup state is no longer useful.
			delete(s.hooked, key)
			delete(s.hookedAt, key)
			return nil
		}
		if s.hooked[key] == nil {
			s.hooked[key] = make(map[string]bool)
		}
		s.hooked[key][sessionSourceKey(ev)] = true
		s.hookedAt[key] = now
	}
	return nil
}

// transcript receives the events of a session reader whose agent's hooks
// supersede it. The end of a turn is always passed on: it does nothing if a
// hook has reported it, and that hook can have been lost. Codex runs its hooks
// before it writes the end, and they would come too late after it.
func (s *sessionSources) transcript(ev event.Event) error {
	if ev.Kind == event.TurnEnd && s.settle != nil {
		s.settle()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.supersede[ev.Agent] && ev.AgentSessionID != "" && ev.Kind != event.TurnContext && ev.Kind != event.TurnEnd {
		key := sessionKey{ev.Agent, ev.AgentSessionID}
		if at, ok := s.hookedAt[key]; ok && time.Since(at) <= hookedTTL && s.hooked[key][sessionSourceKey(ev)] {
			return nil
		}
	}
	return s.process(ev)
}

func sessionSourceKey(ev event.Event) string {
	if ev.Kind == event.ToolEdit || ev.Kind == event.FileRead {
		return string(ev.Kind) + ":" + ev.ToolName
	}
	return string(ev.Kind)
}
