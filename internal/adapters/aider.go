package adapters

import "github.com/UseTrace-SI/trace-cli/internal/adapters/aider"

// aiderAdapter: the Trace Aider wrapper in .trace/integrations sends generic payloads.
type aiderAdapter struct{ GenericHooks }

func (aiderAdapter) Name() string { return "aider" }

func (aiderAdapter) Capabilities() Capabilities {
	return Capabilities{
		DisplayName: "Aider",
		Type:        Bridge,
		Prompt:      Yes,
		Tools:       Partial,
		Reads:       No,
		Response:    Partial,
		Subagents:   No,
		Usage:       No,
		Snapshots:   Partial,
		Limits:      "Covers Coder.run calls through the Python bridge and what `trace run aider` starts, not interactive sessions.",
	}
}

func (aiderAdapter) InstallProject(root string) error { return aider.Install(root) }
func (aiderAdapter) RemoveProject(root string) error  { return aider.Uninstall(root) }

// RunCommand: Aider normally commits edits and dirty files automatically.
// Keep a Trace-launched run from creating git history on the user's behalf.
func (aiderAdapter) RunCommand(prompt string) (string, []string) {
	return "aider", []string{"--no-auto-commits", "--no-dirty-commits", "--message=" + prompt}
}

func (aiderAdapter) RunCapturesOutput() bool { return false }
