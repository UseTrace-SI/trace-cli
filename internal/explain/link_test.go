package explain

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// gitRepo is a checkout driven by the real Git.
type gitRepo struct {
	t    *testing.T
	root string
}

func (r gitRepo) git(args ...string) string {
	r.t.Helper()
	out, err := exec.Command("git", append([]string{"-C", r.root}, args...)...).CombinedOutput()
	if err != nil {
		r.t.Fatalf("git %v: %v: %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func (r gitRepo) write(name, text string) {
	r.t.Helper()
	p := filepath.Join(r.root, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		r.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
		r.t.Fatal(err)
	}
}

func (r gitRepo) commit(message string) string {
	r.t.Helper()
	r.git("add", "-A")
	r.git("commit", "-q", "-m", message)
	return r.git("rev-parse", "HEAD")
}

func isolateGit(t *testing.T) {
	for _, kv := range [][2]string{{"GIT_AUTHOR_NAME", "Ada"}, {"GIT_AUTHOR_EMAIL", "ada@example.invalid"}, {"GIT_COMMITTER_NAME", "Ada"},
		{"GIT_COMMITTER_EMAIL", "ada@example.invalid"}, {"GIT_CONFIG_GLOBAL", os.DevNull}, {"GIT_CONFIG_NOSYSTEM", "1"}} {
		t.Setenv(kv[0], kv[1])
	}
}

func newGitRepo(t *testing.T) gitRepo {
	t.Helper()
	isolateGit(t)
	r := gitRepo{t, t.TempDir()}
	r.git("init", "-q", "-b", "main")
	return r
}

// The address of a line names a commit, a branch or a pull request. What it
// means is the same in every clone, with or without the network.
func TestResolveLinks(t *testing.T) {
	ada := newGitRepo(t)
	ada.write("src/a.go", "one\ntwo\n")
	first := ada.commit("first")
	ada.write("src/a.go", "one\nTWO\n")
	ada.write("src/b.go", "b\n")
	second := ada.commit("second")
	ada.git("tag", "-a", "v1", "-m", "v1")
	ada.git("checkout", "-q", "-b", "fix/retry")
	ada.write("src/a.go", "one\nTWO\nthree\n")
	fix := ada.commit("fix")

	bare := gitRepo{t, filepath.Join(t.TempDir(), "shop.git")}
	ada.git("init", "-q", "--bare", "-b", "main", bare.root)
	ada.git("push", "-q", bare.root, "main", "fix/retry", "v1")
	ben := gitRepo{t, filepath.Join(t.TempDir(), "ben")}
	ada.git("clone", "-q", bare.root, ben.root)
	ben.git("remote", "set-url", "origin", "https://github.com/acme/shop.git")
	ben.git("config", "url."+bare.root+".insteadOf", "https://github.com/acme/shop.git")
	// Pushed after Ben cloned: a branch, and the latest commit of a pull request.
	ada.git("checkout", "-q", "-b", "later")
	ada.write("src/a.go", "one\nTWO\nthree\nfour\n")
	late := ada.commit("late")
	ada.git("push", "-q", bare.root, "later", "later:refs/pull/7/head")

	const site = "https://github.com/acme/shop/"
	a := "#diff-" + pathHash("src/a.go")
	for _, tc := range []struct {
		name, arg string
		fetch     bool
		want      string // FILE:LINE COMMIT, or the error
		note      string
	}{
		{name: "a commit", arg: site + "blob/" + first + "/src/a.go#L2", want: "src/a.go:2 " + first},
		{name: "a branch with a slash", arg: site + "blob/fix/retry/src/a.go#L3", want: "src/a.go:3 " + fix, note: "the address follows fix/retry, which is at " + short(fix) + " since the last fetch"},
		{name: "a branch, asked now", arg: site + "blob/fix/retry/src/a.go#L3", fetch: true, want: "src/a.go:3 " + fix, note: "which is at " + short(fix) + " now"},
		{name: "a tag", arg: site + "blob/v1/src/a.go#L1", want: "src/a.go:1 " + second},
		{name: "a tag, asked now", arg: site + "blob/v1/src/a.go#L1", fetch: true, want: "src/a.go:1 " + second},
		{name: "an unknown branch", arg: site + "blob/later/src/a.go#L4", want: "this clone knows no branch or tag of origin that fits the address; add --fetch"},
		{name: "an unknown branch, asked now", arg: site + "blob/nope/src/a.go#L4", fetch: true, want: "origin has no branch or tag that fits the address"},
		{name: "a diff", arg: site + "commit/" + second + a + "R2", want: "src/a.go:2 " + second},
		{name: "the left side of a diff", arg: site + "commit/" + second + a + "L2", want: "src/a.go:2 " + first, note: "the line is from before " + short(second)},
		{name: "the left side of the first commit", arg: site + "commit/" + first + a + "L1", want: "the commit has no earlier version of the file"},
		{name: "a file that is not in the commit", arg: site + "commit/" + first + "#diff-" + pathHash("src/b.go") + "R1", want: "does not have the file of this address"},
		{name: "several lines", arg: site + "blob/" + second + "/src/a.go#L1-L2", want: "src/a.go:1 " + second, note: "the address marks lines 1 to 2; this is about line 1"},
		{name: "one commit of a pull request", arg: site + "pull/7/files/" + fix + a + "R3", want: "src/a.go:3 " + fix},
		{name: "a range of a pull request", arg: site + "pull/7/files/" + first + ".." + fix + a + "L2", want: "src/a.go:2 " + first},
		{name: "a pull request", arg: site + "pull/7/files" + a + "R4", want: "add --fetch to ask origin for the latest commit of pull request 7"},
		{name: "another repository", arg: "https://github.com/acme/other/blob/" + late + "/src/a.go#L1", want: "the address is of acme/other, which is not a remote of this checkout"},
		{name: "a copy of the repository", arg: "https://github.com/eve/shop/blob/" + first + "/src/a.go#L1", want: "src/a.go:1 " + first, note: "no remote for eve/shop, but it has the commit"},
		{name: "another host", arg: "https://git.example.com/acme/shop/blob/main/src/a.go#L1", want: "is not a remote of this checkout"},
		{name: "a commit that is not here", arg: site + "blob/" + late + "/src/a.go#L4", want: "commit " + short(late) + " is not in this clone; add --fetch to get it from origin"},
		// From here on the clone has the late commit.
		{name: "a pull request, fetched", arg: site + "pull/7/files" + a + "R4", fetch: true, want: "src/a.go:4 " + late, note: "origin has no Trace notes"},
		{name: "the left side of a pull request", arg: site + "pull/7/files" + a + "L2", fetch: true, want: "name the line there with FILE:LINE --rev BASE"},
		{name: "a pull request that is not there", arg: site + "pull/8/files" + a + "R4", fetch: true, want: "origin has no pull request 8, or you may not read it"},
		{name: "a new branch, fetched", arg: site + "blob/later/src/a.go#L4", fetch: true, want: "src/a.go:4 " + late},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before := ben.git("for-each-ref", "refs/heads", "refs/remotes") + ben.git("rev-parse", "HEAD") + ben.git("status", "--short")
			target, err := ParseTarget(tc.arg)
			if err != nil {
				t.Fatal(err)
			}
			got, notes, err := target.Resolve(t.Context(), ben.root, tc.fetch)
			said := ""
			if err != nil {
				said = err.Error()
			} else if place, err := Find(t.Context(), ben.root, "", got); err != nil {
				said = "Find: " + err.Error()
			} else {
				said = place.File + ":" + itoa(place.Line) + " " + place.Revision
			}
			if err == nil && said != tc.want || err != nil && !strings.Contains(said, tc.want) {
				t.Errorf("got  %s\nwant %s", said, tc.want)
			}
			if !strings.Contains(strings.Join(notes, "\n"), tc.note) {
				t.Errorf("notes %q lack %q", notes, tc.note)
			}
			if after := ben.git("for-each-ref", "refs/heads", "refs/remotes") + ben.git("rev-parse", "HEAD") + ben.git("status", "--short"); after != before {
				t.Errorf("a branch or the checkout moved:\n%s\n%s", before, after)
			}
		})
	}
}

