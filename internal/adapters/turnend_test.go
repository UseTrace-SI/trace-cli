package adapters

import (
	"strings"
	"testing"

	"github.com/UseTrace-SI/trace-cli/internal/event"
)

// A handoff tells the next agent whether the last turn was finished, so every
// agent's own way of saying so has to arrive.
func TestHowTurnsEnd(t *testing.T) {
	const finished, cutShort, no = "finished", "cut short", "no turn end"
	for _, tc := range []struct{ agent, hook, payload, want string }{
		{"claude-code", "Stop", `{"session_id":"s","hook_event_name":"Stop"}`, finished},
		{"claude-code", "StopFailure", `{"session_id":"s","hook_event_name":"StopFailure"}`, cutShort},
		{"claude-code", "Interrupt", `{"session_id":"s","hook_event_name":"Interrupt"}`, cutShort},
		{"claude-code", "SessionEnd", `{"session_id":"s","hook_event_name":"SessionEnd"}`, cutShort},
		{"claude-code", "SubagentStop", `{"session_id":"s","agent_id":"child","hook_event_name":"SubagentStop"}`, finished},
		{"codex", "Stop", `{"session_id":"s","turn_id":"t"}`, finished},
		{"codex", "Interrupt", `{"session_id":"s","turn_id":"t"}`, cutShort},
		{"cursor", "stop", `{"conversation_id":"s","status":"completed"}`, finished},
		{"cursor", "stop", `{"conversation_id":"s","status":"aborted"}`, cutShort},
		{"cursor", "stop", `{"conversation_id":"s","status":"error"}`, cutShort},
		{"cursor", "sessionEnd", `{"session_id":"s","reason":"user_close"}`, cutShort},
		{"copilot", "agentStop", `{"sessionId":"s","timestamp":1}`, finished},
		{"copilot", "sessionEnd", `{"sessionId":"s","timestamp":1}`, cutShort},
		{"openclaude", "Stop", `{"session_id":"s","hook_event_name":"Stop"}`, finished},
		{"openclaude", "StopFailure", `{"session_id":"s","hook_event_name":"StopFailure"}`, cutShort},
		{"openclaude", "SessionEnd", `{"session_id":"s","hook_event_name":"SessionEnd"}`, cutShort},
		{"cline", "TaskComplete", `{"taskId":"s","workspaceRoots":["/repo"]}`, finished},
		{"cline", "TaskCancel", `{"taskId":"s","workspaceRoots":["/repo"]}`, cutShort},
		{"cline", "SessionShutdown", `{"taskId":"s","workspaceRoots":["/repo"]}`, cutShort},
		{"kimi", "Stop", `{"session_id":"s"}`, finished},
		{"kimi", "Interrupt", `{"session_id":"s"}`, cutShort},
		{"kimi", "SessionEnd", `{"session_id":"s"}`, cutShort},
		{"qwen", "Stop", `{"session_id":"s"}`, finished},
		{"qwen", "StopFailure", `{"session_id":"s"}`, cutShort},
		{"qwen", "SessionEnd", `{"session_id":"s"}`, cutShort},
		{"hermes", "post_llm_call", `{"session_id":"s"}`, finished},
		{"hermes", "on_session_end", `{"session_id":"s"}`, cutShort},
		{"hermes", "on_session_finalize", `{"session_id":"s"}`, cutShort},
		{"auggie", "Stop", `{"conversation_id":"s","hook_event_name":"Stop"}`, finished},
		{"auggie", "SessionEnd", `{"conversation_id":"s","hook_event_name":"SessionEnd"}`, cutShort},
		{"factory", "Stop", `{"session_id":"s"}`, finished},
		{"factory", "SessionEnd", `{"session_id":"s"}`, cutShort},
		{"goose", "Stop", `{"session_id":"s"}`, finished},
		{"goose", "SessionEnd", `{"session_id":"s"}`, cutShort},
		{"openhands", "Stop", `{"session_id":"s","event_type":"Stop"}`, finished},
		{"openhands", "SessionEnd", `{"session_id":"s","event_type":"SessionEnd"}`, cutShort},
		{"grok", "Stop", `{"sessionId":"s"}`, finished},
		{"grok", "SessionEnd", `{"sessionId":"s"}`, no}, // the engine closes an open turn
		{"poolside", "Stop", `{"session_id":"s"}`, finished},
	} {
		t.Run(tc.agent+"/"+tc.hook, func(t *testing.T) {
			a, ok := Lookup(tc.agent)
			if !ok {
				t.Fatal("no such agent")
			}
			call := NewHookCall(tc.agent, tc.agent, tc.hook, false, strings.NewReader(tc.payload))
			events, err := DecodeHook(a, call, []byte(tc.payload), "/repo")
			if err != nil || len(events) == 0 {
				t.Fatalf("events %+v, %v", events, err)
			}
			got := no
			for _, ev := range events {
				switch {
				case ev.Kind != event.TurnEnd:
				case ev.Interrupted:
					got = cutShort
				default:
					got = finished
				}
			}
			if got != tc.want {
				t.Fatalf("%s, want %s: %+v", got, tc.want, events)
			}
		})
	}
}
