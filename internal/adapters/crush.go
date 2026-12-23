package adapters

// crushAdapter: Crush has single-prompt capture through `trace run crush`.
type crushAdapter struct{ GenericHooks }

func (crushAdapter) Name() string { return "crush" }

func (crushAdapter) Capabilities() Capabilities {
	return Capabilities{
		DisplayName: "Crush",
		Type:        Launched,
		Prompt:      Yes,
		Tools:       Partial,
		Reads:       No,
		Response:    No,
		Subagents:   No,
		Usage:       No,
		Snapshots:   Yes,
		Limits:      "Records only what `trace run crush` starts.",
	}
}

func (crushAdapter) RunCommand(prompt string) (string, []string) {
	return "crush", []string{"run", "--", prompt}
}

func (crushAdapter) RunCapturesOutput() bool { return false }
