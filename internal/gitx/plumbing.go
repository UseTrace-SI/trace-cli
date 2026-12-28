package gitx

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
)

// Read-only plumbing used to carry attribution across Git rewrites. None of
// these commands write to the repository.

// ValidSHA reports whether s is a full SHA-1 or SHA-256 object name.
func ValidSHA(s string) bool {
	if len(s) != 40 && len(s) != 64 {
		return false
	}
	for _, c := range s {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

// ZeroSHA reports whether s is the all-zero object name Git uses for
// uncommitted lines.
func ZeroSHA(s string) bool { return ValidSHA(s) && strings.Trim(s, "0") == "" }

func gitCommand(root string, args ...string) *exec.Cmd {
	return gitCommandContext(context.Background(), root, args...)
}

func gitCommandContext(ctx context.Context, root string, args ...string) *exec.Cmd {
	// Inspect the commit objects and their real parent history. Local Git
	// replacements and grafts must not change attribution for a pinned SHA.
	full := append([]string{"-C", root, "-c", "core.fsmonitor=false", "-c", "diff.external=", "--no-pager"}, args...)
	cmd := exec.CommandContext(ctx, "git", full...)
	// Some of Git's messages are read, so they must not be translated.
	cmd.Env = append(cmd.Environ(), "GIT_TERMINAL_PROMPT=0", "GIT_OPTIONAL_LOCKS=0", "GIT_NO_LAZY_FETCH=1",
		"GIT_NO_REPLACE_OBJECTS=1", "GIT_GRAFT_FILE="+os.DevNull, "LANGUAGE=en")
	return cmd
}

// boundedOutput runs cmd and returns at most limit bytes of its output.
// truncated reports that the output was longer.
func boundedOutput(cmd *exec.Cmd, limit int64) ([]byte, bool, error) {
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, false, err
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		return nil, false, err
	}
	b, readErr := io.ReadAll(io.LimitReader(stdout, limit+1))
	truncated := int64(len(b)) > limit
	if truncated {
		_ = cmd.Process.Kill()
		b = b[:limit]
	}
	// Drain so the process can exit after a kill or a short read.
	_, _ = io.Copy(io.Discard, stdout)
	waitErr := cmd.Wait()
	if truncated {
		return b, true, nil
	}
	if err := errors.Join(readErr, waitErr); err != nil {
		message := strings.TrimSpace(stderr.String())
		if len(message) > 200 {
			message = message[:200]
		}
		return nil, false, fmt.Errorf("%s: %w", message, err)
	}
	return b, false, nil
}

// ShowFile returns up to limit bytes of path as committed in rev.
func ShowFile(root, rev, path string, limit int64) ([]byte, bool, error) {
	if !ValidSHA(rev) {
		return nil, false, errors.New("invalid commit")
	}
	return boundedOutput(gitCommand(root, "cat-file", "blob", rev+":"+path), limit)
}

// ResolveCommit returns the commit that a revision names.
func ResolveCommit(ctx context.Context, root, rev string) (string, error) {
	out, _, err := boundedOutput(gitCommandContext(ctx, root, "rev-parse", "--verify", "--quiet", "--end-of-options", rev+"^{commit}"), 1024)
	if err != nil {
		return "", fmt.Errorf("resolving commit %q: %w", rev, err)
	}
	sha := strings.TrimSpace(string(out))
	if !ValidSHA(sha) {
		return "", fmt.Errorf("invalid commit for %q", rev)
	}
	return sha, nil
}

// ErrNoFile means that a commit has no regular file at a path.
var ErrNoFile = errors.New("the commit does not contain a regular file at that path")

// RegularFileSizes looks up literal paths in a commit in batches. It reads
// only the tree entries and sizes. Deleted paths, links, submodules and
// directories are absent, just as they would be for RegularFile.
func RegularFileSizes(ctx context.Context, root, sha string, paths []string) (map[string]int64, error) {
	if !ValidSHA(sha) {
		return nil, errors.New("invalid commit")
	}
	sizes := make(map[string]int64, len(paths))
	for len(paths) > 0 {
		// Leave room for Git's own options and for quoting on Windows.
		n, size := 0, 0
		for n < len(paths) && size < 8<<10 {
			if paths[n] == "" || len(paths[n]) > 4096 {
				return nil, errors.New("invalid path")
			}
			size += len(paths[n]) + 1
			n++
		}
		args := []string{"--literal-pathspecs", "ls-tree", "--full-tree", "-lz", sha, "--"}
		cmd := gitCommandContext(ctx, root, append(args, paths[:n]...)...)
		out, truncated, err := boundedOutput(cmd, int64(size+n*256))
		if err != nil {
			return nil, fmt.Errorf("listing committed files: %w", err)
		}
		if truncated {
			return nil, errors.New("oversized tree listing")
		}
		for entry := range strings.SplitSeq(string(out), "\x00") {
			meta, name, ok := strings.Cut(entry, "\t")
			fields := strings.Fields(meta)
			if !ok || len(fields) != 4 || (fields[0] != "100644" && fields[0] != "100755") || fields[1] != "blob" {
				continue
			}
			if bytes, err := strconv.ParseInt(fields[3], 10, 64); err == nil && bytes >= 0 {
				sizes[name] = bytes
			}
		}
		paths = paths[n:]
	}
	return sizes, nil
}

// RegularFile returns up to limit bytes of a file as committed. A link, a
// directory or a submodule in its place is ErrNoFile.
func RegularFile(ctx context.Context, root, sha, path string, limit int64) (content []byte, truncated bool, err error) {
	if !ValidSHA(sha) {
		return nil, false, errors.New("invalid commit")
	}
	entry, _, err := boundedOutput(gitCommandContext(ctx, root, "--literal-pathspecs", "ls-tree", "--full-tree", "-z", sha, "--", path), 64<<10)
	if err != nil {
		return nil, false, err
	}
	meta, name, _ := strings.Cut(strings.TrimSuffix(string(entry), "\x00"), "\t")
	fields := strings.Fields(meta)
	if name != path || len(fields) != 3 || (fields[0] != "100644" && fields[0] != "100755") || !ValidSHA(fields[2]) {
		return nil, false, ErrNoFile
	}
	return boundedOutput(gitCommandContext(ctx, root, "cat-file", "blob", fields[2]), limit)
}

// Commit is the parsed header of a commit object.
type Commit struct {
	SHA     string
	Parents []string
	// Author is the name of who wrote the change, without the address.
	Author    string
	Committed int64 // Unix seconds
	Message   string
}

// ReadCommit parses a commit object. The message is bounded.
func ReadCommit(root, sha string) (Commit, error) {
	if !ValidSHA(sha) {
		return Commit{}, errors.New("invalid commit")
	}
	b, _, err := boundedOutput(gitCommand(root, "cat-file", "commit", sha), 256<<10)
	if err != nil {
		return Commit{}, fmt.Errorf("reading commit: %w", err)
	}
	c := Commit{SHA: sha}
	header, message, _ := bytes.Cut(b, []byte("\n\n"))
	c.Message = string(message)
	for _, line := range strings.Split(string(header), "\n") {
		switch {
		case strings.HasPrefix(line, "parent "):
			c.Parents = append(c.Parents, strings.TrimPrefix(line, "parent "))
		case strings.HasPrefix(line, "author "):
			name, _, _ := strings.Cut(strings.TrimPrefix(line, "author "), "<")
			c.Author = strings.TrimSpace(name)
		case strings.HasPrefix(line, "committer "):
			fields := strings.Fields(line)
			if len(fields) >= 2 {
				c.Committed, _ = strconv.ParseInt(fields[len(fields)-2], 10, 64)
			}
		}
	}
	return c, nil
}

// PathChange is one file changed by a commit relative to its first parent.
type PathChange struct {
	Status  byte // A, M, D, R, C or T
	OldPath string
	Path    string
}

// ChangedPaths lists the files a non-merge commit changed, detecting renames.
func ChangedPaths(root, sha string) ([]PathChange, error) {
	if !ValidSHA(sha) {
		return nil, errors.New("invalid commit")
	}
	b, truncated, err := boundedOutput(gitCommand(root, "diff-tree", "-r", "-M", "--no-commit-id", "--name-status", "-z", "--root", sha), 8<<20)
	if err != nil {
		return nil, fmt.Errorf("listing commit changes: %w", err)
	}
	if truncated {
		return nil, errors.New("commit changes too many paths")
	}
	fields := strings.Split(strings.TrimSuffix(string(b), "\x00"), "\x00")
	var out []PathChange
	for i := 0; i < len(fields) && fields[i] != ""; {
		status := fields[i]
		i++
		change := PathChange{Status: status[0]}
		if change.Status == 'R' || change.Status == 'C' {
			if i+1 >= len(fields) {
				break
			}
			change.OldPath, change.Path = fields[i], fields[i+1]
			i += 2
		} else {
			if i >= len(fields) {
				break
			}
			change.OldPath, change.Path = fields[i], fields[i]
			i++
		}
		out = append(out, change)
	}
	return out, nil
}

// PatchID returns the stable patch ID of a non-merge commit's change against
// its first parent, or "" for an empty change.
func PatchID(root, sha string) (string, error) {
	if !ValidSHA(sha) {
		return "", errors.New("invalid commit")
	}
	diff, truncated, err := boundedOutput(gitCommand(root, "diff-tree", "-p", "--no-color", "--no-ext-diff", "--root", sha), 32<<20)
	if err != nil {
		return "", fmt.Errorf("reading commit patch: %w", err)
	}
	if truncated || len(bytes.TrimSpace(diff)) == 0 {
		return "", nil
	}
	cmd := gitCommand(root, "patch-id", "--stable")
	cmd.Stdin = bytes.NewReader(diff)
	out, _, err := boundedOutput(cmd, 4096)
	if err != nil {
		return "", fmt.Errorf("computing patch ID: %w", err)
	}
	fields := strings.Fields(string(out))
	if len(fields) == 0 || !ValidSHA(fields[0]) {
		return "", nil
	}
	return fields[0], nil
}

// FilesAt lists the paths of the files at a commit.
func FilesAt(ctx context.Context, root, sha string) ([]string, error) {
	const limit = 128 << 20
	if !ValidSHA(sha) {
		return nil, errors.New("invalid commit")
	}
	out, truncated, err := boundedOutput(gitCommandContext(ctx, root, "ls-tree", "-r", "-z", "--full-tree", "--name-only", sha), limit)
	if err != nil {
		return nil, fmt.Errorf("listing the files of a commit: %w", err)
	}
	if truncated {
		return nil, fmt.Errorf("the names of the commit's files take more than %d MiB", limit>>20)
	}
	if len(out) == 0 {
		return nil, nil
	}
	return strings.Split(strings.TrimSuffix(string(out), "\x00"), "\x00"), nil
}

// IsAncestor reports whether a is an ancestor of (or equal to) b.
func IsAncestor(root, a, b string) bool {
	if !ValidSHA(a) || !ValidSHA(b) {
		return false
	}
	return gitCommand(root, "merge-base", "--is-ancestor", a, b).Run() == nil
}

// Ancestors returns up to limit commits reachable from sha, sha included.
func Ancestors(root, sha string, limit int) (map[string]bool, error) {
	if !ValidSHA(sha) {
		return nil, errors.New("invalid commit")
	}
	b, _, err := boundedOutput(gitCommand(root, "rev-list", "--max-count="+strconv.Itoa(limit), sha), int64(limit)*66)
	if err != nil {
		return nil, fmt.Errorf("listing ancestors: %w", err)
	}
	out := map[string]bool{}
	for _, line := range strings.Fields(string(b)) {
		out[line] = true
	}
	return out, nil
}

// Between lists the commits that head has and base has not, or nil when there
// are more than limit.
func Between(root, base, head string, limit int) (map[string]bool, error) {
	if !ValidSHA(base) || !ValidSHA(head) {
		return nil, errors.New("invalid commit")
	}
	b, _, err := boundedOutput(gitCommand(root, "rev-list", "--max-count="+strconv.Itoa(limit+1), head, "^"+base), int64(limit+1)*66)
	if err != nil {
		return nil, fmt.Errorf("listing commits: %w", err)
	}
	out := map[string]bool{}
	for line := range strings.FieldsSeq(string(b)) {
		out[line] = true
	}
	if len(out) > limit {
		return nil, nil
	}
	return out, nil
}

// DiffPaths lists the files that differ between two commits. A renamed file
// counts under both names.
func DiffPaths(ctx context.Context, root, base, head string) ([]string, error) {
	if !ValidSHA(base) || !ValidSHA(head) {
		return nil, errors.New("invalid commit")
	}
	out, err := runGit(ctx, root, "diff", "--name-only", "--no-renames", "--no-ext-diff", "-z", base, head, "--")
	if err != nil {
		return nil, err
	}
	return strings.FieldsFunc(out, func(r rune) bool { return r == 0 }), nil
}

// CommitExists reports whether sha names a commit in the repository.
func CommitExists(root, sha string) bool {
	if !ValidSHA(sha) {
		return false
	}
	return gitCommand(root, "cat-file", "-e", sha+"^{commit}").Run() == nil
}

// BlameLine says which commit last changed one line.
type BlameLine struct {
	// Commit is empty when the line is not committed yet.
	Commit string
	// Path and Line locate the line in Commit's version of the file.
	Path string
	Line int
}

// Blame attributes every line of path in rev, or of the working-tree file when
// rev is empty, to the commit that last changed it. Lines moved within the
// file are followed.
func Blame(root, rev, path string) ([]BlameLine, error) {
	return blame(root, rev, path, nil)
}

// BlameContents locates the committed origins of a captured working file.
// Passing the bytes explicitly keeps the result tied to the caller's snapshot.
func BlameContents(root, path, content string) ([]BlameLine, error) {
	return blame(root, "", path, strings.NewReader(content))
}

func blame(root, rev, path string, input io.Reader) ([]BlameLine, error) {
	args := []string{"blame", "--line-porcelain", "-M"}
	if input != nil {
		args = append(args, "--contents", "-")
	}
	if rev != "" {
		if !ValidSHA(rev) {
			return nil, errors.New("invalid commit")
		}
		args = append(args, rev)
	}
	args = append(args, "--", path)
	cmd := gitCommand(root, args...)
	cmd.Stdin = input
	b, truncated, err := boundedOutput(cmd, 256<<20)
	if err != nil {
		return nil, fmt.Errorf("blaming %s: %w", path, err)
	}
	if truncated {
		return nil, errors.New("blame output too large")
	}
	var out []BlameLine
	scanner := bufio.NewScanner(bytes.NewReader(b))
	scanner.Buffer(make([]byte, 64<<10), 16<<20)
	var current BlameLine
	expectHeader := true
	for scanner.Scan() {
		line := scanner.Text()
		if expectHeader {
			fields := strings.Fields(line)
			if len(fields) < 3 || !ValidSHA(fields[0]) {
				return nil, errors.New("unexpected blame output")
			}
			current = BlameLine{Commit: fields[0], Path: path}
			current.Line, err = strconv.Atoi(fields[1])
			if err != nil || current.Line < 1 {
				return nil, errors.New("unexpected blame output")
			}
			if ZeroSHA(current.Commit) {
				current.Commit = ""
			}
			expectHeader = false
			continue
		}
		if strings.HasPrefix(line, "\t") {
			out = append(out, current)
			expectHeader = true
			continue
		}
		if name, ok := strings.CutPrefix(line, "filename "); ok {
			// Git surrounds unusual paths with double quotes and escapes
			// quotes, controls and UTF-8 bytes in its C-style format.
			if strings.HasPrefix(name, "\"") {
				name, err = strconv.Unquote(name)
				if err != nil {
					return nil, errors.New("invalid quoted path in blame output")
				}
			}
			if name == "" || strings.ContainsRune(name, 0) {
				return nil, errors.New("invalid path in blame output")
			}
			current.Path = name
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	return out, nil
}
