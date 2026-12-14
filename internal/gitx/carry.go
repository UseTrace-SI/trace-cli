package gitx

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// RangeBlameLine says which commit of a range last changed one line. Commit
// is empty for a line that already existed at the range's base.
type RangeBlameLine struct {
	Commit string
	// Path and Line locate the line in Commit's version of the file.
	Path string
	Line int
}

// BlameRange attributes every line of path in head to the commit in
// base..head that last changed it. Lines older than base have no commit.
// Lines moved within the file are followed.
func BlameRange(root, base, head, path string) ([]RangeBlameLine, error) {
	if !ValidSHA(base) || !ValidSHA(head) {
		return nil, errors.New("invalid commit")
	}
	cmd := gitCommand(root, "blame", "--line-porcelain", "-M", base+".."+head, "--", path)
	b, truncated, err := boundedOutput(cmd, 256<<20)
	if err != nil {
		return nil, fmt.Errorf("blaming %s: %w", path, err)
	}
	if truncated {
		return nil, errors.New("blame output too large")
	}
	var out []RangeBlameLine
	sc := bufio.NewScanner(bytes.NewReader(b))
	sc.Buffer(make([]byte, 64<<10), 16<<20)
	var cur RangeBlameLine
	header := true
	for sc.Scan() {
		line := sc.Text()
		if header {
			fields := strings.Fields(line)
			if len(fields) < 3 || !ValidSHA(fields[0]) {
				return nil, errors.New("unexpected blame output")
			}
			cur = RangeBlameLine{Commit: fields[0], Path: path}
			if cur.Line, err = strconv.Atoi(fields[1]); err != nil || cur.Line < 1 {
				return nil, errors.New("unexpected blame output")
			}
			header = false
			continue
		}
		switch {
		case strings.HasPrefix(line, "\t"):
			out = append(out, cur)
			header = true
		case line == "boundary":
			cur.Commit = ""
		case strings.HasPrefix(line, "filename "):
			name := strings.TrimPrefix(line, "filename ")
			if strings.HasPrefix(name, "\"") {
				if name, err = strconv.Unquote(name); err != nil {
					return nil, errors.New("invalid quoted path in blame output")
				}
			}
			if name == "" || strings.ContainsRune(name, 0) {
				return nil, errors.New("invalid path in blame output")
			}
			cur.Path = name
		}
	}
	return out, sc.Err()
}

// BlobAt returns the ID of path's blob in commit rev. ok is false when rev
// has no file at path.
func BlobAt(root, rev, path string) (blob string, ok bool, err error) {
	if !ValidSHA(rev) {
		return "", false, errors.New("invalid commit")
	}
	out, err := gitCommand(root, "ls-tree", "-z", "--full-tree", rev, "--", path).Output()
	if err != nil {
		return "", false, fmt.Errorf("listing %s: %w", path, err)
	}
	for entry := range strings.SplitSeq(string(out), "\x00") {
		meta, name, found := strings.Cut(entry, "\t")
		fields := strings.Fields(meta)
		if !found || name != path || len(fields) != 3 || fields[1] != "blob" || !ValidSHA(fields[2]) {
			continue
		}
		return fields[2], true, nil
	}
	return "", false, nil
}

// LineMap maps each line of blob b to the line of blob a it is unchanged
// from: out[i] is the a line for b line i+1, or 0 for a line b added or
// changed. n is the number of lines in b.
func LineMap(root, a, b string, n int) ([]int, error) {
	out := make([]int, n)
	if a == b {
		for i := range out {
			out[i] = i + 1
		}
		return out, nil
	}
	if !ValidSHA(a) || !ValidSHA(b) {
		return nil, errors.New("invalid blob")
	}
	diff, truncated, err := boundedOutput(gitCommand(root, "diff", "-U0", "--no-color", "--no-ext-diff",
		"--no-textconv", "--diff-algorithm=histogram", a, b), 256<<20)
	if err != nil {
		return nil, fmt.Errorf("comparing blobs: %w", err)
	}
	if truncated {
		return nil, errors.New("diff output too large")
	}
	// Lines between hunks are unchanged; their offset changes at each hunk.
	oldNext, newNext := 1, 1
	fill := func(upTo int) {
		for ; newNext < upTo && newNext <= n; newNext++ {
			out[newNext-1] = oldNext
			oldNext++
		}
	}
	sc := bufio.NewScanner(bytes.NewReader(diff))
	sc.Buffer(make([]byte, 64<<10), 16<<20)
	for sc.Scan() {
		t := sc.Text()
		if !strings.HasPrefix(t, "@@ ") {
			continue
		}
		fields := strings.Fields(t)
		if len(fields) < 3 {
			return nil, fmt.Errorf("parsing diff hunk %q", t)
		}
		oldStart, oldCount, err1 := hunkRange(fields[1], "-")
		newStart, newCount, err2 := hunkRange(fields[2], "+")
		if err1 != nil || err2 != nil {
			return nil, fmt.Errorf("parsing diff hunk %q", t)
		}
		// An empty side names the line before the hunk.
		if oldCount == 0 {
			oldStart++
		}
		if newCount == 0 {
			newStart++
		}
		fill(newStart)
		oldNext, newNext = oldStart+oldCount, newStart+newCount
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	fill(n + 1)
	return out, nil
}

func hunkRange(field, sign string) (start, count int, err error) {
	s, ok := strings.CutPrefix(field, sign)
	if !ok {
		return 0, 0, errors.New("bad hunk")
	}
	c := "1"
	if i := strings.IndexByte(s, ','); i >= 0 {
		s, c = s[:i], s[i+1:]
	}
	if start, err = strconv.Atoi(s); err != nil {
		return 0, 0, err
	}
	count, err = strconv.Atoi(c)
	return start, count, err
}

// CountLines returns the number of lines in a blob, counting a last line
// without a newline.
func CountLines(root, blob string) (int, error) {
	if !ValidSHA(blob) {
		return 0, errors.New("invalid blob")
	}
	b, truncated, err := boundedOutput(gitCommand(root, "cat-file", "blob", blob), 64<<20)
	if err != nil {
		return 0, fmt.Errorf("reading blob: %w", err)
	}
	if truncated {
		return 0, errors.New("file too large")
	}
	n := bytes.Count(b, []byte{'\n'})
	if len(b) > 0 && b[len(b)-1] != '\n' {
		n++
	}
	return n, nil
}

// MergeBase returns the best common ancestor of a and b.
func MergeBase(root, a, b string) (string, error) {
	if !ValidSHA(a) || !ValidSHA(b) {
		return "", errors.New("invalid commit")
	}
	out, err := gitCommand(root, "merge-base", a, b).Output()
	if err != nil {
		return "", fmt.Errorf("finding the merge base: %w", err)
	}
	sha := strings.TrimSpace(string(out))
	if !ValidSHA(sha) {
		return "", errors.New("unexpected merge base")
	}
	return sha, nil
}

// Parents returns a commit's parents in order.
func Parents(root, sha string) ([]string, error) {
	if !ValidSHA(sha) {
		return nil, errors.New("invalid commit")
	}
	out, err := gitCommand(root, "rev-list", "--parents", "-n", "1", sha).Output()
	if err != nil {
		return nil, fmt.Errorf("reading parents: %w", err)
	}
	fields := strings.Fields(string(out))
	if len(fields) == 0 || fields[0] != sha {
		return nil, errors.New("unexpected rev-list output")
	}
	return fields[1:], nil
}
