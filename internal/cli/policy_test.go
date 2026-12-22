package cli

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/UseTrace-SI/trace-cli/internal/gitx"
	"github.com/UseTrace-SI/trace-cli/internal/notesig"
	"github.com/UseTrace-SI/trace-cli/internal/verify"
)

func TestPolicyCheck(t *testing.T) {
	root, agentCommit := notesRepo(t)
	git := func(args ...string) string {
		t.Helper()
		out, err := exec.Command("git", append([]string{"-C", root}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %s: %v", args, out, err)
		}
		return strings.TrimSpace(string(out))
	}
	// notesRepo's single commit adds an agent line to f.txt. Make it the
	// pull request: a base commit with the policy goes underneath it.
	git("checkout", "-q", "--orphan", "base")
	git("rm", "-q", "-r", "--cached", ".")
	if err := os.Remove(filepath.Join(root, "f.txt")); err != nil {
		t.Fatal(err)
	}
	write := func(name, s string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, name), []byte(s), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(".trace-policy", "max-ai-share 30%\nrequire-review *.txt\n")
	git("add", ".trace-policy")
	git("commit", "-q", "-m", "policy")
	base := git("rev-parse", "HEAD")
	git("cherry-pick", "--allow-empty", agentCommit)
	// The pull request also tries to loosen its own policy.
	write(".trace-policy", "max-ai-share 100%\n")
	git("commit", "-q", "-am", "loosen the policy")
	head := git("rev-parse", "HEAD")
	_ = head

	jsonOut := false
	for _, bad := range [][]string{{"check"}, {"check", "--rev", "..HEAD"}, {"check", "--rev", base + "..HEAD", "--format", "xml"},
		{"check", "--rev", base + "..HEAD", "--policy", "x", "--policy-rev", "HEAD"}, {"check", "--rev", "HEAD~2"}} {
		if _, err := runTestCommand(t, policyCommand(&root, &jsonOut), bad...); err == nil || errors.As(err, new(policyGateExit)) {
			t.Errorf("%v: %v", bad, err)
		}
	}
	out, err := runTestCommand(t, policyCommand(&root, &jsonOut), "check", "--rev", base+"..HEAD")
	if !errors.As(err, new(policyGateExit)) || exitCode(err) != 2 {
		t.Fatalf("a broken policy must exit 2: %v\n%s", err, out)
	}
	for _, want := range []string{"FAIL max-ai-share 30%: AI wrote 1 of 3 added lines (33.3%), above 30%", "FAIL require-review *.txt: f.txt:2-2", "policy failed: 2 violations"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	// The pull request's own looser policy is not used unless asked for.
	if out, err := runTestCommand(t, policyCommand(&root, &jsonOut), "check", "--rev", base+"..HEAD", "--policy-rev", "HEAD"); err != nil {
		t.Fatalf("--policy-rev HEAD: %v\n%s", err, out)
	}
	strict := filepath.Join(t.TempDir(), "policy")
	if err := os.WriteFile(strict, []byte("require-review **\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if out, err := runTestCommand(t, policyCommand(&root, &jsonOut), "check", "--rev", base+"..HEAD", "--policy", strict, "--approved"); err != nil ||
		!strings.Contains(out, "policy passed") {
		t.Fatalf("--approved: %v\n%s", err, out)
	}
	if _, err := runTestCommand(t, policyCommand(&root, &jsonOut), "check", "--rev", "HEAD~1", "--policy", strict); exitCode(err) != 2 {
		t.Fatalf("one commit: %v", err)
	}
	if _, err := runTestCommand(t, policyCommand(&root, &jsonOut), "check", "--rev", base); err == nil || !strings.Contains(err.Error(), "no base") {
		t.Fatalf("a root commit has no base: %v", err)
	}
	out, err = runTestCommand(t, policyCommand(&root, &jsonOut), "check", "--rev", base+"..HEAD", "--format", "sarif")
	var sarif struct {
		Version string `json:"version"`
		Runs    []struct {
			Results []map[string]any `json:"results"`
		} `json:"runs"`
	}
	if exitCode(err) != 2 || json.Unmarshal([]byte(out), &sarif) != nil || sarif.Version != "2.1.0" || len(sarif.Runs[0].Results) != 2 {
		t.Fatalf("sarif: %v\n%s", err, out)
	}
	jsonOut = true
	out, err = runTestCommand(t, policyCommand(&root, &jsonOut), "check", "--rev", base+"..HEAD")
	var res struct {
		Passed     bool              `json:"passed"`
		Commits    int               `json:"commits"`
		Violations []json.RawMessage `json:"violations"`
	}
	if exitCode(err) != 2 || json.Unmarshal([]byte(out), &res) != nil || res.Passed || res.Commits != 2 || len(res.Violations) != 2 {
		t.Fatalf("json: %v\n%s", err, out)
	}
}

// A pull request that lists its own key in .trace-keys cannot make its notes
// trusted: the gate reads keys at the base, like the policy.
func TestPolicyTrustComesFromTheBase(t *testing.T) {
	for _, kv := range [][2]string{{"GIT_AUTHOR_NAME", "t"}, {"GIT_AUTHOR_EMAIL", "t@example.invalid"},
		{"GIT_COMMITTER_NAME", "t"}, {"GIT_COMMITTER_EMAIL", "t@example.invalid"}, {"GIT_CONFIG_GLOBAL", os.DevNull}} {
		t.Setenv(kv[0], kv[1])
	}
	t.Setenv("TRACE_HOME", t.TempDir())
	root := t.TempDir()
	git := func(args ...string) string {
		t.Helper()
		out, err := exec.Command("git", append([]string{"-C", root}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %s: %v", args, out, err)
		}
		return strings.TrimSpace(string(out))
	}
	write := func(name, s string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, name), []byte(s), 0600); err != nil {
			t.Fatal(err)
		}
	}
	git("init", "-q", "-b", "main")
	write(".trace-policy", "require-signed-notes\n")
	git("add", ".trace-policy")
	git("commit", "-q", "-m", "policy")
	base := git("rev-parse", "HEAD")
	_, forger, _ := ed25519.GenerateKey(rand.Reader)
	write(".trace-keys", notesig.TrustLine(forger.Public().(ed25519.PublicKey))+"\n")
	write("f.txt", "line\n")
	git("add", ".trace-keys", "f.txt")
	git("commit", "-q", "-m", "trust me")
	head := git("rev-parse", "HEAD")
	note := `{"version":"0.1","id":"x","timestamp":"2026-12-14T00:00:00Z","vcs":{"type":"git","revision":"` + head + `"},` +
		`"files":[{"path":"f.txt","conversations":[{"url":"trace://turn/t","contributor":{"type":"ai"},"ranges":[{"start_line":1,"end_line":1}]}]}],` +
		`"metadata":{"dev.usetrace":{"schema":"trace.notes/v1"}}}` + "\n"
	signed, _, err := notesig.Sign([]byte(note), forger)
	if err != nil {
		t.Fatal(err)
	}
	if err := gitx.WriteNote(root, head, signed, false); err != nil {
		t.Fatal(err)
	}
	jsonOut := false
	out, err := runTestCommand(t, policyCommand(&root, &jsonOut), "check", "--rev", base+"..HEAD")
	if exitCode(err) != 2 || !strings.Contains(out, "the Trace note is unknown-key") {
		t.Fatalf("a key the pull request added was trusted: %v\n%s", err, out)
	}
	if out, err := runTestCommand(t, policyCommand(&root, &jsonOut), "check", "--rev", base+"..HEAD", "--trust-rev", "HEAD"); err != nil {
		t.Fatalf("explicit --trust-rev HEAD: %v\n%s", err, out)
	}
	jsonOut = true
	for rev, want := range map[string]int{"": 1, base: 0} {
		args := []string{"--rev", base + "..HEAD"}
		if rev != "" {
			args = append(args, "--trust-rev", rev)
		}
		out, err := runTestCommand(t, reportCommand(&root, &jsonOut), args...)
		var r struct {
			Evidence struct {
				Verified int `json:"verified_notes"`
			} `json:"ai_evidence"`
		}
		if err != nil || json.Unmarshal([]byte(out), &r) != nil || r.Evidence.Verified != want {
			t.Fatalf("report --trust-rev %q: %v\n%s", rev, err, out)
		}
	}
}

// Even when the machine running `trace policy check` holds the signing key in
// TRACE_HOME, a base-pinned gate must NOT trust that key unless base:.trace-keys
// explicitly lists it.
func TestPolicyLocalOwnKeyNotTrustedByBaseGate(t *testing.T) {
	for _, kv := range [][2]string{{"GIT_AUTHOR_NAME", "t"}, {"GIT_AUTHOR_EMAIL", "t@example.invalid"},
		{"GIT_COMMITTER_NAME", "t"}, {"GIT_COMMITTER_EMAIL", "t@example.invalid"}, {"GIT_CONFIG_GLOBAL", os.DevNull}} {
		t.Setenv(kv[0], kv[1])
	}
	t.Setenv("TRACE_HOME", t.TempDir())
	ownKey, err := notesig.LoadOrCreateKey()
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	git := func(args ...string) string {
		t.Helper()
		out, err := exec.Command("git", append([]string{"-C", root}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %s: %v", args, out, err)
		}
		return strings.TrimSpace(string(out))
	}
	write := func(name, s string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, name), []byte(s), 0600); err != nil {
			t.Fatal(err)
		}
	}
	git("init", "-q", "-b", "main")
	write(".trace-policy", "require-signed-notes\n")
	git("add", ".trace-policy")
	git("commit", "-q", "-m", "base without own key in .trace-keys")
	base := git("rev-parse", "HEAD")

	write("f.txt", "line\n")
	git("add", "f.txt")
	git("commit", "-q", "-m", "pr commit")
	head := git("rev-parse", "HEAD")
	note := `{"version":"0.1","id":"x","timestamp":"2026-12-14T00:00:00Z","vcs":{"type":"git","revision":"` + head + `"},` +
		`"files":[{"path":"f.txt","conversations":[{"url":"trace://turn/t","contributor":{"type":"ai"},"ranges":[{"start_line":1,"end_line":1}]}]}],` +
		`"metadata":{"dev.usetrace":{"schema":"trace.notes/v1"}}}` + "\n"
	signed, _, err := notesig.Sign([]byte(note), ownKey)
	if err != nil {
		t.Fatal(err)
	}
	if err := gitx.WriteNote(root, head, signed, false); err != nil {
		t.Fatal(err)
	}

	jsonOut := false
	out, err := runTestCommand(t, policyCommand(&root, &jsonOut), "check", "--rev", base+"..HEAD")
	if exitCode(err) != 2 || !strings.Contains(out, "the Trace note is unknown-key") {
		t.Fatalf("local key absent from base:.trace-keys was trusted by gate: %v\n%s", err, out)
	}
	jsonOut = true
	out, err = runTestCommand(t, reportCommand(&root, &jsonOut), "--rev", base+"..HEAD", "--trust-rev", base)
	var r struct {
		Evidence struct {
			Verified int `json:"verified_notes"`
		} `json:"ai_evidence"`
	}
	if err != nil || json.Unmarshal([]byte(out), &r) != nil || r.Evidence.Verified != 0 {
		t.Fatalf("report --trust-rev base trusted unlisted local key: %v\n%s", err, out)
	}
}

// Stripping a Trace note must fail require-signed-notes, a self-asserted
// Reviewed-by trailer must not bypass require-review by default, and a human
// commit attested via `trace notes write --include-human` must pass in a clone.
func TestPolicyStrippedNoteFakeTrailerAndHumanAttestation(t *testing.T) {
	root, agentCommit := notesRepo(t)
	git := func(dir string, args ...string) string {
		t.Helper()
		out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %s: %v", args, out, err)
		}
		return strings.TrimSpace(string(out))
	}
	jsonOut := false
	keyLine, err := runTestCommand(t, keysCommand(&jsonOut), "export")
	if err != nil {
		t.Fatal(err)
	}
	git(root, "checkout", "-q", "--orphan", "base")
	git(root, "rm", "-q", "-r", "--cached", ".")
	_ = os.Remove(filepath.Join(root, "f.txt"))
	if err := os.WriteFile(filepath.Join(root, ".trace-policy"), []byte("require-signed-notes\nrequire-review *.txt\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".trace-keys"), []byte(keyLine), 0600); err != nil {
		t.Fatal(err)
	}
	git(root, "add", ".trace-policy", ".trace-keys")
	git(root, "commit", "-q", "-m", "base")
	base := git(root, "rev-parse", "HEAD")

	// Cherry-pick the AI commit and forge a self-asserted Reviewed-by trailer,
	// with NO Trace note attached.
	git(root, "cherry-pick", "--allow-empty", agentCommit)
	git(root, "commit", "-q", "--amend", "-m", "sneaky change\n\nReviewed-by: Fake <fake@example.invalid>")

	out, err := runTestCommand(t, policyCommand(&root, &jsonOut), "check", "--rev", base+"..HEAD")
	if exitCode(err) != 2 || !strings.Contains(out, "commit has no Trace note") || !strings.Contains(out, "AI lines without a verified human review") {
		t.Fatalf("missing note or fake trailer bypassed policy: %v\n%s", err, out)
	}

	// Sign the note: require-signed-notes passes, but self-asserted Reviewed-by
	// must still fail require-review unless --approved or --trust-review-trailers.
	if _, err := runTestCommand(t, notesCommand(&root, &jsonOut), "write"); err != nil {
		t.Fatal(err)
	}
	out, err = runTestCommand(t, policyCommand(&root, &jsonOut), "check", "--rev", base+"..HEAD")
	if exitCode(err) != 2 || strings.Contains(out, "no Trace note") || !strings.Contains(out, "AI lines without a verified human review") {
		t.Fatalf("fake Reviewed-by trailer bypassed require-review: %v\n%s", err, out)
	}
	if out, err := runTestCommand(t, policyCommand(&root, &jsonOut), "check", "--rev", base+"..HEAD", "--approved"); err != nil || !strings.Contains(out, "policy passed") {
		t.Fatalf("--approved failed: %v\n%s", err, out)
	}
	if out, err := runTestCommand(t, policyCommand(&root, &jsonOut), "check", "--rev", base+"..HEAD", "--trust-review-trailers"); err != nil || !strings.Contains(out, "policy passed") {
		t.Fatalf("--trust-review-trailers failed: %v\n%s", err, out)
	}

	// Add a pure-human commit: without a note it fails require-signed-notes;
	// with `trace notes write --include-human` it passes even in a fresh clone.
	if err := os.WriteFile(filepath.Join(root, "README.md"), []byte("docs\n"), 0600); err != nil {
		t.Fatal(err)
	}
	git(root, "add", "README.md")
	git(root, "commit", "-q", "-m", "human docs")
	out, err = runTestCommand(t, policyCommand(&root, &jsonOut), "check", "--rev", base+"..HEAD", "--approved")
	if exitCode(err) != 2 || !strings.Contains(out, "commit has no Trace note") {
		t.Fatalf("unattested human commit bypassed require-signed-notes: %v\n%s", err, out)
	}
	if out, err := runTestCommand(t, notesCommand(&root, &jsonOut), "write", "--include-human"); err != nil || !strings.Contains(out, "written") {
		t.Fatalf("notes write --include-human: %v\n%s", err, out)
	}
	clone := filepath.Join(t.TempDir(), "clone")
	git(filepath.Dir(clone), "clone", "-q", root, clone)
	git(clone, "fetch", "-q", "origin", gitx.NotesRef+":"+gitx.NotesRef)
	t.Setenv("TRACE_HOME", t.TempDir())
	if out, err := runTestCommand(t, policyCommand(&clone, &jsonOut), "check", "--rev", base+"..HEAD", "--approved"); err != nil || !strings.Contains(out, "policy passed") {
		t.Fatalf("clone policy check after --include-human failed: %v\n%s", err, out)
	}
}

// Verify actions/pull-request/check.sh evaluates each reviewer's latest
// deciding review across pages and requires an active APPROVED review on the
// current PR head commit with zero active CHANGES_REQUESTED reviews.
func TestPullRequestActionReviewApprovalLogic(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell script check.sh runs on Linux/macOS runners")
	}
	for _, bin := range []string{"sh", "jq"} {
		if _, err := exec.LookPath(bin); err != nil {
			t.Skipf("%s not installed", bin)
		}
	}
	checkScript, err := filepath.Abs(filepath.Join("..", "..", "actions", "pull-request", "check.sh"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(checkScript); err != nil {
		t.Fatalf("check.sh not found at %s: %v", checkScript, err)
	}

	root := t.TempDir()
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", root}, args...)...)
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.invalid",
			"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.invalid",
			"GIT_CONFIG_GLOBAL="+os.DevNull)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %s: %v", args, out, err)
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "-q", "-b", "main")
	if err := os.WriteFile(filepath.Join(root, ".trace-policy"), []byte("require-review **\n"), 0600); err != nil {
		t.Fatal(err)
	}
	git("add", ".trace-policy")
	git("commit", "-q", "-m", "base")
	base := git("rev-parse", "HEAD")
	if err := os.WriteFile(filepath.Join(root, "app.go"), []byte("package app\n"), 0600); err != nil {
		t.Fatal(err)
	}
	git("add", "app.go")
	git("commit", "-q", "-m", "pr head")
	head := git("rev-parse", "HEAD")

	binDir := t.TempDir()
	traceBin := filepath.Join(binDir, "trace")
	if out, err := exec.Command("go", "build", "-o", traceBin, "../../cmd/trace").CombinedOutput(); err != nil {
		t.Fatalf("go build trace: %v\n%s", err, out)
	}
	fakeGH := filepath.Join(binDir, "gh")
	if err := os.WriteFile(fakeGH, []byte("#!/bin/sh\ncase \"$*\" in *\"/reviews?\"*) cat \"$FAKE_REVIEWS_JSON\" ;; *) exit 1 ;; esac\n"), 0755); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name         string
		reviewsJSON  string
		wantApproved bool
	}{
		{
			name:         "approved on current head",
			reviewsJSON:  `[[{"id":1,"user":{"id":10,"login":"alice"},"author_association":"MEMBER","state":"APPROVED","commit_id":"` + head + `"}]]`,
			wantApproved: true,
		},
		{
			name:         "approved on head then comment",
			reviewsJSON:  `[[{"id":1,"user":{"id":10,"login":"alice"},"author_association":"MEMBER","state":"APPROVED","commit_id":"` + head + `"},{"id":2,"user":{"id":10,"login":"alice"},"author_association":"MEMBER","state":"COMMENTED","commit_id":"` + head + `"}]]`,
			wantApproved: true,
		},
		{
			name:         "approved then dismissed",
			reviewsJSON:  `[[{"id":1,"user":{"id":10,"login":"alice"},"author_association":"MEMBER","state":"APPROVED","commit_id":"` + head + `"},{"id":2,"user":{"id":10,"login":"alice"},"author_association":"MEMBER","state":"DISMISSED","commit_id":"` + head + `"}]]`,
			wantApproved: false,
		},
		{
			name:         "approved then same reviewer requested changes",
			reviewsJSON:  `[[{"id":1,"user":{"id":10,"login":"alice"},"author_association":"MEMBER","state":"APPROVED","commit_id":"` + head + `"},{"id":2,"user":{"id":10,"login":"alice"},"author_association":"MEMBER","state":"CHANGES_REQUESTED","commit_id":"` + head + `"}]]`,
			wantApproved: false,
		},
		{
			name:         "alice approved but bob requested changes",
			reviewsJSON:  `[[{"id":1,"user":{"id":10,"login":"alice"},"author_association":"MEMBER","state":"APPROVED","commit_id":"` + head + `"},{"id":2,"user":{"id":20,"login":"bob"},"author_association":"MEMBER","state":"CHANGES_REQUESTED","commit_id":"` + head + `"}]]`,
			wantApproved: false,
		},
		{
			name:         "approved on stale earlier commit",
			reviewsJSON:  `[[{"id":1,"user":{"id":10,"login":"alice"},"author_association":"MEMBER","state":"APPROVED","commit_id":"` + base + `"}]]`,
			wantApproved: false,
		},
		{
			name:         "paginated approval on page 1 overridden by changes requested on page 2",
			reviewsJSON:  `[[{"id":1,"user":{"id":10,"login":"alice"},"author_association":"MEMBER","state":"APPROVED","commit_id":"` + head + `"}],[{"id":2,"user":{"id":10,"login":"alice"},"author_association":"MEMBER","state":"CHANGES_REQUESTED","commit_id":"` + head + `"}]]`,
			wantApproved: false,
		},
		{
			name:         "changes requested later superseded by approval on head",
			reviewsJSON:  `[[{"id":1,"user":{"id":20,"login":"bob"},"author_association":"MEMBER","state":"CHANGES_REQUESTED","commit_id":"` + base + `"}],[{"id":2,"user":{"id":20,"login":"bob"},"author_association":"MEMBER","state":"APPROVED","commit_id":"` + head + `"}]]`,
			wantApproved: true,
		},
		{
			name:         "approved by someone without a role in the repository",
			reviewsJSON:  `[[{"id":1,"user":{"id":30,"login":"eve"},"author_association":"NONE","state":"APPROVED","commit_id":"` + head + `"}]]`,
			wantApproved: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			outDir := t.TempDir()
			reviewsFile := filepath.Join(outDir, "reviews.json")
			if err := os.WriteFile(reviewsFile, []byte(tc.reviewsJSON), 0600); err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command("sh", checkScript)
			cmd.Dir = root
			cmd.Env = append(os.Environ(), "PATH="+binDir+string(os.PathListSeparator)+os.Getenv("PATH"), "TRACE="+traceBin, "TRACE_HOME="+t.TempDir(),
				"FAKE_REVIEWS_JSON="+reviewsFile, "PR_BASE="+base, "PR_HEAD="+head, "PR_NUMBER=1", "GITHUB_REPOSITORY=o/r",
				"GITHUB_OUTPUT=", "GITHUB_STEP_SUMMARY=", "PR_OUTPUT_DIR="+outDir, "PR_COMMENT=false")
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("check.sh: %v\n%s", err, out)
			}
			b, err := os.ReadFile(filepath.Join(outDir, "trace-verify.json"))
			if err != nil {
				t.Fatal(err)
			}
			var r verifyReport
			if err := json.Unmarshal(b, &r); err != nil {
				t.Fatal(err)
			}
			if got := r.Approval.State == verify.Approved; got != tc.wantApproved {
				t.Fatalf("approval = %+v, want approved=%t", r.Approval, tc.wantApproved)
			}
		})
	}
}
