package policy

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/UseTrace-SI/trace-cli/internal/gitx"
	"github.com/UseTrace-SI/trace-cli/internal/manifest"
)

// Silence says which files shared evidence must not mention.
type Silence struct {
	root     string
	globs    []string
	ignore   []string
	excluded func(string) bool
}

// Reason is why nothing may be said about file, or "" when nothing speaks
// against it.
func (s *Silence) Reason(file string) string {
	if file == "" {
		return ""
	}
	if s.excluded(file) {
		return "the file is excluded from Trace"
	}
	for _, glob := range s.globs {
		if Match(glob, file) {
			return File + " says " + NoShare + " " + glob
		}
	}
	return ""
}

// ID changes with the rules.
func (s *Silence) ID() string {
	return strings.Join(s.globs, "\n") + "\x00" + strings.Join(s.ignore, "\x00")
}

// Sharing reads which files `trace evidence` must stay silent about when it
// shares something.
//
// The rules of three versions hold together: the files as they are now, the
// commit that is checked out and the trusted branch. A change can add a rule,
// and dropping one takes effect only on the trusted branch. Rules that cannot
// be read are an error, because nobody can tell what they forbid.
func Sharing(ctx context.Context, root string) (*Silence, error) {
	s := &Silence{root: root}
	switch text, err := os.ReadFile(filepath.Join(root, File)); {
	case err == nil:
		if err := s.add(Parse(text)); err != nil {
			return nil, err
		}
	case !errors.Is(err, fs.ErrNotExist):
		return nil, err
	}
	var commits []string // none before the first one
	for _, find := range []func(string) (string, error){gitx.TrustedTip, gitx.Head} {
		if commit, err := find(root); err == nil && !slices.Contains(commits, commit) {
			commits = append(commits, commit)
		}
	}
	for _, commit := range commits {
		if err := s.at(ctx, commit); err != nil {
			return nil, err
		}
	}
	var err error
	if s.excluded, err = manifest.PathExclusions(root, s.ignore...); err != nil {
		return nil, fmt.Errorf("reading path exclusions: %w", err)
	}
	return s, nil
}

// Receiving is the same for what others say, by the rules of the trusted
// branch alone. A change under review could hide the findings about it
// otherwise, by adding a rule.
func Receiving(ctx context.Context, root string) (*Silence, error) {
	s := &Silence{root: root}
	if tip, err := gitx.TrustedTip(root); err == nil {
		if err := s.at(ctx, tip); err != nil {
			return nil, err
		}
	}
	var err error
	if s.excluded, err = manifest.CommittedExclusions(s.ignore...); err != nil {
		return nil, fmt.Errorf("reading path exclusions: %w", err)
	}
	return s, nil
}

func (s *Silence) add(rules []Rule, err error) error {
	for _, r := range rules {
		if r.Kind == NoShare {
			s.globs = append(s.globs, r.Glob)
		}
	}
	if errors.Is(err, ErrNoRules) {
		return nil
	}
	return err
}

func (s *Silence) at(ctx context.Context, commit string) error {
	ignore, err := gitx.CommittedPathPolicy(ctx, s.root, commit)
	if err != nil {
		return fmt.Errorf("reading path exclusions: %w", err)
	}
	s.ignore = append(s.ignore, ignore)
	_, ok, err := gitx.BlobAt(s.root, commit, File)
	if err != nil || !ok {
		return err
	}
	return s.add(Load(s.root, commit))
}
