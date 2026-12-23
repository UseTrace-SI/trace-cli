package explain

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"

	"github.com/UseTrace-SI/trace-cli/internal/gitx"
)

// Resolve turns the address of a line into a file and a commit of this
// repository. With fetch it gets a missing commit and the Trace notes from the
// remote; no branch moves and nothing is checked out. The notes it returns say
// what to know about the version that was chosen.
func (t Target) Resolve(ctx context.Context, root string, fetch bool) (_ Target, notes []string, err error) {
	remotes, err := gitx.Remotes(ctx, root)
	if err != nil {
		return t, nil, err
	}
	link := t.Link
	if link == nil {
		remote := mainRemote(remotes)
		missing := gitx.ValidSHA(t.Rev) && !gitx.HasCommit(ctx, root, t.Rev)
		switch {
		case missing && !fetch:
			return t, nil, fmt.Errorf("commit %s is not in this clone; add --fetch to get it", short(t.Rev))
		case !fetch:
			return t, nil, nil
		case remote.Name == "":
			return t, nil, errors.New("--fetch needs a remote, and this repository has none")
		case missing:
			if err := gitx.FetchCommit(ctx, root, remote.Name, t.Rev); err != nil {
				return t, nil, fmt.Errorf("getting commit %s: %w", short(t.Rev), err)
			}
		}
		return t, fetchNotes(ctx, root, remote.Name), nil
	}
	remote := link.remote(remotes)
	sha := link.Commit
	switch {
	case remote == "" && (sha == "" || !gitx.HasCommit(ctx, root, sha)):
		return t, nil, fmt.Errorf("the address is of %s, which is not a remote of this checkout; run this in a clone of it, or name the clone with --repo", link.Repo)
	case remote == "":
		notes = append(notes, "this checkout has no remote for "+link.Repo+", but it has the commit, so the code is the same")
	case link.Pull > 0 && sha == "":
		if !fetch {
			return t, nil, fmt.Errorf("add --fetch to ask %s for the latest commit of pull request %d", remote, link.Pull)
		}
		ref := fmt.Sprintf("refs/pull/%d/head", link.Pull)
		refs, err := gitx.RemoteRefs(ctx, root, remote, ref)
		if err != nil {
			return t, nil, fmt.Errorf("asking %s for pull request %d: %w", remote, link.Pull, err)
		}
		if sha = refs[ref]; sha == "" {
			return t, nil, fmt.Errorf("%s has no pull request %d, or you may not read it", remote, link.Pull)
		}
	case sha == "":
		var branch string
		if branch, sha, t.File, err = link.branch(ctx, root, remote, fetch); err != nil {
			return t, nil, err
		}
		at := " now"
		if !fetch {
			at = " since the last fetch"
		}
		notes = append(notes, fmt.Sprintf("the address follows %s, which is at %s%s; press y on GitHub for one that stays", branch, short(sha), at))
	}
	if !gitx.HasCommit(ctx, root, sha) {
		if !fetch {
			return t, nil, fmt.Errorf("commit %s is not in this clone; add --fetch to get it from %s", short(sha), remote)
		}
		if err := gitx.FetchCommit(ctx, root, remote, sha); err != nil {
			return t, nil, fmt.Errorf("getting commit %s: %w", short(sha), err)
		}
	}
	if fetch && remote != "" {
		notes = append(notes, fetchNotes(ctx, root, remote)...)
	}
	if link.removed {
		if link.before == "" && link.Commit == "" {
			return t, nil, errors.New("the left side of a pull request is the code before it; name the line there with FILE:LINE --rev BASE")
		}
		after := sha
		if sha = link.before; sha == "" {
			parents, err := gitx.Parents(root, after)
			if err != nil {
				return t, nil, err
			}
			if len(parents) == 0 {
				return t, nil, errors.New("the commit has no earlier version of the file")
			}
			sha = parents[0]
		}
		notes = append(notes, "the line is from before "+short(after)+", which removed or replaced it")
	}
	if link.pathHash != "" {
		if t.File, err = fileByHash(ctx, root, sha, link.pathHash); err != nil {
			return t, nil, err
		}
	}
	if link.EndLine > t.Line {
		notes = append(notes, fmt.Sprintf("the address marks lines %d to %d; this is about line %d", t.Line, link.EndLine, t.Line))
	}
	t.Rev = sha
	return t, notes, nil
}

// remote names the remote that the address belongs to, or "".
func (l *Link) remote(remotes []gitx.Remote) string {
	for _, r := range remotes {
		for _, url := range r.URLs {
			if host, name, ok := RemoteRepository(url); ok && host == l.Host && strings.EqualFold(name, l.Repo) {
				return r.Name
			}
		}
	}
	return ""
}

// mainRemote is origin, or else the first one.
func mainRemote(remotes []gitx.Remote) gitx.Remote {
	for _, r := range remotes {
		if r.Name == "origin" {
			return r
		}
	}
	if len(remotes) > 0 {
		return remotes[0]
	}
	return gitx.Remote{}
}

// fetchNotes gets the repository's Trace notes. The line can be explained
// without them, so a failure is only mentioned.
func fetchNotes(ctx context.Context, root, remote string) []string {
	status, err := gitx.FetchNotes(ctx, root, remote)
	switch {
	case err != nil:
		return []string{"the Trace notes of " + remote + " could not be fetched: " + err.Error()}
	case status == gitx.NoRemoteNotes:
		return []string{remote + " has no Trace notes"}
	}
	return nil
}

// branch splits REF/PATH where a branch or tag of the remote ends.
func (l *Link) branch(ctx context.Context, root, remote string, fetch bool) (name, sha, file string, err error) {
	var refs map[string]string
	if fetch {
		if refs, err = gitx.RemoteRefs(ctx, root, remote, "refs/heads/*", "refs/tags/*"); err != nil {
			return "", "", "", fmt.Errorf("asking %s for its branches: %w", remote, err)
		}
	}
	for at := range len(l.refPath) {
		if l.refPath[at] != '/' || at == len(l.refPath)-1 {
			continue
		}
		name, file = l.refPath[:at], l.refPath[at+1:]
		places := []string{"refs/remotes/" + remote + "/" + name, "refs/tags/" + name}
		if fetch {
			places[0] = "refs/heads/" + name
		}
		for _, ref := range places {
			if sha = refs[ref]; !fetch {
				sha, _ = gitx.ResolveCommit(ctx, root, ref)
			}
			if sha != "" {
				return name, sha, file, nil
			}
		}
	}
	if !fetch {
		return "", "", "", fmt.Errorf("this clone knows no branch or tag of %s that fits the address; add --fetch to ask it", remote)
	}
	return "", "", "", fmt.Errorf("%s has no branch or tag that fits the address", remote)
}

func fileByHash(ctx context.Context, root, sha, hash string) (string, error) {
	files, err := gitx.FilesAt(ctx, root, sha)
	if err != nil {
		return "", err
	}
	for _, file := range files {
		if sum := sha256.Sum256([]byte(file)); hex.EncodeToString(sum[:]) == hash {
			return file, nil
		}
	}
	return "", fmt.Errorf("commit %s does not have the file of this address; name it yourself with FILE:LINE --rev COMMIT", short(sha))
}

func short(sha string) string { return sha[:min(8, len(sha))] }
