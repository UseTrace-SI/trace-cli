package adapters

import "github.com/UseTrace-SI/trace-cli/internal/adapters/crewai"

// crewaiAdapter: the Trace CrewAI listener in .trace/integrations sends generic payloads.
type crewaiAdapter struct{ GenericHooks }

func (crewaiAdapter) Name() string { return "crewai" }

func (crewaiAdapter) Capabilities() Capabilities {
	return Capabilities{
		DisplayName: "CrewAI",
		Type:        Bridge,
		Prompt:      Yes,
		Tools:       Partial,
		Reads:       No,
		Response:    No,
		Subagents:   No,
		Usage:       No,
		Snapshots:   Partial,
		Limits:      "Records each crew run as one turn, not each agent in the crew.",
	}
}

func (crewaiAdapter) InstallProject(root string) error { return crewai.Install(root) }
func (crewaiAdapter) RemoveProject(root string) error  { return crewai.Uninstall(root) }
