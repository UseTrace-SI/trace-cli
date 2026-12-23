package checks

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/UseTrace-SI/trace-cli/internal/evidence"
	"github.com/UseTrace-SI/trace-cli/internal/gitx"
)

// Change answers whether a commit belongs to a range of commits, also when
// Git has rewritten it since: an amended or rebased commit is found under its
// new name.
type Change struct {
	root, base, head string
	became           map[string][]Rewrite
	// commits are all of the range, when it has a base and is not too long.
	// Otherwise Git is asked for each commit.
	commits, asked map[string]bool
}

// Rewrite says that Git made commit Now out of commit Was.
type Rewrite struct {
	Was, Now, How string
	At            int64
}

// NewChange reads the rewrites that this computer recorded and those that
// others shared. With an empty base the range is everything up to head.
func NewChange(ctx context.Context, r evidence.Reader, root, base, head string) (*Change, error) {
	c := &Change{root: root, base: base, head: head, became: map[string][]Rewrite{}, asked: map[string]bool{"": false}}
	if base != "" {
		var err error
		if c.commits, err = gitx.Between(root, base, head, maxCommits); err != nil {
			return nil, err
		}
	}
	rows, err := r.DB.QueryContext(ctx, "SELECT old_sha,new_sha,kind,at FROM commit_rewrites ORDER BY at,id")
	if err != nil {
		return nil, fmt.Errorf("reading rewritten commits: %w", err)
	}
	for rows.Next() {
		var w Rewrite
		if err := rows.Scan(&w.Was, &w.Now, &w.How, &w.At); err != nil {
			return nil, errors.Join(err, rows.Close())
		}
		c.became[w.Was] = append(c.became[w.Was], w)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return nil, fmt.Errorf("reading rewritten commits: %w", err)
	}
	shared, err := r.List(ctx, evidence.Rewrite, "")
	if err != nil {
		return nil, err
	}
	for _, e := range shared {
		c.became[e.Rewrite.Was] = append(c.became[e.Rewrite.Was], Rewrite{Was: e.Rewrite.Was, Now: e.Revision, How: e.Rewrite.How, At: e.At})
	}
	return c, nil
}

// Findings reads the findings that can be about the range or are in one of
// the files. It reads all of them when the range has no list of its commits.
func (c *Change) Findings(ctx context.Context, r evidence.Reader, files []string) ([]evidence.State, error) {
	if c.commits == nil {
		return r.Findings(ctx, "")
	}
	names := slices.Collect(maps.Keys(c.commits))
	for was := range c.became {
		if !c.commits[was] && c.Has(was) {
			names = append(names, was)
		}
	}
	return r.About(ctx, names, files)
}

const (
	// maxRewrites bounds how many commits are looked at for one.
	maxRewrites = 200
	// maxCommits bounds the ranges that are read as a whole.
	maxCommits = 10_000
)

// Has reports whether commit, or what Git made out of it, is in the range.
func (c *Change) Has(commit string) bool {
	_, in := c.Trail(commit)
	return in
}

// Trail also lists the rewrites that lead from commit into the range.
func (c *Change) Trail(commit string) ([]Rewrite, bool) {
	return c.follow(commit, map[string]bool{})
}

func (c *Change) follow(commit string, seen map[string]bool) ([]Rewrite, bool) {
	if c.contains(commit) {
		return nil, true
	}
	if seen[commit] || len(seen) == maxRewrites {
		return nil, false
	}
	seen[commit] = true
	for _, w := range c.became[commit] {
		if rest, in := c.follow(w.Now, seen); in {
			return append([]Rewrite{w}, rest...), true
		}
	}
	return nil, false
}

func (c *Change) contains(commit string) bool {
	if c.commits != nil {
		return c.commits[commit]
	}
	in, known := c.asked[commit]
	if !known {
		in = gitx.IsAncestor(c.root, commit, c.head) && (c.base == "" || !gitx.IsAncestor(c.root, commit, c.base))
		c.asked[commit] = in
	}
	return in
}
