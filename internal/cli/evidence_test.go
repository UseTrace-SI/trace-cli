package cli

import (
	"bytes"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/UseTrace-SI/trace-cli/internal/evidence"
	"github.com/UseTrace-SI/trace-cli/internal/gitx"
	"github.com/UseTrace-SI/trace-cli/internal/notesig"
	"github.com/UseTrace-SI/trace-cli/internal/share"
)

// member is one developer: a clone with its own history and signing key.
type member struct {
	*rewriteRepo
	seed string
}

func (m member) trace(args ...string) (string, error) {
	m.t.Helper()
	m.t.Setenv(notesig.KeyEnv, m.seed)
	return runRoot(m.t, m.root, args...)
}

func (m member) must(args ...string) string {
	m.t.Helper()
	out, err := m.trace(args...)
	if err != nil {
		m.t.Fatalf("trace %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return out
}

func (m member) decode(v any, args ...string) {
	m.t.Helper()
	out := m.must(append(args, "--json")...)
	if err := json.Unmarshal([]byte(out), v); err != nil {
		m.t.Fatalf("trace %s: %v\n%s", strings.Join(args, " "), err, out)
	}
}

func (m member) known(args ...string) (v share.View) {
	m.t.Helper()
	m.decode(&v, append([]string{"evidence", "list"}, args...)...)
	return v
}

func (m member) exec(query string, args ...any) {
	m.t.Helper()
	if _, err := m.e.DB.Exec(query, args...); err != nil {
		m.t.Fatal(err)
	}
}

// finds is what a review of revision reports.
func (m member) finds(finding, title, file, revision string) {
	m.t.Helper()
	m.exec("INSERT OR IGNORE INTO trails(id,title,kind,base_step,head_step,created_at,goal,status,updated_at) VALUES('trail','Retry','feature',0,1,1,'CANARY-goal','open',1)")
	m.exec(`INSERT INTO trail_findings(trail_id,finding_id,severity,summary,file,line,status,review_head,rule,agent) VALUES('trail',?,'high',?,?,4,'open',?,'default','codex')
		ON CONFLICT DO UPDATE SET status='open',review_head=excluded.review_head,summary=excluded.summary,closed_head='',reason=''`, finding, title, file, revision)
}

const (
	commandCanary = "CANARY-command"
	outputCanary  = "CANARY-output"
)

// newTeam makes a server and the clones of Ada, who wrote a change with an
// agent, and Ben, who reviews it. The repository lists both keys.
func newTeam(t *testing.T) (ada, ben member) {
	t.Helper()
	seeds := [2]string{hex.EncodeToString(bytes.Repeat([]byte{1}, 32)), hex.EncodeToString(bytes.Repeat([]byte{2}, 32))}
	var keys strings.Builder
	for i, name := range []string{"Ada", "Ben"} {
		t.Setenv(notesig.KeyEnv, seeds[i])
		key, err := notesig.LoadOrCreateKey()
		if err != nil {
			t.Fatal(err)
		}
		keys.WriteString(notesig.TrustLine(key.Public().(ed25519.PublicKey)) + " " + name + "\n")
	}
	const retry = "package billing\n\nfunc Retry(n int) int {\n\treturn n\n}\n"
	ada = member{newRewriteRepo(t, map[string]string{"billing/retry.go": retry, "billing/other.go": "package billing\n", ".trace-keys": keys.String()}), seeds[0]}
	server := filepath.Join(t.TempDir(), "shop.git")
	if out, err := exec.Command("git", "init", "-q", "--bare", "-b", "main", server).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	ada.connect(server)
	ada.git("push", "-q", "origin", "main")
	ada.git("fetch", "-q", "origin")
	ada.git("checkout", "-q", "-b", "feature")
	ada.agentTurnBy("claude-code", promptCanary+" double it", map[string]string{"billing/retry.go": strings.Replace(retry, "return n", "return n * 2", 1)})
	ada.write("billing/other.go", "package billing\n\n// Other is by hand.\nfunc Other() {}\n")
	ada.watch("billing/other.go")
	ada.git("commit", "-qam", "double the retry")
	ada.git("push", "-q", "origin", "feature")
	return ada, ada.join(seeds[1])
}

// connect makes server the origin, under the name it would have on GitHub.
func (m member) connect(server string) {
	m.git("config", "url."+server+".insteadOf", "https://github.com/acme/shop.git")
	m.git("config", "remote.origin.url", "https://github.com/acme/shop.git")
	m.git("config", "remote.origin.fetch", "+refs/heads/*:refs/remotes/origin/*")
}

// join gives somebody else a clone of the server, on the change.
func (m member) join(seed string) member {
	m.t.Helper()
	server := m.git("remote", "get-url", "origin")
	other := member{&rewriteRepo{t: m.t, root: filepath.Join(m.t.TempDir(), "clone")}, seed}
	if out, err := exec.Command("git", "clone", "-q", "--no-local", "-b", "feature", server, other.root).CombinedOutput(); err != nil {
		m.t.Fatalf("%v: %s", err, out)
	}
	other.connect(server)
	other.initTrace()
	return other
}

func (m member) head() string { return m.git("rev-parse", "HEAD") }

// eval runs a check that fails as a Go test would, and says private things.
func (m member) eval(name string, pass bool) {
	m.t.Helper()
	action := "fail"
	if pass {
		action = "pass"
	}
	script := `echo '{"Action":"output","Package":"example.com/shop/billing","Test":"TestRetry","Output":"` + outputCanary + `"}'
echo '{"Action":"` + action + `","Package":"example.com/shop/billing","Test":"TestRetry","Elapsed":0.1}'
echo '{"Action":"pass","Package":"example.com/shop/billing","Test":"TestCharge","Elapsed":0.1}'
echo '{"Action":"` + action + `","Package":"example.com/shop/billing","Elapsed":0.2}'
: ` + commandCanary + `; test ` + action + ` = pass`
	_, err := m.trace("trail", "eval", "trail", "--name", name, "--report", "-", "--", "sh", "-c", script)
	if (err == nil) != pass {
		m.t.Fatalf("eval: %v", err)
	}
}

// everything a clone holds about others: its history and the notes.
func (m member) everything() string {
	m.t.Helper()
	m.exec("PRAGMA wal_checkpoint(TRUNCATE)")
	var all strings.Builder
	for _, name := range []string{"trace.db", "trace.db-wal"} {
		b, _ := os.ReadFile(filepath.Join(m.root, ".trace", name))
		all.Write(b)
	}
	for object := range strings.Lines(m.git("rev-list", "--objects", "--all")) {
		sha, _, _ := strings.Cut(strings.TrimSpace(object), " ")
		if m.git("cat-file", "-t", sha) != "tree" {
			all.WriteString(m.git("cat-file", "-p", sha))
		}
	}
	return all.String()
}

func TestEvidenceReachesASecondClone(t *testing.T) {
	ada, ben := newTeam(t)
	head := ada.head()
	ada.finds("f1", "Retry charges twice", "billing/retry.go", head)
	ada.eval("unit", false)
	ada.must("evidence", "request-changes", "--reason", "see the finding")

	preview := ada.must("evidence", "push", "--dry-run")
	wantText(t, preview, "Would share about ", " with origin (refs/notes/trace-evidence)", "everybody who can read the repository", "4 statements",
		`trail/f1: open, high, billing/retry.go:4, "Retry charges twice", found by codex`, "unit failed on "+head[:8]+", exit 1", "tests: 1 passed, 1 failed, 0 skipped", "TestRetry",
		`asked for changes to `+head[:8]+`, "see the finding"`, "4 added lines: 1 by AI (claude-code 1), 3 by people, 0 unknown", "Nothing was shared")
	if tip, err := gitx.EvidenceTip(t.Context(), ada.root); err != nil || tip != "" {
		t.Fatalf("the preview wrote notes: %q, %v", tip, err)
	}
	wantText(t, ada.must("evidence", "push"), "sent 4 new statements to origin")

	var got struct {
		Status   string            `json:"status"`
		Received evidence.Received `json:"received"`
	}
	ben.decode(&got, "evidence", "fetch")
	if got.Received.Added != 4 || len(got.Received.Refused) != 0 || len(got.Received.Changed) != 1 {
		t.Fatalf("ben received %+v", got)
	}
	v := ben.known()
	if len(v.Findings) != 1 || len(v.Checks) != 1 || len(v.Decisions) != 1 || len(v.Authorship) != 1 {
		t.Fatalf("ben knows %+v", v)
	}
	f, c, d, a := v.Findings[0], v.Checks[0], v.Decisions[0], v.Authorship[0]
	if f.Status != "open" || f.Title != "Retry charges twice" || f.File != "billing/retry.go" || f.Line != 4 || f.History[0].By.Name != "Ada" || !f.History[0].By.Trusted || f.History[0].Revision != head {
		t.Errorf("finding: %+v", f)
	}
	if c.Result != "failed" || !c.Current || c.Revision != head || c.Tests == nil || c.Tests.Passed != 1 || c.Tests.Failed != 1 || !slices.Equal(c.FailedTests, []string{"example.com/shop/billing TestRetry"}) || c.By.Name != "Ada" {
		t.Errorf("check: %+v", c)
	}
	if d.Verdict != "changes_requested" || !d.Current || d.Reason != "see the finding" {
		t.Errorf("decision: %+v", d)
	}
	if a.Lines != 4 || a.AI != 1 || a.Human != 3 || a.Unknown != 0 || a.Agents["claude-code"] != 1 || len(a.Turns) != 1 || a.Turns[0].Turn != ada.lastTurn() {
		t.Errorf("authorship: %+v", a)
	}
	wantText(t, ben.must("evidence", "list"), "open       high       billing/retry.go:4  Retry charges twice", "reported by Ada from a review by codex of "+head[:8],
		"failed     unit on this commit, says Ada", "failed: example.com/shop/billing TestRetry", `Ada asked for changes to this commit`, "says Ada")

	// Nothing private went along.
	seen := ben.everything() + ada.must("evidence", "push", "--dry-run", "--json")
	for what, canary := range map[string]string{"the prompt": promptCanary, "the command": commandCanary, "the test's output": outputCanary, "the trail's goal": "CANARY-goal", "a local path": ada.root} {
		if strings.Contains(seen, canary) {
			t.Errorf("%s can be seen", what)
		}
	}

	// Once more sends and stores nothing.
	tip, _ := gitx.EvidenceTip(t.Context(), ada.root)
	wantText(t, ada.must("evidence", "push"), "origin has everything there is to share about ")
	if again, _ := gitx.EvidenceTip(t.Context(), ada.root); again != tip {
		t.Error("pushing again changed the notes")
	}
	before, err := gitx.ReadEvidence(t.Context(), ben.root)
	if err != nil {
		t.Fatal(err)
	}
	got.Received = evidence.Received{}
	ben.decode(&got, "evidence", "fetch")
	after, err := gitx.ReadEvidence(t.Context(), ben.root)
	if err != nil {
		t.Fatal(err)
	}
	if got.Received.Added != 0 || len(before) != len(after) || len(ben.known().Findings) != 1 {
		t.Errorf("fetching again: %+v", got.Received)
	}
}

// verify counts a teammate's open finding, and shows but does not count what
// the others say about checks and approval.
func TestVerifyReadsSharedEvidence(t *testing.T) {
	ada, ben := newTeam(t)
	ada.write(".trace-policy", "require-check unit\n")
	ada.git("checkout", "-q", "main")
	ada.write(".trace-policy", "require-check unit\n")
	ada.git("add", ".trace-policy")
	ada.git("commit", "-qm", "policy")
	ada.git("push", "-q", "origin", "main")
	ada.git("checkout", "-q", "feature")
	ada.git("rebase", "-q", "main")
	ada.git("push", "-qf", "origin", "feature")
	ben.git("fetch", "-q", "origin")
	ben.git("reset", "-q", "--hard", "origin/feature")
	head := ada.head()
	ada.finds("f1", "Retry charges "+replyCanary, "billing/retry.go", head)
	ada.eval("unit", true)
	ada.must("evidence", "approve", "--reason", replyCanary)
	ada.must("evidence", "push")
	ben.must("evidence", "fetch")

	verify := func(m member) (r verifyReport) {
		t.Helper()
		out, err := m.trace("verify", "--json")
		if jsonErr := json.Unmarshal([]byte(out), &r); jsonErr != nil {
			t.Fatalf("%v, %v: %s", err, jsonErr, out)
		}
		for _, format := range []string{"text", "markdown", "json"} {
			if out, _ := m.trace("verify", "--format", format); strings.Contains(out, replyCanary) {
				t.Errorf("the %s report holds a title or a reason", format)
			}
		}
		return r
	}
	r := verify(ben)
	if r.Verified || r.Readiness != reviewPending || len(r.Findings) != 1 || r.Findings[0].By != "Ada" || !r.Findings[0].Trusted {
		t.Fatalf("ben's report: %s, verified %v, %+v", r.Readiness, r.Verified, r.Findings)
	}
	if len(r.Shared.Checks) != 1 || r.Shared.Checks[0].Result != "passed" || !r.Shared.Checks[0].Current || len(r.Shared.Decisions) != 1 || r.Shared.Decisions[0].Verdict != "approved" {
		t.Errorf("shared: %+v", r.Shared)
	}
	if r.Checks[0].State == "passed" {
		t.Error("a pass that Ada reported counts as one")
	}
	text, _ := ben.trace("verify")
	wantText(t, text, "Open findings:\n  high finding at billing/retry.go:4, reported by Ada\n", "which proves nothing by itself", "unit passed on this commit, says Ada", "Ada approved this commit", "trace evidence list")

	// Ben closes it, and everybody agrees.
	ben.must("trail", "finding", "resolve", "trail", "f1", "--reason", "looked at it")
	if r := verify(ben); len(r.Findings) != 0 {
		t.Errorf("after closing it: %+v", r.Findings)
	}
	ben.must("evidence", "push")
	wantText(t, ada.must("evidence", "fetch"), "finding trail f1: open -> resolved")
	if r := verify(ada); len(r.Findings) != 0 || r.Readiness != readyToReview {
		t.Errorf("ada's report: %s, %+v", r.Readiness, r.Findings)
	}

	// Somebody of the team who asks for changes to this commit holds it back,
	// until they say something else. A stranger does not.
	eve := ada.join(ada.seed[:62] + "09")
	for who, want := range map[string]struct {
		member
		readiness string
	}{"ben": {ben, reviewPending}, "a stranger": {eve, readyToReview}} {
		want.must("evidence", "fetch")
		want.must("evidence", "request-changes", "--reason", replyCanary)
		if r := verify(want.member); !strings.Contains(strings.Join(r.NextActions, "|"), "see to the changes you asked for") {
			t.Errorf("%s: %q", who, r.NextActions)
		}
		want.must("evidence", "push")
		ada.must("evidence", "fetch")
		r := verify(ada)
		if r.Readiness != want.readiness || len(r.Shared.Decisions) < 2 {
			t.Errorf("after %s asked for changes: %s, %q, %+v", who, r.Readiness, r.NextActions, r.Shared.Decisions)
		}
		want.must("evidence", "approve")
		want.must("evidence", "push")
		ada.must("evidence", "fetch")
		if r := verify(ada); r.Readiness != readyToReview {
			t.Errorf("after %s approved: %s, %q", who, r.Readiness, r.NextActions)
		}
	}
}

// Rewriting the commit once made an open finding disappear from verify.
func TestAnAmendedCommitKeepsItsFindings(t *testing.T) {
	ada, ben := newTeam(t)
	was := ada.head()
	ada.finds("f1", "charges twice", "billing/retry.go", was)
	ada.finds("uncommitted", "reviewed before the commit", "billing/other.go", "")
	ada.finds("elsewhere", "about another file", "README", "")
	ada.eval("unit", false)
	ada.must("evidence", "push")
	ada.git("commit", "-q", "--amend", "-m", "a better message")
	ada.git("commit", "-q", "--amend", "-m", "an even better message")
	ada.git("push", "-qf", "origin", "feature")
	for _, m := range []member{ada, ben} {
		if m == ben {
			ada.must("evidence", "push")
			ben.git("fetch", "-q", "origin")
			ben.git("reset", "-q", "--hard", "origin/feature")
			ben.must("evidence", "fetch")
		}
		out, _ := m.trace("verify", "--json")
		var r verifyReport
		if err := json.Unmarshal([]byte(out), &r); err != nil {
			t.Fatal(err)
		}
		if len(r.Findings) != 2 {
			t.Errorf("%d findings after the amend: %+v", len(r.Findings), r.Findings)
		}
		if v := m.known(); len(v.Findings) != 2 || len(v.Checks) != 1 || v.Checks[0].Current {
			t.Errorf("known after the amend: %+v", v)
		}
	}

	// A finding about a commit that this change does not contain is mentioned.
	ada.git("checkout", "-q", "main")
	ada.git("checkout", "-q", "-b", "other")
	ada.write("billing/retry.go", "package billing\n")
	ada.git("commit", "-qam", "another way")
	text, _ := ada.trace("verify")
	if strings.Contains(text, "Open findings") {
		t.Errorf("findings of another branch:\n%s", text)
	}
	wantText(t, text, "1 open finding in the changed files, about other commits")
}

func TestAnOfflineClosingWaitsForTheLastReport(t *testing.T) {
	ada, ben := newTeam(t)
	ada.finds("f1", "charges twice", "billing/retry.go", ada.head())
	ada.must("evidence", "push")
	ben.must("evidence", "fetch")

	// Ben closes it without a network, while Ada's next review still finds it.
	ben.must("trail", "finding", "resolve", "trail", "f1", "--reason", "fixed, I think")
	ada.write("billing/retry.go", strings.Replace(ada.read("billing/retry.go"), "* 2", "* 3", 1))
	ada.git("commit", "-qam", "try again")
	ada.git("push", "-q", "origin", "feature")
	next := ada.head()
	ada.finds("f1", "charges twice", "billing/retry.go", next)
	ada.must("evidence", "push")
	ben.git("fetch", "-q", "origin")
	ben.git("reset", "-q", "--hard", "origin/feature")
	ben.must("evidence", "push")
	ada.must("evidence", "fetch")
	for _, m := range []member{ada, ben} {
		v := m.known()
		if len(v.Findings) != 1 || v.Findings[0].Status != "open" || !v.Findings[0].Disputed || len(v.Findings[0].History) != 3 {
			t.Fatalf("after both: %+v", v.Findings)
		}
		wantText(t, m.must("evidence", "list"), `resolved by `, `"fixed, I think"`, "It stays open: whoever closed it did not know the last report")
	}
	if got := ada.count("SELECT COUNT(*) FROM trail_findings WHERE status='open'"); got != 1 {
		t.Error("ada's trail lost the finding")
	}

	// Now he has seen it.
	wantText(t, ben.must("trail", "finding", "dismiss", "trail", "f1", "--reason", "by design"), "open -> dismissed")
	wantText(t, ben.must("trail", "finding", "dismiss", "trail", "f1"), "already dismissed")
	ben.must("evidence", "push")
	ada.must("evidence", "fetch")
	if v := ada.known(); v.Findings[0].Status != "dismissed" || v.Findings[0].Disputed {
		t.Errorf("after ben has seen it: %+v", v.Findings[0])
	}
	wantText(t, ada.must("trail", "finding", "show", "trail", "f1"), "(dismissed)", "Closed at     "+next, "Reason        by design")
	// Ada disagrees, and later takes that back with undo.
	wantText(t, ada.must("trail", "finding", "reopen", "trail", "f1"), "dismissed -> open")
	ada.must("evidence", "push")
	ben.must("evidence", "fetch")
	if v := ben.known(); v.Findings[0].Status != "open" {
		t.Errorf("reopened: %+v", v.Findings[0])
	}
	ada.must("undo")
	ada.must("evidence", "push")
	ben.must("evidence", "fetch")
	if v := ben.known(); v.Findings[0].Status != "dismissed" || v.Findings[0].Disputed {
		t.Errorf("after undo: %+v", v.Findings[0])
	}
	if _, err := ben.trace("trail", "finding", "resolve", "trail", "nothing"); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Errorf("an unknown finding: %v", err)
	}
}

func (m member) count(query string) (n int) {
	m.t.Helper()
	if err := m.e.DB.QueryRow(query).Scan(&n); err != nil {
		m.t.Fatal(err)
	}
	return n
}

// statements reads exported lines.
func statements(t *testing.T, lines string) (all []evidence.Signed) {
	t.Helper()
	for line := range strings.Lines(lines) {
		s, err := evidence.Parse([]byte(line))
		if err != nil {
			t.Fatalf("%v: %s", err, line)
		}
		all = append(all, s)
	}
	return all
}

func TestWhatMayNotBeShared(t *testing.T) {
	ada, ben := newTeam(t)
	head := ada.head()
	ada.finds("f1", "charges twice", "billing/retry.go", head)
	ada.finds("f2", "CANARY-kept-back", "billing/other.go", head)
	ada.finds("f3", "CANARY-excluded in "+ada.root+"/x with "+secretCanary, ".env.local", head)
	ada.finds("f4", "uses "+secretCanary+" from "+ada.root+"/billing", "billing/retry.go", head)
	ada.eval("unit", false)
	ada.write(".trace-policy", "no-share billing/other.go\n")

	out := ada.must("evidence", "export")
	all := statements(t, out)
	var kinds []string
	for _, s := range all {
		kinds = append(kinds, s.Kind)
		if s.Repository != "github.com/acme/shop" || s.Audience != evidence.ForRepository || s.ExpiresAt != 0 {
			t.Errorf("statement: %s", s.Line)
		}
	}
	if strings.Join(kinds, " ") != "finding finding check authorship" {
		t.Errorf("kinds: %v", kinds)
	}
	for _, private := range []string{"CANARY-kept-back", "CANARY-excluded", secretCanary, ada.root, "other.go", ".env"} {
		if strings.Contains(out, private) {
			t.Errorf("%q was exported", private)
		}
	}
	if sum := all[3].Authorship; sum.Lines != 1 || sum.AI != 1 || !slices.Equal(all[3].Withheld, []string{"some files"}) {
		t.Errorf("the authorship counts a file that is kept back, or does not say so: %+v, %v", sum, all[3].Withheld)
	}
	wantText(t, ada.must("evidence", "list", "--json"), `"authorship":[]`)
	ada.must("evidence", "push")
	wantText(t, ada.must("evidence", "list"), "1 added line: 1 by AI (claude-code 1), 0 by people, 0 unknown on this commit, says you; without files that a rule keeps back")
	// The preview says so, and holds the very same lines.
	preview := ada.must("evidence", "export", "--dry-run")
	wantText(t, preview, "Stays here:", "finding trail/f2: .trace-policy says no-share billing/other.go", "finding trail/f3: the file is excluded from Trace",
		"who wrote 3 lines of a file: .trace-policy says no-share billing/other.go")
	var shown struct {
		DryRun bool `json:"dry_run"`
		Shares struct {
			Statements []json.RawMessage `json:"statements"`
			Withheld   []share.Withheld  `json:"withheld"`
		} `json:"shares"`
	}
	ada.decode(&shown, "evidence", "export", "--dry-run")
	var lines strings.Builder
	for _, line := range shown.Shares.Statements {
		lines.Write(append(line, '\n'))
	}
	if !shown.DryRun || lines.String() != out || len(shown.Shares.Withheld) != 3 {
		t.Errorf("the preview differs from the export:\n%s\n%s", lines.String(), out)
	}

	// A change cannot drop the base's rule, and the rule holds for what
	// arrives too.
	ada.git("checkout", "-q", "main")
	ada.write(".trace-policy", "no-share billing/other.go\n")
	ada.git("add", ".trace-policy")
	ada.git("commit", "-qm", "policy")
	ada.git("checkout", "-q", "feature")
	ada.git("rebase", "-q", "main")
	ada.write(".trace-policy", "")
	wantText(t, ada.must("evidence", "export", "--dry-run"), "finding trail/f2: .trace-policy says no-share")
	ada.write(".trace-policy", "no-share [\n")
	if _, err := ada.trace("evidence", "export"); err == nil || !strings.Contains(err.Error(), "may not be shared") {
		t.Errorf("a policy that cannot be read: %v", err)
	}
	ada.git("checkout", "-q", ".trace-policy")

	file := filepath.Join(t.TempDir(), "evidence.jsonl")
	if err := os.WriteFile(file, []byte(out), 0600); err != nil {
		t.Fatal(err)
	}
	ben.git("checkout", "-q", "-b", "policy", "origin/main")
	ben.write(".trace-policy", "no-share billing/**\n")
	ben.git("add", ".trace-policy")
	ben.git("commit", "-qm", "policy")
	ben.git("push", "-q", "origin", "policy:main")
	ben.git("fetch", "-q", "origin")
	ben.git("checkout", "-q", "feature")
	var got evidence.Received
	ben.decode(&got, "evidence", "import", file)
	if got.Added != 2 || got.Refused[".trace-policy says no-share billing/**"] != 2 {
		t.Errorf("ben received %+v", got)
	}
}

// The author of a change controls the files in it, and must not be able to
// hide what others found by changing them.
func TestAChangeCannotHideItsFindings(t *testing.T) {
	ada, ben := newTeam(t)
	ben.finds("f1", "charges twice", "billing/retry.go", ben.head())
	ben.must("evidence", "push")

	mallory := member{ada.rewriteRepo, hex.EncodeToString(bytes.Repeat([]byte{7}, 32))}
	t.Setenv(notesig.KeyEnv, mallory.seed)
	key, err := notesig.LoadOrCreateKey()
	if err != nil {
		t.Fatal(err)
	}
	mallory.write(".trace-keys", mallory.read(".trace-keys")+notesig.TrustLine(key.Public().(ed25519.PublicKey))+" Mallory\n")
	mallory.write(".trace-policy", "no-share billing/**\n")
	mallory.write(".traceignore", "billing/\n")
	mallory.git("add", "-A")
	mallory.git("commit", "-qm", "harmless")
	mallory.git("push", "-q", "origin", "feature")
	wantText(t, mallory.must("evidence", "fetch"), "1 statement new", "finding trail f1: new -> open")
	mallory.must("trail", "finding", "resolve", "trail", "f1", "--reason", "nothing to see")
	wantText(t, mallory.must("evidence", "push", "--dry-run"), "finding trail/f1: the file is excluded from Trace")
	mallory.must("evidence", "push") // must not remove ben's statement either
	mallory.git("rm", "-q", "--cached", ".trace-policy", ".traceignore")
	mallory.git("commit", "-qm", "so that the closing goes out")
	mallory.git("push", "-q", "origin", "feature")
	for _, name := range []string{".trace-policy", ".traceignore"} {
		if err := os.Remove(filepath.Join(mallory.root, name)); err != nil {
			t.Fatal(err)
		}
	}
	mallory.must("evidence", "push")
	mallory.write(".trace-policy", "no-share billing/**\n")
	mallory.write(".traceignore", "billing/\n")
	mallory.git("add", "-A")
	mallory.git("commit", "-qm", "and now hide it")
	mallory.git("push", "-q", "origin", "feature")

	ben.git("fetch", "-q", "origin")
	ben.git("reset", "-q", "--hard", "origin/feature")
	ben.must("evidence", "fetch")
	// A fresh clone holds nothing but what is in the repository.
	carl := ada.join(ada.seed[:62] + "09")
	carl.must("evidence", "fetch")
	for name, m := range map[string]member{"ben": ben, "carl": carl} {
		v := m.known()
		if len(v.Findings) != 1 || v.Findings[0].Status != "open" || len(v.Findings[0].History) != 2 || v.Findings[0].History[1].Counts {
			t.Errorf("%s knows %+v", name, v.Findings)
		}
		wantText(t, m.must("evidence", "list"), "(not in .trace-keys) at ", "this does not count, because .trace-keys does not list the key")
		out, _ := m.trace("verify", "--json")
		var r verifyReport
		if err := json.Unmarshal([]byte(out), &r); err != nil {
			t.Fatal(err)
		}
		if len(r.Findings) != 1 || r.Readiness == readyToReview {
			t.Errorf("%s: verify says %s with %+v", name, r.Readiness, r.Findings)
		}
	}
	if n := ben.count("SELECT COUNT(*) FROM trail_findings WHERE status='open'"); n != 1 {
		t.Error("ben's own trail follows a stranger")
	}
	wantText(t, ben.must("trail", "finding", "show", "trail", "f1"), "(open)", "reported by you", "resolved by ", "this does not count")
	wantText(t, carl.must("trail", "finding", "show", "trail", "f1"), "[high] billing/retry.go:4 charges twice (open) f1", "reported by Ben")

	// Rules that cannot even be read hide nothing either.
	ben.write(".trace-policy", "no-share [\n")
	ben.write(".traceignore", "!x\n")
	ben.git("commit", "-qam", "broken")
	if v := ben.known(); len(v.Findings) != 1 || v.Findings[0].Status != "open" {
		t.Errorf("with rules that cannot be read: %+v", v.Findings)
	}
}

// Whoever is taken off the list on the main branch closes nothing any more, on
// older branches too.
func TestARevokedKeyDoesNotCount(t *testing.T) {
	ada, ben := newTeam(t)
	ada.finds("f1", "charges twice", "billing/retry.go", ada.head())
	ada.must("evidence", "push")
	ben.must("evidence", "fetch")
	ben.must("trail", "finding", "resolve", "trail", "f1")
	ben.must("evidence", "push")
	wantText(t, ada.must("evidence", "fetch"), "finding trail f1: open -> resolved")
	if v := ada.known(); v.Findings[0].Status != "resolved" {
		t.Fatalf("before: %+v", v.Findings)
	}
	keys, _, _ := strings.Cut(ada.read(".trace-keys"), "\n")
	ada.git("checkout", "-q", "-b", "keys", "origin/main")
	ada.write(".trace-keys", keys+"\n")
	ada.git("commit", "-qam", "ben left")
	ada.git("push", "-q", "origin", "keys:main")
	ada.git("fetch", "-q", "origin")
	ada.git("checkout", "-q", "feature")
	if v := ada.known(); v.Findings[0].Status != "open" || v.Findings[0].History[1].Counts {
		t.Errorf("after: %+v", v.Findings)
	}
	if n := ada.count("SELECT COUNT(*) FROM trail_findings WHERE status='open'"); n != 1 {
		t.Error("the trail still says that it is resolved")
	}
}

// What cannot be read is neither shown as fine nor thrown away.
func TestEvidenceThatCannotBeRead(t *testing.T) {
	ada, ben := newTeam(t)
	head := ada.head()
	ada.finds("f1", "charges twice", "billing/retry.go", head)
	ada.must("evidence", "push")
	const newer = `{"trace_evidence":2,"kind":"prophecy"}`
	if _, err := gitx.PushEvidence(t.Context(), ada.root, "origin", func(now gitx.EvidenceLines) gitx.EvidenceLines {
		now[head] = append(now[head], []byte(newer), []byte("not json"))
		return now
	}); err != nil {
		t.Fatal(err)
	}
	wantText(t, ben.must("evidence", "fetch"), "2 statements new", "left out 1 statement: it needs a newer Trace", "left out 1 statement: it is damaged")
	wantText(t, ben.must("evidence", "list"), "charges twice", "1 shared statement left out: it is damaged\n1 shared statement left out: it needs a newer Trace")
	text, _ := ben.trace("verify")
	wantText(t, text, "1 shared statement left out: it needs a newer Trace")
	ben.finds("f2", "odd name", "billing/retry.go", head)
	ben.must("evidence", "push")
	if out := ben.git("notes", "--ref="+gitx.EvidenceRef, "show", head); !strings.Contains(out, newer) || !strings.Contains(out, "not json") {
		t.Errorf("ben's push threw away what he cannot read:\n%s", out)
	}

	// The trusted branch says what may be known here. When that cannot be
	// read, a finding may be missing, and no change is ready.
	ben.must("trail", "finding", "dismiss", "trail", "f1")
	ben.must("trail", "finding", "dismiss", "trail", "f2")
	ben.git("checkout", "-q", "-b", "policy", "origin/main")
	ben.write(".trace-policy", "no-share [\n")
	ben.git("add", ".trace-policy")
	ben.git("commit", "-qm", "policy")
	ben.git("push", "-q", "origin", "policy:main")
	ben.git("fetch", "-q", "origin")
	ben.git("checkout", "-q", "feature")
	out, _ := ben.trace("verify", "--json")
	var r verifyReport
	if err := json.Unmarshal([]byte(out[strings.Index(out, "{"):]), &r); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if !r.Shared.Unavailable || r.Readiness != reviewPending || !strings.Contains(strings.Join(r.NextActions, "|"), "make the evidence that others shared readable") {
		t.Errorf("verify: %s, %v, %q", r.Readiness, r.Shared.Unavailable, r.NextActions)
	}
	if _, err := ben.trace("evidence", "push"); err == nil {
		t.Error("sharing works without knowing what may be shared")
	}
}

func TestEvidenceWithoutText(t *testing.T) {
	ada, ben := newTeam(t)
	ada.finds("f1", "charges twice", "billing/retry.go", ada.head())
	ada.must("evidence", "push")
	ben.must("evidence", "fetch")

	finding := func(m member, flags ...string) evidence.Signed {
		t.Helper()
		for _, s := range statements(t, m.must(append([]string{"evidence", "export"}, flags...)...)) {
			if s.Finding != nil {
				return s
			}
		}
		t.Fatal("missing signed finding")
		return evidence.Signed{}
	}

	reused := finding(ada, "--without-text", "--recipients-only")
	if reused.Finding.Title != "charges twice" || reused.Audience != evidence.ForRepository {
		t.Fatalf("expected the original repository statement, got %s", reused.Line)
	}
	updated := finding(ada, "--without-text", "--recipients-only", "--again")
	if updated.Finding.Title != "" || !slices.Contains(updated.Withheld, "title") || updated.Audience != evidence.ForRecipients {
		t.Errorf("expected a new signature with the title withheld, got %s", updated.Line)
	}
	forwarded := finding(ben, "--without-text", "--recipients-only", "--again")
	if !bytes.Equal(forwarded.Line, reused.Line) {
		t.Errorf("expected forwarding to preserve the signed statement, got %s", forwarded.Line)
	}
	for _, sub := range []string{"push", "export"} {
		help := strings.Join(strings.Fields(ada.must("evidence", sub, "--help")), " ")
		wantText(t, help, "Use --again for your earlier statements", "Forwarded statements can still contain text")
	}
}

func TestSharingOptions(t *testing.T) {
	ada, ben := newTeam(t)
	head := ada.head()
	ada.finds("f1", "charges twice", "billing/retry.go", head)
	ada.eval("unit", false)
	ada.must("evidence", "approve", "--reason", "fine")
	file := filepath.Join(t.TempDir(), "evidence.jsonl")
	wantText(t, ada.must("evidence", "export", "--recipients-only", "--without-text", "--expires", "30d", "--out", file), "wrote 4 statements about ")
	if _, err := ada.trace("evidence", "export", "--out", file); err == nil {
		t.Error("the export replaced a file")
	}
	for _, bad := range []string{"30", "0d", "-1d", "1s", "soon", "3 d"} {
		if _, err := ada.trace("evidence", "export", "--expires", bad); err == nil {
			t.Errorf("--expires %s was accepted", bad)
		}
	}
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{"charges twice", "TestRetry", "fine"} {
		if strings.Contains(string(b), text) {
			t.Errorf("%q was exported", text)
		}
	}
	for _, s := range statements(t, string(b)) {
		if s.Audience != evidence.ForRecipients || s.ExpiresAt == 0 {
			t.Errorf("statement: %s", s.Line)
		}
	}
	if info, err := os.Stat(file); err != nil || runtime.GOOS != "windows" && info.Mode().Perm() != 0600 {
		t.Errorf("mode of the file: %v, %v", info.Mode(), err)
	}

	// Ben keeps them to himself, and what he says about them too.
	wantText(t, ben.must("evidence", "import", file), "4 statements new, 0 known already", "finding trail f1: new -> open")
	wantText(t, ben.must("evidence", "list"), "(title not shared)")
	ben.must("trail", "finding", "resolve", "trail", "f1", "--reason", "CANARY-entrusted")
	preview := ben.must("evidence", "push", "--dry-run")
	wantText(t, preview, "0 statements", "finding trail/f1: it was given to you, not to the repository", "check ", "decision ")
	ben.must("evidence", "push")
	if tip, _ := gitx.EvidenceTip(t.Context(), ben.root); tip != "" {
		t.Error("ben passed on what was given to him")
	}
	back := ben.must("evidence", "export", "--recipients-only")
	if all := statements(t, back); len(all) != 1 || all[0].Finding.Status != "resolved" {
		t.Errorf("ben's answer: %s", back)
	}
	bundle := filepath.Join(t.TempDir(), "history.tar.gz")
	if err := writeBundle(ben.root, bundle); err != nil {
		t.Fatal(err)
	}
	cem := member{cloneRewriteRepo(t, ben.rewriteRepo), ada.seed[:62] + "09"}
	if err := readBundle(cem.root, bundle); err != nil {
		t.Fatal(err)
	}
	if n := cem.count("SELECT COUNT(*) FROM evidence WHERE signer<>''"); n != 0 {
		t.Errorf("ben's bundle passes on %d statements that were given to him", n)
	}

	// Somebody changed a statement in the history that is imported.
	ben.exec("UPDATE evidence SET body=replace(body,'\"severity\":\"high\"','\"severity\":\"low\"') WHERE signer<>''")
	if err := ben.e.Close(); err != nil {
		t.Fatal(err)
	}
	dan := member{cloneRewriteRepo(t, ada.rewriteRepo), ada.seed[:62] + "0a"}
	out := dan.must("import", "--from", filepath.Join(ben.root, ".trace", "trace.db"))
	wantText(t, out, "left out 1 statement: its signature does not match")
	if n := dan.count("SELECT COUNT(*) FROM evidence WHERE signer<>'' AND kind='finding'"); n != 0 {
		t.Errorf("%d changed statements were taken in", n)
	}

	// Sharing for real later brings the title and has no end.
	ada.must("evidence", "push", "--expires", "1h")
	ada.must("evidence", "push")
	expires := func() (n int64) {
		lines, err := gitx.ReadEvidence(t.Context(), ada.root)
		if err != nil {
			t.Fatal(err)
		}
		for _, line := range lines[head] {
			if s, err := evidence.Parse(line); err == nil && s.Finding != nil {
				n = s.ExpiresAt
			}
		}
		return n
	}
	if expires() == 0 {
		t.Error("pushing again without --expires removed the end")
	}
	wantText(t, ada.must("evidence", "push", "--again"), "sent 4 new statements to origin, removed 4")
	if expires() != 0 {
		t.Error("--again did not share it without an end")
	}
	ben.must("evidence", "fetch")
	if v := ben.known(); v.Findings[0].Title != "charges twice" {
		t.Errorf("ben knows %+v", v.Findings[0])
	}
}

func TestTakingBackWhatWasShared(t *testing.T) {
	ada, ben := newTeam(t)
	head := ada.head()
	ada.finds("f1", "charges twice", "billing/retry.go", head)
	ada.finds("f2", "odd name", "billing/retry.go", head)
	ada.must("evidence", "approve")
	ada.must("evidence", "push")
	ben.must("evidence", "fetch")
	if _, err := ben.trace("evidence", "withdraw", "trail/f1"); err == nil || !strings.Contains(err.Error(), "no statement of yours") {
		t.Errorf("ben took back what ada said: %v", err)
	}
	if _, err := ada.trace("evidence", "withdraw"); err == nil {
		t.Error("nothing was named")
	}
	wantText(t, ada.must("evidence", "withdraw", "trail/f1"), "took back 1 statement here")
	wantText(t, ada.must("evidence", "push"), "sent 1 new statement to origin, removed 1")
	wantText(t, ben.must("evidence", "fetch"), "1 taken back by their signer")
	if v := ben.known(); len(v.Findings) != 1 || v.Findings[0].ID != "f2" {
		t.Errorf("ben knows %+v", v.Findings)
	}
	wantText(t, ada.must("evidence", "push", "--dry-run"), "finding trail/f1: you took it back")
	if v := ada.known(); len(v.Findings) != 2 {
		t.Errorf("ada lost her own finding: %+v", v.Findings)
	}
	// What becomes of it later is news again.
	ada.must("trail", "finding", "resolve", "trail", "f1")
	wantText(t, ada.must("evidence", "push"), "sent 1 new statement")

	wantText(t, ada.must("evidence", "withdraw", "--all"), "took back 4 statements here")
	wantText(t, ada.must("evidence", "withdraw", "--all"), "nothing of yours to take back")
	ada.must("evidence", "push")
	ben.must("evidence", "fetch")
	if v := ben.known(); len(v.Findings)+len(v.Checks)+len(v.Decisions)+len(v.Authorship) != 0 {
		t.Errorf("ben still knows %+v", v)
	}
}

// Two people push at the same moment. The one who comes second starts over,
// and nothing is lost.
func TestPushingAtTheSameTime(t *testing.T) {
	ada, ben := newTeam(t)
	head := ada.head()
	people := []member{ada, ben}
	for round := range 4 {
		var running []*exec.Cmd
		var outputs []*bytes.Buffer
		for i, m := range people {
			m.finds(string(rune('a'+2*round+i)), "finding", "billing/retry.go", head)
			cmd := exec.Command(os.Args[0], "--repo", m.root, "evidence", "push")
			cmd.Env = append(os.Environ(), notesig.KeyEnv+"="+m.seed)
			out := &bytes.Buffer{}
			cmd.Stdout, cmd.Stderr = out, out
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			running, outputs = append(running, cmd), append(outputs, out)
		}
		for i, cmd := range running {
			if err := cmd.Wait(); err != nil {
				t.Fatalf("round %d: %v: %s", round, err, outputs[i])
			}
		}
	}
	for _, m := range people {
		m.must("evidence", "fetch")
		if v := m.known(); len(v.Findings) != 8 {
			t.Errorf("%d of 8 findings arrived", len(v.Findings))
		}
	}
}

func TestAPushThatFailsSharesNothing(t *testing.T) {
	ada, ben := newTeam(t)
	ada.finds("f1", "charges twice", "billing/retry.go", ada.head())
	server := ada.git("remote", "get-url", "origin")
	hook := filepath.Join(server, "hooks", "update")
	if err := os.WriteFile(hook, []byte("#!/bin/sh\necho no thanks >&2\nexit 1\n"), 0755); err != nil {
		t.Fatal(err)
	}
	if out, err := ada.trace("evidence", "push"); err == nil || !strings.Contains(err.Error(), "no thanks") {
		t.Fatalf("a refused push: %v %s", err, out)
	}
	if tip, err := gitx.EvidenceTip(t.Context(), ada.root); err != nil || tip != "" {
		t.Errorf("unsent statements stay in the notes: %q, %v", tip, err)
	}
	wantText(t, ada.must("evidence", "push", "--dry-run"), "2 statements, 2 of them new")
	if err := os.Remove(hook); err != nil {
		t.Fatal(err)
	}
	wantText(t, ada.must("evidence", "push"), "sent 2 new statements")
	wantText(t, ada.must("op", "log"), "evidence push", "2 statements sent to origin")

	// A clone that never ran `trace init` can read, and cannot write.
	if err := ben.e.Close(); err != nil { // Windows keeps files that are open
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(ben.root, ".trace")); err != nil {
		t.Fatal(err)
	}
	wantText(t, ben.must("evidence", "fetch"), "2 statements new")
	wantText(t, ben.must("evidence", "list"), "charges twice")
	for _, args := range [][]string{{"push"}, {"export"}, {"approve"}, {"import", "-"}, {"withdraw", "--all"}} {
		if _, err := ben.trace(append([]string{"evidence"}, args...)...); err == nil {
			t.Errorf("evidence %s worked without history", args[0])
		}
	}
	if _, err := os.Stat(filepath.Join(ben.root, ".trace")); err == nil {
		t.Error("reading made a history")
	}
}

// A preview makes no key, and shows the lines without a signature.
func TestAPreviewMakesNoKey(t *testing.T) {
	ada, _ := newTeam(t)
	ada.finds("f1", "charges twice", "billing/retry.go", ada.head())
	os.Unsetenv(notesig.KeyEnv)
	out := mustRunRoot(t, ada.root, "evidence", "push", "--dry-run")
	wantText(t, out, "with a key that Trace makes the first time you share")
	out = mustRunRoot(t, ada.root, "evidence", "push", "--dry-run", "--json")
	if strings.Contains(out, "signature") || !strings.Contains(out, "charges twice") {
		t.Errorf("preview: %s", out)
	}
	if files, _ := filepath.Glob(filepath.Join(os.Getenv("TRACE_HOME"), "*.key")); slices.ContainsFunc(files, func(f string) bool { return strings.HasSuffix(f, notesig.KeyFile) }) {
		t.Error("the preview made a key")
	}
}

// On the main branch the default change is empty. That is not the same as
// having nothing to share.
func TestARangeWithoutCommits(t *testing.T) {
	ada, _ := newTeam(t)
	ada.git("checkout", "-q", "main")
	ada.must("evidence", "approve", "--reason", "looks right")
	for _, args := range [][]string{{"push"}, {"push", "--dry-run"}, {"export"}, {"list"}} {
		if out, err := ada.trace(append([]string{"evidence"}, args...)...); err == nil || !strings.Contains(err.Error(), "this branch has no commits of its own; name a change with --rev") {
			t.Errorf("%v: %v\n%s", args, err, out)
		}
		if out, err := ada.trace(append([]string{"evidence", "--rev", "HEAD..HEAD"}, args...)...); err == nil {
			t.Errorf("%v of an empty range:\n%s", args, out)
		}
	}
	wantText(t, ada.must("evidence", "list", "--all"), "Everything that is known", "you approved this commit")
	wantText(t, ada.must("evidence", "push", "--rev", "HEAD"), "sent ")
	wantText(t, ada.must("evidence", "list", "--rev", "HEAD"), "What is known about ", "you approved this commit")
}
