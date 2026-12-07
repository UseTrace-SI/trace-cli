package adapters

// ReviewLaunch is one headless reviewer command resolved from the adapter
// registry.
type ReviewLaunch struct {
	// Binary is the program, looked up on PATH.
	Binary string
	// Args are passed to Binary. For a Reviewer the prompt is not included
	// and must be written to standard input; for a Runner it is already
	// included.
	Args []string
	// Stdin reports that the prompt must be written to standard input.
	Stdin bool
}

// ReviewLaunchFor resolves a reviewer name to its headless command. The
// prompt is embedded in the command of a Runner-backed reviewer. ok is false
// for an unknown agent or one without a headless launch path.
//
// Reviewer is preferred over Runner: it is the review-specific, read-only
// command. A Runner is the agent's existing headless prompt path, so review
// reuses it instead of defining another launch.
func ReviewLaunchFor(name, prompt string) (ReviewLaunch, bool) {
	a, ok := Lookup(name)
	if !ok {
		return ReviewLaunch{}, false
	}
	if r, ok := a.(Reviewer); ok {
		binary, args := r.ReviewCommand()
		return ReviewLaunch{Binary: binary, Args: args, Stdin: true}, true
	}
	if r, ok := a.(Runner); ok {
		binary, args := r.RunCommand(prompt)
		return ReviewLaunch{Binary: binary, Args: args}, true
	}
	return ReviewLaunch{}, false
}

// ReviewNames lists the adapters that can review headlessly, in registry
// order: every Reviewer or else Runner adapter.
func ReviewNames() []string {
	var names []string
	for _, a := range registry {
		if _, ok := a.(Reviewer); ok {
			names = append(names, a.Name())
			continue
		}
		if _, ok := a.(Runner); ok {
			names = append(names, a.Name())
		}
	}
	return names
}
