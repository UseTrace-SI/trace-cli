package gitx

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
)

// RevertTrial says what would stop `git revert` of a commit in this checkout.
type RevertTrial struct {
	// Dirty lists the files with changes that are not committed and that Git
	// would refuse to touch.
	Dirty []string
	// Conflicts lists the files where later commits changed the same lines.
	Conflicts []string
}

// TryRevert merges the way `git revert` of a commit does, without touching the
// checkout. The objects of the trial go to a temporary directory. For a merge,
// parent is the side to keep. It needs Git 2.40.
func TryRevert(ctx context.Context, root, sha, parent string) (RevertTrial, error) {
	var trial RevertTrial
	if !ValidSHA(sha) || !ValidSHA(parent) {
		return trial, errors.New("invalid commit")
	}
	touched, err := runGit(ctx, root, "diff", "--name-only", "--no-renames", "-z", parent, sha, "--")
	if err != nil {
		return trial, err
	}
	status, err := runGit(ctx, root, "status", "--porcelain", "--no-renames", "--untracked-files=no", "-z")
	if err != nil {
		return trial, err
	}
	files := strings.Split(touched, "\x00")
	for entry := range strings.SplitSeq(status, "\x00") {
		// Two letters for the index and the working tree, a space, the name.
		// Git reverts nothing while anything is staged.
		if len(entry) > 3 && (entry[0] != ' ' || slices.Contains(files, entry[3:])) {
			trial.Dirty = append(trial.Dirty, entry[3:])
		}
	}
	objects, err := GitPath(root, "objects")
	if err != nil {
		return trial, err
	}
	if strings.ContainsRune(objects, os.PathListSeparator) {
		objects = strconv.Quote(objects)
	}
	dir, err := os.MkdirTemp("", "trace-revert-")
	if err != nil {
		return trial, err
	}
	defer os.RemoveAll(dir)
	cmd := gitCommandContext(ctx, root, "merge-tree", "--write-tree", "--no-messages", "--name-only", "-z", "--merge-base="+sha, "HEAD", parent)
	cmd.Env = append(cmd.Env, "GIT_OBJECT_DIRECTORY="+dir, "GIT_ALTERNATE_OBJECT_DIRECTORIES="+objects)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	var exit *exec.ExitError
	if err != nil && (!errors.As(err, &exit) || exit.ExitCode() != 1 || len(out) == 0) {
		return trial, fmt.Errorf("git merge-tree: %s: %w", strings.TrimSpace(stderr.String()), err)
	}
	// The tree comes first, then the files with conflicts.
	for _, file := range strings.Split(string(out), "\x00")[1:] {
		if file != "" && !slices.Contains(trial.Conflicts, file) {
			trial.Conflicts = append(trial.Conflicts, file)
		}
	}
	return trial, nil
}

// FileChanged reports whether a file differs from HEAD or is not in it. Git
// decides, so line endings that it converts on checkout are no difference.
func FileChanged(ctx context.Context, root, file string) (bool, error) {
	out, err := runGit(ctx, root, "--literal-pathspecs", "status", "--porcelain", "--untracked-files=all", "--ignored", "-z", "--", file)
	return strings.Trim(out, "\x00") != "", err
}
