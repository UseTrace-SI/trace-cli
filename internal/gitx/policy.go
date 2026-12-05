package gitx

import (
	"context"
	"fmt"
	"strings"
)

// CommittedPathPolicy reads a commit's optional .traceignore from Git objects.
// Missing policy means no extra exclusions. A present policy must be a
// regular file within the same limit as the checkout's policy.
func CommittedPathPolicy(ctx context.Context, root, commit string) (string, error) {
	if !ValidSHA(commit) {
		return "", fmt.Errorf("invalid policy commit")
	}
	entry, truncated, err := boundedOutput(gitCommandContext(ctx, root, "ls-tree", "--full-tree", "-z", commit, "--", ".traceignore"), 1024)
	if err != nil {
		return "", err
	}
	if len(entry) == 0 {
		return "", nil
	}
	meta, name, ok := strings.Cut(strings.TrimSuffix(string(entry), "\x00"), "\t")
	fields := strings.Fields(meta)
	if truncated || !ok || name != ".traceignore" || len(fields) != 3 || (fields[0] != "100644" && fields[0] != "100755") ||
		fields[1] != "blob" || !ValidSHA(fields[2]) {
		return "", fmt.Errorf("committed .traceignore must be a regular file")
	}
	data, truncated, err := boundedOutput(gitCommandContext(ctx, root, "cat-file", "blob", fields[2]), 64<<10)
	if err != nil {
		return "", err
	}
	if truncated {
		return "", fmt.Errorf(".traceignore exceeds 64 KiB")
	}
	return string(data), nil
}
