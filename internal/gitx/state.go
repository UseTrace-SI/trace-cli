package gitx

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/UseTrace-SI/trace-cli/internal/manifest"
)

// WorktreeState describes the files a command run in root would read.
type WorktreeState struct {
	Head string
	// Clean is true when tracked files match Head and nothing is untracked.
	// Files Git ignores are not looked at.
	Clean bool
	// Fingerprint changes when Head, a tracked file or an untracked file does.
	Fingerprint string
	// ChangedPath is one example for local diagnostics. Never persist it.
	ChangedPath string
}

// ReadWorktreeState reads the state without writing to the repository. The
// untracked files in ignore, named from the repository's root, do not count:
// the output of a command is not what it read.
func ReadWorktreeState(ctx context.Context, root string, ignore ...string) (WorktreeState, error) {
	run := func(args ...string) (string, error) {
		return runGit(ctx, root, append([]string{"--no-optional-locks"}, args...)...)
	}
	var s WorktreeState
	h := sha256.New()
	diffBase := "HEAD"
	if head, err := Head(root); err == nil {
		s.Head = head
	} else {
		diffBase = "--cached"
	}
	io.WriteString(h, s.Head)
	status, err := run("status", "--porcelain=v2", "-z", "--untracked-files=all")
	if err != nil {
		return s, fmt.Errorf("reading the working tree state: %w", err)
	}
	for _, name := range ignore {
		status = strings.Replace("\x00"+status, "\x00? "+name+"\x00", "\x00", 1)[1:]
	}
	s.Clean = strings.Trim(status, "\x00\n ") == ""
	if !s.Clean {
		s.ChangedPath = firstChangedPath(status)
		io.WriteString(h, status)
		diff, err := run("diff", "--no-ext-diff", "--no-textconv", "--binary", diffBase, "--")
		if err != nil {
			return s, fmt.Errorf("reading working tree changes: %w", err)
		}
		io.WriteString(h, diff)
		untracked, err := run("ls-files", "--others", "--exclude-standard", "-z")
		if err != nil {
			return s, fmt.Errorf("listing untracked files: %w", err)
		}
		for _, name := range strings.Split(untracked, "\x00") {
			if name != "" && !slices.Contains(ignore, name) {
				hashUntracked(h, root, name)
			}
		}
	}
	s.Fingerprint = hex.EncodeToString(h.Sum(nil))
	return s, nil
}

// firstChangedPath reads the first porcelain v2 record. With -z the path is
// literal, including spaces, and a rename lists its new path first.
func firstChangedPath(status string) string {
	record, _, _ := strings.Cut(status, "\x00")
	kind, _, _ := strings.Cut(record, " ")
	var fields int
	switch kind {
	case "?":
		fields = 1
	case "1":
		fields = 8
	case "2":
		fields = 9
	case "u":
		fields = 10
	default:
		return ""
	}
	for range fields {
		_, record, _ = strings.Cut(record, " ")
	}
	return strings.Clone(record)
}

// maxHashedUntracked bounds the content read for one untracked file; a larger
// one is identified by its size and modification time.
const maxHashedUntracked = 16 << 20

func hashUntracked(h io.Writer, root, name string) {
	path := filepath.Join(root, filepath.FromSlash(name))
	info, err := os.Lstat(path)
	if err != nil {
		fmt.Fprintf(h, "\x00%s missing", name)
		return
	}
	fmt.Fprintf(h, "\x00%s %s %d ", name, info.Mode(), info.Size())
	if !info.Mode().IsRegular() || info.Size() > maxHashedUntracked || manifest.SecretPath(name) {
		fmt.Fprintf(h, "%d", info.ModTime().UnixNano())
		return
	}
	f, err := os.Open(path)
	if err != nil {
		io.WriteString(h, "unreadable")
		return
	}
	defer f.Close()
	_, _ = io.Copy(h, f)
}

// CloneAt makes a throwaway checkout of rev in dir that shares root's objects.
// Nothing in root changes. Ignored files, such as installed packages, are not
// in it.
func CloneAt(ctx context.Context, root, rev, dir string) error {
	if _, err := runGit(ctx, root, "clone", "--quiet", "--shared", "--no-checkout", "--", root, dir); err != nil {
		return fmt.Errorf("copying the repository: %w", err)
	}
	if _, err := runGit(ctx, dir, "-c", "core.hooksPath="+os.DevNull, "checkout", "--quiet", "--detach", rev); err != nil {
		return fmt.Errorf("checking out %s: %w", rev, err)
	}
	return nil
}

// TrustedBase finds the commit a change started from, where rules the change
// itself cannot edit are read. named is the branch it was measured against,
// or "" when there is none and the current commit is returned.
func TrustedBase(root string) (sha, named string, err error) {
	_, base, named, err := trustedBranch(root)
	return base, named, err
}

// TrustedTip is the latest commit, as far as it was fetched, of the branch
// that TrustedBase measures against. What must hold for older changes too is
// read there, such as which keys no longer count.
func TrustedTip(root string) (sha string, err error) {
	tip, _, _, err := trustedBranch(root)
	return tip, err
}

func trustedBranch(root string) (tip, base, named string, err error) {
	head, err := Head(root)
	if err != nil {
		return "", "", "", err
	}
	for _, ref := range []string{"refs/remotes/origin/HEAD", "refs/remotes/origin/main", "refs/remotes/origin/master", "refs/heads/main", "refs/heads/master"} {
		tip, err := RevParse(root, ref)
		if err != nil {
			continue
		}
		base, err := MergeBase(root, tip, head)
		if err != nil || base == "" {
			continue
		}
		return tip, base, strings.TrimPrefix(strings.TrimPrefix(ref, "refs/remotes/"), "refs/heads/"), nil
	}
	return head, head, "", nil
}
