package attribution

import "strings"

// TurnURLPrefix starts a turn reference. The rest is the turn's ULID, which is
// the same in the local history, Git notes, exports, synced copies and other
// checkouts. Step numbers are local to one checkout.
const TurnURLPrefix = "trace://turn/"

// TurnURL is the reference of a recorded turn.
func TurnURL(turnID string) string { return TurnURLPrefix + turnID }

// ParseTurnURL returns the turn a reference names.
func ParseTurnURL(ref string) (turnID string, ok bool) {
	turnID, ok = strings.CutPrefix(ref, TurnURLPrefix)
	return turnID, ok && turnID != ""
}

// Turn is the ID of the turn that wrote the line, from local history or from
// the note that explains it, or "" when no turn is known.
func (o Origin) Turn() string {
	if o.TurnID != "" {
		return o.TurnID
	}
	if o.Imported != nil {
		if id, ok := ParseTurnURL(o.Imported.Session); ok {
			return id
		}
	}
	return ""
}
