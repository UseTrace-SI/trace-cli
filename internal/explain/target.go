package explain

import (
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/UseTrace-SI/trace-cli/internal/gitx"
)

// Target is the line somebody asks about.
type Target struct {
	// File is a path as typed, or as a link names it.
	File string
	Line int
	// Rev is a commit, a branch or a tag. Empty means the files as they are now.
	Rev string
	// Link is set when a web address named the line.
	Link *Link
}

// Link is what the address of a line on GitHub says.
type Link struct {
	Host string
	Repo string // OWNER/NAME
	// Pull is the number of a pull request whose latest commit is meant.
	Pull int
	// Commit is set when the address names one.
	Commit string
	// refPath is REF/PATH of a page that names a branch. Both can hold slashes,
	// so only the repository can tell where one ends.
	refPath string
	// pathHash is the SHA-256 of the file's path, which is all that the address
	// of a line in a diff says about the file.
	pathHash string
	// removed is set for a line on the left side of a diff, and before is the
	// commit of that side when the address names it.
	removed bool
	before  string
	// EndLine is the last line when the address marks several.
	EndLine int
}

// plainName is a path that every shell reads as one word.
var plainName = regexp.MustCompile(`^[A-Za-z0-9_.][A-Za-z0-9_.+/-]*$`)

// Argument is FILE:LINE for a command that people copy. Whoever makes a pull
// request chooses its file names, so a name that a shell could read as more
// than a name is not repeated.
func Argument(file string, line int) string {
	if !plainName.MatchString(file) {
		return "FILE:LINE"
	}
	return fmt.Sprintf("%s:%d", file, line)
}

const usage = "name a line as FILE:LINE, or give the address of a line on GitHub"

// ParseTarget reads FILE:LINE or the address of a line on GitHub: on a file's
// page, in a commit or in a pull request.
func ParseTarget(arg string) (Target, error) {
	if strings.HasPrefix(arg, "https://") || strings.HasPrefix(arg, "http://") {
		return parseLink(arg)
	}
	pos := strings.LastIndex(arg, ":")
	if pos < 1 {
		return Target{}, errors.New(usage)
	}
	line, err := strconv.Atoi(arg[pos+1:])
	if err != nil || line < 1 {
		return Target{}, fmt.Errorf("%q is not a line number; %s", arg[pos+1:], usage)
	}
	return Target{File: arg[:pos], Line: line}, nil
}

func parseLink(arg string) (Target, error) {
	unsupported := errors.New("this is not the address of a line on GitHub; copy it from the line number in a file, a commit or a pull request")
	u, err := url.Parse(arg)
	if err != nil {
		return Target{}, unsupported
	}
	var parts []string
	for part := range strings.SplitSeq(strings.Trim(u.EscapedPath(), "/"), "/") {
		if part, err = url.PathUnescape(part); err != nil {
			return Target{}, unsupported
		}
		parts = append(parts, part)
	}
	if len(parts) < 4 {
		return Target{}, unsupported
	}
	link := &Link{Host: strings.ToLower(u.Hostname()), Repo: parts[0] + "/" + parts[1]}
	t := Target{Link: link}
	switch kind, rest := parts[2], parts[3:]; {
	case (kind == "blob" || kind == "blame") && len(rest) > 1:
		if gitx.ValidSHA(rest[0]) {
			link.Commit, t.File = rest[0], strings.Join(rest[1:], "/")
		} else {
			link.refPath = strings.Join(rest, "/")
		}
		t.Line, link.EndLine, err = lineAnchor(u.Fragment)
	case kind == "commit" && gitx.ValidSHA(rest[0]):
		link.Commit = rest[0]
		err = t.diffAnchor(u.Fragment)
	case kind == "pull" && len(rest) > 1 && (rest[1] == "files" || rest[1] == "changes" || rest[1] == "commits"):
		if link.Pull, err = strconv.Atoi(rest[0]); err != nil || link.Pull < 1 {
			return Target{}, unsupported
		}
		if len(rest) > 2 {
			// One commit of the pull request, or a range that ends in one.
			first, last, ranged := strings.Cut(rest[2], "..")
			if !ranged {
				first, last = "", rest[2]
			}
			if !gitx.ValidSHA(last) {
				return Target{}, unsupported
			}
			if gitx.ValidSHA(first) {
				link.before = first
			}
			link.Commit = last
		}
		err = t.diffAnchor(u.Fragment)
	default:
		return Target{}, unsupported
	}
	if err != nil {
		return Target{}, err
	}
	return t, nil
}

var errNoLine = errors.New("the address names no line; click the line's number on GitHub and copy the address again")

// lineAnchor reads L42, L42-L50 and L42C5-L50C2.
func lineAnchor(fragment string) (first, last int, err error) {
	from, to, _ := strings.Cut(fragment, "-")
	if first, err = lineNumber(from, "L"); err != nil {
		return 0, 0, err
	}
	if to == "" {
		return first, first, nil
	}
	if last, err = lineNumber(to, "L"); err != nil || last < first {
		return 0, 0, errNoLine
	}
	return first, last, nil
}

func lineNumber(s, prefix string) (int, error) {
	digits, ok := strings.CutPrefix(s, prefix)
	digits, _, _ = strings.Cut(digits, "C")
	n, err := strconv.Atoi(digits)
	if !ok || err != nil || n < 1 {
		return 0, errNoLine
	}
	return n, nil
}

// diffAnchor reads diff-HASHR42 and diff-HASHL42-R50, where HASH is the
// SHA-256 of the file's path, R the new and L the old side of the diff.
func (t *Target) diffAnchor(fragment string) (err error) {
	rest, ok := strings.CutPrefix(fragment, "diff-")
	if !ok || len(rest) < 66 || strings.Trim(rest[:64], "0123456789abcdef") != "" {
		return errNoLine
	}
	side := rest[64:65]
	if side != "L" && side != "R" {
		return errNoLine
	}
	t.Link.pathHash, t.Link.removed = rest[:64], side == "L"
	from, to, _ := strings.Cut(rest[64:], "-")
	if t.Line, err = lineNumber(from, side); err != nil {
		return err
	}
	t.Link.EndLine = t.Line
	if last, err := lineNumber(to, side); err == nil && last > t.Line {
		t.Link.EndLine = last
	}
	return nil
}

// RemoteRepository reads HOST and OWNER/NAME from the address of a Git remote.
func RemoteRepository(raw string) (host, name string, ok bool) {
	raw = strings.TrimSpace(raw)
	if !strings.Contains(raw, "://") {
		// git@github.com:owner/name.git
		at, path, found := strings.Cut(raw, ":")
		if !found || strings.ContainsAny(at, `/\`) || len(at) < 2 {
			return "", "", false
		}
		_, host, found = strings.Cut(at, "@")
		if !found {
			host = at
		}
		name = path
	} else {
		u, err := url.Parse(raw)
		if err != nil || u.Hostname() == "" {
			return "", "", false
		}
		host, name = u.Hostname(), u.Path
	}
	name = strings.TrimSuffix(strings.Trim(name, "/"), ".git")
	if strings.Count(name, "/") < 1 {
		return "", "", false
	}
	return strings.ToLower(host), name, true
}
