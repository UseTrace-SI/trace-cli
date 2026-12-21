package cli

import (
	"encoding/json"
	"strings"
	"testing"
)

func mergedBytes(t *testing.T, base, parent, child, state string) []byte {
	t.Helper()
	data, err := json.Marshal([]map[string]any{
		{"number": 43, "title": "Child", "state": state, "headRefName": "feature/y", "baseRefName": "feature/x", "headRefOid": child, "baseRefOid": parent, "url": "https://github.com/o/r/pull/43", "isDraft": false},
		{"number": 42, "title": "Parent", "state": state, "headRefName": "feature/x", "baseRefName": "main", "headRefOid": parent, "baseRefOid": base, "url": "https://github.com/o/r/pull/42", "isDraft": false},
	})
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// TestTrailWatchReportsAndStopsOnMerged runs watch against a stub gh that
// answers OPEN (two polls, one print) and then, in a second run, MERGED
// (one print, then the watch ends). The gh stub serves a fixed file, so the
// state change is exercised across runs; change detection within a run is
// covered by TestTrailStackSignatureChanges.
func TestTrailWatchReportsAndStopsOnMerged(t *testing.T) {
	r, trailID, base, parent, child, _ := stackRepo(t)
	stub := installGHStub(t, nil, nil, pullRequestList(t, base, parent, child, ""))
	out, err := runTrail(t, r.root, false, "watch", trailID, "--polls", "2", "--interval", "1")
	if err != nil {
		t.Fatalf("watch OPEN: %v\n%s", err, out)
	}
	if strings.Count(out, "Trail "+trailID) != 1 {
		t.Fatalf("watch should print only on the first poll while unchanged:\n%s", out)
	}
	if strings.Contains(out, "Watch ended") {
		t.Fatalf("watch ended early on OPEN:\n%s", out)
	}
	if calls := stub.calls(); !strings.Contains(calls, "pr\nlist") || strings.Contains(calls, "merge") {
		t.Fatalf("watch must only read pull requests:\n%s", calls)
	}
	installGHStub(t, nil, nil, mergedBytes(t, base, parent, child, "MERGED"))
	out, err = runTrail(t, r.root, false, "watch", trailID, "--polls", "3", "--interval", "1")
	if err != nil {
		t.Fatalf("watch MERGED: %v\n%s", err, out)
	}
	if !strings.Contains(out, "pull request #42 merged") {
		t.Fatalf("watch should stop on merge:\n%s", out)
	}
}

func TestTrailStackSignatureChanges(t *testing.T) {
	base := trailStackReport{Head: "abc", Branches: []string{"feature/x"}, PullRequests: []trailStackPull{
		{Number: 42, State: "OPEN", HeadRef: "feature/x", BaseRef: "main", HeadSHA: "abc"},
	}}
	if trailStackSignature(base) == trailStackSignature(trailStackReport{Head: "def", Branches: []string{"feature/x"}}) {
		t.Fatal("signature ignores head change")
	}
	changed := base
	changed.PullRequests = []trailStackPull{{Number: 42, State: "MERGED", HeadRef: "feature/x", BaseRef: "main", HeadSHA: "abc"}}
	if trailStackSignature(base) == trailStackSignature(changed) {
		t.Fatal("signature ignores state change")
	}
}

func TestTrailStackTerminal(t *testing.T) {
	if done, _ := trailStackTerminal(trailStackReport{PullRequests: []trailStackPull{{Number: 1, State: "OPEN"}}}, false); done {
		t.Fatal("OPEN must not end the watch")
	}
	if done, reason := trailStackTerminal(trailStackReport{PullRequests: []trailStackPull{{Number: 1, State: "CLOSED"}}}, false); !done || reason == "" {
		t.Fatalf("CLOSED should end the watch: %v %q", done, reason)
	}
	if done, _ := trailStackTerminal(trailStackReport{Head: "abc", Branches: []string{"main"}}, true); done {
		t.Fatal("local watch with a branch must continue")
	}
	if done, _ := trailStackTerminal(trailStackReport{Head: "abc"}, true); !done {
		t.Fatal("local watch with no branch should end")
	}
}

func TestTrailWatchLocalRequiresNoGH(t *testing.T) {
	r, trailID, _, _, _, _ := stackRepo(t)
	stub := installGHStub(t, nil, nil, nil)
	out, err := runTrail(t, r.root, false, "watch", trailID, "--local", "--polls", "1", "--interval", "1")
	if err != nil {
		t.Fatalf("watch --local: %v\n%s", err, out)
	}
	if calls := stub.calls(); calls != "" {
		t.Fatalf("--local watch called gh:\n%s", calls)
	}
	if !strings.Contains(out, "Source: local") {
		t.Fatalf("local watch output = %q", out)
	}
}
