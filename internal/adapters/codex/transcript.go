package codex

import (
	"encoding/json"
	"path/filepath"
	"strings"

	"github.com/UseTrace-SI/trace-cli/internal/event"
)

// Turn is a turn as a session file has it.
type Turn struct {
	// Events end with a TurnEnd, also when the file does not say that the
	// turn is over.
	Events []event.Event
	Over   bool // it does
	// Running is set when a call had not returned.
	Running bool
}

// ReadTurn returns the first turn that a session file holds after offset.
// state is what the call for the turn before returned.
func ReadTurn(path string, offset int64, state, root string) (turn Turn, next int64, newState string, err error) {
	if path == "" || filepath.Ext(path) != ".jsonl" {
		return Turn{}, offset, state, nil
	}
	cur := cursor{Offset: offset}
	if json.Unmarshal([]byte(state), &cur.State) != nil {
		cur.State = State{}
	}
	// The caller knows the session. The turn began at offset, maybe after its
	// first lines.
	cur.SessionID, cur.Active = "session", true
	for !turn.Over {
		file, err := readUnread(path, cur, root)
		if err != nil {
			return Turn{}, offset, state, err
		}
		if len(file.lines) == 0 {
			break
		}
		for _, line := range file.lines {
			cur = line.after
			if len(line.events) == 0 {
				continue
			}
			turn.Over = line.events[len(line.events)-1].Kind == event.TurnEnd
			if turn.Over && len(turn.Events) == 0 && len(line.events) == 1 {
				turn.Over = false // the end of the turn before
				continue
			}
			if turn.Events = append(turn.Events, line.events...); turn.Over {
				break
			}
		}
	}
	if len(turn.Events) > 0 && !turn.Over {
		p := Parser{Root: root, State: cur.State}
		turn.Running = len(p.Running) > 0
		turn.Events = append(turn.Events, p.identified(p.end(false, cur.Last), cur.Last)...)
	}
	kept, err := json.Marshal(State{Model: cur.Model, Items: cur.Items, Subagents: cur.Subagents, Counted: cur.Counted})
	if err != nil {
		return Turn{}, offset, state, err
	}
	return turn, cur.Offset, string(kept), nil
}

// Notes joins the messages and thoughts of a turn as Trace stores them.
func Notes(events []event.Event) string {
	var notes []string
	for _, ev := range events {
		if ev.Kind != event.TurnContext {
			continue
		}
		label := "Assistant response: "
		if ev.ContextType == "thinking" {
			label = "Thinking: "
		}
		notes = append(notes, label+ev.Text)
	}
	return strings.Join(notes, "\n\n")
}
