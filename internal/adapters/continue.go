package adapters

// continueAdapter: Continue's CLI (cn) has single-prompt capture through
// `trace run continue`.
type continueAdapter struct{ GenericHooks }

func (continueAdapter) Name() string { return "continue" }

func (continueAdapter) Capabilities() Capabilities {
	return Capabilities{
		DisplayName: "Continue",
		Type:        Launched,
		Prompt:      Yes,
		Tools:       Partial,
		Reads:       No,
		Response:    No,
		Subagents:   No,
		Usage:       No,
		Snapshots:   Yes,
		Limits:      "Records only what `trace run continue` starts.",
	}
}

func (continueAdapter) RunCommand(prompt string) (string, []string) {
	return "cn", []string{"-p", prompt}
}

func (continueAdapter) RunCapturesOutput() bool { return false }
