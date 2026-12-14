package gitx

import "errors"

// Output runs a read-only Git command in root and returns its standard
// output, at most 64 MiB. A failure carries Git's error message.
func Output(root string, args ...string) (string, error) {
	out, truncated, err := boundedOutput(gitCommand(root, args...), 64<<20)
	if err != nil {
		return "", err
	}
	if truncated {
		return "", errors.New("git output too large")
	}
	return string(out), nil
}
