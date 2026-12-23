package gitx

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// Remote is a configured remote.
type Remote struct {
	Name string
	// URLs are the address as configured and, when url.*.insteadOf changes it,
	// the one that Git uses.
	URLs []string
}

// Remotes lists the configured remotes.
func Remotes(ctx context.Context, root string) ([]Remote, error) {
	names, err := runGit(ctx, root, "remote")
	if err != nil {
		return nil, err
	}
	var remotes []Remote
	for name := range strings.SplitSeq(strings.TrimSpace(names), "\n") {
		if name == "" {
			continue
		}
		r := Remote{Name: name}
		for _, args := range [][]string{{"config", "--get", "remote." + name + ".url"}, {"remote", "get-url", "--", name}} {
			url, err := runGit(ctx, root, args...)
			if url = strings.TrimSpace(url); err == nil && url != "" && !slices.Contains(r.URLs, url) {
				r.URLs = append(r.URLs, url)
			}
		}
		remotes = append(remotes, r)
	}
	return remotes, nil
}

// HasCommit reports whether the commit is in this clone.
func HasCommit(ctx context.Context, root, sha string) bool {
	got, err := ResolveCommit(ctx, root, sha)
	return err == nil && got == sha
}

// RemoteRefs asks a remote for its refs that match the patterns and returns
// the commit of each. An annotated tag gives the commit it names.
func RemoteRefs(ctx context.Context, root, remote string, patterns ...string) (map[string]string, error) {
	if err := checkRemote(ctx, root, remote); err != nil {
		return nil, err
	}
	out, err := runGit(ctx, root, append([]string{"ls-remote", "--quiet", "--", remote}, patterns...)...)
	if err != nil {
		return nil, err
	}
	refs := map[string]string{}
	for line := range strings.SplitSeq(strings.TrimSpace(out), "\n") {
		sha, ref, ok := strings.Cut(line, "\t")
		if !ok || !ValidSHA(sha) {
			continue
		}
		name, peeled := strings.CutSuffix(ref, "^{}")
		if _, known := refs[name]; !known || peeled {
			refs[name] = sha
		}
	}
	return refs, nil
}

// FetchCommit gets a commit and what it is based on from a remote. It moves
// no branch and checks out nothing.
func FetchCommit(ctx context.Context, root, remote, sha string) error {
	if !ValidSHA(sha) {
		return errors.New("invalid commit")
	}
	if err := checkRemote(ctx, root, remote); err != nil {
		return err
	}
	if _, err := runGit(ctx, root, "fetch", "--quiet", "--no-tags", "--no-write-fetch-head", "--", remote, sha); err != nil {
		return err
	}
	if !HasCommit(ctx, root, sha) {
		return fmt.Errorf("%s did not send commit %s", remote, sha)
	}
	return nil
}

// CurrentBranch names the branch that is checked out, "" when there is none.
func CurrentBranch(ctx context.Context, root string) string {
	out, err := runGit(ctx, root, "symbolic-ref", "--short", "--quiet", "HEAD")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
}
