package explain

import (
	"github.com/UseTrace-SI/trace-cli/internal/attribution"
	"github.com/UseTrace-SI/trace-cli/internal/interop"
	"github.com/UseTrace-SI/trace-cli/internal/report"
)

// Who says who wrote a line and how that is known.
type Who struct {
	// Author is ai, human or unknown.
	Author string `json:"author"`
	Agent  string `json:"agent,omitempty"`
	Model  string `json:"model,omitempty"`
	TurnID string `json:"turn_id,omitempty"`
	// Evidence is recorded (this machine's history), signed-note,
	// untrusted-note, unsigned-note, imported or none.
	Evidence string `json:"evidence"`
	// Match is exact, or inferred when the line was matched by content after
	// Git rewrote its commit or tied to the turn only by when it changed.
	Match string `json:"match,omitempty"`
	// Basis is what ties the change to its author, or why nothing does.
	Basis attribution.Evidence `json:"basis,omitempty"`
}

// WhoOf reads an origin the way every report does.
func WhoOf(o attribution.Origin) Who {
	class, agent, model := report.Classify(o)
	who := Who{Author: class, Agent: agent, Model: model, TurnID: o.Turn(), Evidence: "none", Basis: o.Evidence}
	if o.Imported != nil {
		who.Basis = attribution.Evidence(o.Imported.Evidence)
	}
	switch h := o.Imported; {
	case class == report.Unknown:
		return who
	case h == nil:
		who.Evidence = "recorded"
	case h.Source != interop.SourceTraceNotes:
		who.Evidence = "imported"
	case h.Signature == "valid":
		who.Evidence = "signed-note"
	case h.Signature == "unknown-key":
		who.Evidence = "untrusted-note"
	default:
		who.Evidence = "unsigned-note"
	}
	who.Match = "exact"
	if report.Inferred(o) {
		who.Match = "inferred"
	}
	return who
}