// --rev and --fetch work for FILE:LINE too.
func TestResolveRevisions(t *testing.T) {
	ada := newGitRepo(t)
	ada.write("a.txt", "one\n")
	ada.commit("one")
	bare := filepath.Join(t.TempDir(), "shop.git")
	ada.git("init", "-q", "--bare", "-b", "main", bare)
	ada.git("push", "-q", bare, "main")
	ben := gitRepo{t, filepath.Join(t.TempDir(), "ben")}
	ada.git("clone", "-q", bare, ben.root)
	ada.write("a.txt", "two\n")
	two := ada.commit("two")
	ada.git("push", "-q", bare, "main")

	resolve := func(root, rev string, fetch bool) (Target, error) {
		got, _, err := Target{File: "a.txt", Line: 1, Rev: rev}.Resolve(t.Context(), root, fetch)
		return got, err
	}
	if got, err := resolve(ben.root, "", false); err != nil || got.Rev != "" {
		t.Errorf("the working copy: %+v %v", got, err)
	}
	if _, err := resolve(ben.root, two, false); err == nil || !strings.Contains(err.Error(), "add --fetch to get it") {
		t.Errorf("a missing commit: %v", err)
	}
	if got, err := resolve(ben.root, two, true); err != nil || got.Rev != two {
		t.Errorf("a fetched commit: %+v %v", got, err)
	}
	if place, err := Find(t.Context(), ben.root, "", Target{File: "a.txt", Line: 1, Rev: two}); err != nil || place.Code() != "two" {
		t.Errorf("the fetched line: %+v %v", place, err)
	}
	if _, err := resolve(ben.root, strings.Repeat("0a", 20), true); err == nil || !strings.Contains(err.Error(), "getting commit 0a0a0a0a") {
		t.Errorf("a commit nobody has: %v", err)
	}
	if _, err := resolve(ada.root, "", true); err == nil || !strings.Contains(err.Error(), "this repository has none") {
		t.Errorf("no remote: %v", err)
	}
}
