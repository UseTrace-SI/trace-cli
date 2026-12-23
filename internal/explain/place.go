package explain

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/UseTrace-SI/trace-cli/internal/attribution"
	"github.com/UseTrace-SI/trace-cli/internal/gitx"
	"github.com/UseTrace-SI/trace-cli/internal/manifest"
	"github.com/UseTrace-SI/trace-cli/internal/repo"
)

// Place is a line in one version of a file.
type Place struct {
	File string
	Line int
	// Revision is the commit of that version. Empty means the file as it is now.
	Revision string
	// Text is the whole file.
	Text string
}

// Code is the line itself.
func (p Place) Code() string {
	lines := strings.Split(strings.TrimSuffix(p.Text, "\n"), "\n")
	if p.Line < 1 || p.Line > len(lines) {
		return ""
	}
	return strings.TrimSuffix(lines[p.Line-1], "\r")
}

var (
	errExcluded = errors.New("file is excluded from Trace")
	errOutside  = errors.New("line is outside the file")
	errNoFile   = errors.New("--rev requires a file of the repository, such as a repository-relative path")
)

// maxFile bounds the file a line is looked up in. Attribution reads at most
// attribution.MaxTextBytes and calls the origin uncertain above that.
const maxFile = 64 << 20

// Find looks up the line that a target names. As in Git, a relative path
// starts in dir when that is inside the repository and the file is there.
// Otherwise it starts at the repository's root.
func Find(ctx context.Context, root, dir string, t Target) (Place, error) {
	if t.Line < 1 {
		return Place{}, errors.New("invalid line number")
	}
	place := Place{Line: t.Line}
	var err error
	if t.Rev != "" {
		place.File, place.Revision, place.Text, err = committed(ctx, root, dir, t)
	} else {
		place.File, place.Text, err = working(root, dir, t.File)
	}
	if err != nil {
		return Place{}, err
	}
	if place.Text == "" || t.Line > strings.Count(strings.TrimSuffix(place.Text, "\n"), "\n")+1 {
		return Place{}, errOutside
	}
	return place, nil
}

func working(root, dir, name string) (file, text string, err error) {
	names := []string{name}
	if dir != "" && !filepath.IsAbs(name) {
		names = []string{filepath.Join(dir, name), name}
	}
	for _, name := range names {
		if file, err = repo.RelativePath(root, name); err != nil {
			continue
		}
		if _, err = os.Stat(filepath.Join(root, filepath.FromSlash(file))); err == nil {
			break
		}
	}
	if file == "" || manifest.Excluded(file) {
		return "", "", errors.New("unsafe file path")
	}
	excluded, err := manifest.CaptureExcluded(root, file)
	if err != nil {
		return "", "", fmt.Errorf("reading path exclusions: %w", err)
	}
	if excluded {
		return "", "", errExcluded
	}
	f, err := os.Open(filepath.Join(root, filepath.FromSlash(file)))
	if err != nil {
		return "", "", fmt.Errorf("reading file: %w", err)
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxFile+1))
	if err != nil {
		return "", "", fmt.Errorf("reading file: %w", err)
	}
	if len(b) > maxFile {
		return "", "", fmt.Errorf("the file is larger than %d MiB", maxFile>>20)
	}
	return file, string(b), nil
}

func committed(ctx context.Context, root, dir string, t Target) (file, sha, text string, err error) {
	names, err := treePaths(root, dir, t.File)
	if err != nil {
		return "", "", "", err
	}
	if sha, err = gitx.ResolveCommit(ctx, root, t.Rev); err != nil {
		return "", "", "", err
	}
	ignore, err := gitx.CommittedPathPolicy(ctx, root, sha)
	if err != nil {
		return "", "", "", fmt.Errorf("reading committed path exclusions: %w", err)
	}
	excluded, err := manifest.PathExclusions(root, ignore)
	if err != nil {
		return "", "", "", fmt.Errorf("reading path exclusions: %w", err)
	}
	var b []byte
	var truncated bool
	for _, file = range names {
		if excluded(file) {
			return "", "", "", errExcluded
		}
		if b, truncated, err = gitx.RegularFile(ctx, root, sha, file, attribution.MaxTextBytes); !errors.Is(err, gitx.ErrNoFile) {
			break
		}
	}
	if err != nil {
		return "", "", "", err
	}
	if text = string(b); truncated || strings.ContainsRune(text, 0) || !utf8.ValidString(text) {
		return "", "", "", errors.New("the committed file is not readable text within the attribution size limit")
	}
	return file, sha, text, nil
}

// treePaths lists the paths that a name can mean in a commit, the likeliest
// first. The file need not exist now, so links are not followed.
func treePaths(root, dir, name string) ([]string, error) {
	if filepath.IsAbs(name) {
		rel, err := filepath.Rel(root, name)
		if err != nil {
			return nil, errNoFile
		}
		name = rel
	}
	name = path.Clean(filepath.ToSlash(name))
	if !filepath.IsLocal(name) || name == "." {
		return nil, errNoFile
	}
	names := []string{name}
	if dir != "" {
		if sub, err := repo.RelativePath(root, dir); err == nil {
			names = []string{path.Join(sub, name), name}
		}
	}
	return names, nil
}
