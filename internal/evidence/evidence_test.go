package evidence

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"fmt"
	"maps"
	"math/rand/v2"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/UseTrace-SI/trace-cli/internal/notesig"
	"github.com/UseTrace-SI/trace-cli/internal/store"
)

var (
	c1 = strings.Repeat("1", 40)
	c2 = strings.Repeat("2", 40)
	c3 = strings.Repeat("3", 40)
)

// computer is one clone with its own history and key.
type computer struct {
	t   *testing.T
	db  *store.DB
	key ed25519.PrivateKey
	r   Reader
}

func newComputer(t *testing.T, seed byte) *computer {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "trace.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	c := &computer{t: t, db: db, key: keyOf(seed)}
	c.r = Reader{DB: db, Key: c.key.Public().(ed25519.PublicKey), Now: time.UnixMilli(5_000_000_000_000)}
	c.exec("INSERT INTO trails(id,title,kind,base_step,head_step,created_at) VALUES('t','T','feature',0,0,1)")
	return c
}

// friends makes computers that trust each other's keys.
func friends(t *testing.T, n int) []*computer {
	t.Helper()
	var all []*computer
	for i := range n {
		all = append(all, newComputer(t, byte(i+1)))
	}
	for _, c := range all {
		for _, other := range all {
			c.r.Trust.Add(other.r.Key)
		}
	}
	return all
}

func (c *computer) exec(query string, args ...any) {
	c.t.Helper()
	if _, err := c.db.Exec(query, args...); err != nil {
		c.t.Fatal(err)
	}
}

// report is what a review at revision does with a finding.
func (c *computer) report(finding, revision string) {
	c.t.Helper()
	c.exec(`INSERT INTO trail_findings(trail_id,finding_id,severity,summary,file,line,status,review_head) VALUES('t',?,'high','charges twice','billing/retry.go',4,'open',?)
		ON CONFLICT DO UPDATE SET status='open',review_head=excluded.review_head,closed_head='',reason='',severity=severity`, finding, revision)
}

func (c *computer) close(finding, status, revision, reason string) {
	c.t.Helper()
	c.exec("UPDATE trail_findings SET status=?,closed_head=?,reason=? WHERE finding_id=?", status, revision, reason, finding)
}

// lines are all statements this computer can pass on, signed.
func (c *computer) lines() [][]byte {
	c.t.Helper()
	entries, err := c.r.List(context.Background(), "", "")
	if err != nil {
		c.t.Fatal(err)
	}
	var out [][]byte
	for _, e := range entries {
		out = append(out, c.line(e))
	}
	return out
}

func (c *computer) line(e Entry) []byte {
	c.t.Helper()
	if e.Key != nil {
		return e.Line
	}
	e.Audience = ForRepository
	signed, err := Sign(e.Statement, c.key)
	if err != nil {
		c.t.Fatalf("%v: %+v", err, e.Statement)
	}
	return signed.Line
}

func (c *computer) receive(lines [][]byte) Received {
	c.t.Helper()
	return c.receiveWith(lines, Rules{})
}

func (c *computer) receiveWith(lines [][]byte, rules Rules) Received {
	c.t.Helper()
	tx, err := c.db.Begin()
	if err != nil {
		c.t.Fatal(err)
	}
	defer tx.Rollback()
	report, err := Receive(context.Background(), tx, c.r, "test", lines, rules)
	if err != nil {
		c.t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		c.t.Fatal(err)
	}
	return report
}

func (c *computer) state(finding string) State {
	c.t.Helper()
	states, err := c.r.Findings(context.Background(), Subject("t", finding))
	if err != nil {
		c.t.Fatal(err)
	}
	if len(states) != 1 {
		c.t.Fatalf("%d states of finding %s", len(states), finding)
	}
	return states[0]
}

// row is the status that the trail shows.
func (c *computer) row(finding string) string {
	c.t.Helper()
	var status string
	if err := c.db.QueryRow("SELECT status||' '||closed_head||' '||reason FROM trail_findings WHERE finding_id=?", finding).Scan(&status); err != nil {
		c.t.Fatal(err)
	}
	return strings.TrimSpace(status)
}

func (c *computer) count(query string) (n int) {
	c.t.Helper()
	if err := c.db.QueryRow(query).Scan(&n); err != nil {
		c.t.Fatal(err)
	}
	return n
}

func describe(s State) string {
	var closed, claims []string
	for _, e := range s.Closed {
		closed = append(closed, e.ID)
	}
	for _, e := range s.Claims {
		claims = append(claims, e.ID)
	}
	slices.Sort(closed)
	slices.Sort(claims)
	return fmt.Sprintf("%s/%s open=%v disputed=%v shown=%s closed=%v claims=%v versions=%d", s.Trail, s.ID, s.Open, s.Disputed, s.Shown.ID, closed, claims, len(s.History))
}

// Ada closes a finding on the train while Ben's review of a newer commit
// reports it again. Her closing arrives last and must not hide his report.
func TestAnOldOfflineClosingDoesNotHideANewerReport(t *testing.T) {
	all := friends(t, 2)
	ada, ben := all[0], all[1]
	ada.report("f", c1)
	if got := ben.receive(ada.lines()); got.Added != 1 || len(got.Changed) != 1 || got.Changed[0] != (Change{Trail: "t", Finding: "f", After: "open"}) {
		t.Fatalf("ben received %+v", got)
	}
	ada.close("f", "resolved", c1, "fixed on the train")
	ben.report("f", c2)

	for _, c := range []*computer{ada, ben} {
		other := ben
		if c == ben {
			other = ada
		}
		c.receive(other.lines())
		s := c.state("f")
		if !s.Open || !s.Disputed || s.Shown.Revision != c2 || len(s.Closed) != 1 || s.Closed[0].Finding.Reason != "fixed on the train" {
			t.Errorf("after both arrived: %s", describe(s))
		}
		if c.row("f") != "open" {
			t.Errorf("the trail says %q", c.row("f"))
		}
	}

	// Ada looks at it again. She knows both versions now, so it is closed.
	ada.close("f", "resolved", c3, "fixed again")
	if got := ben.receive(ada.lines()); len(got.Changed) != 1 || got.Changed[0].After != "resolved" {
		t.Errorf("ben received %+v", got)
	}
	if s := ben.state("f"); s.Open || s.Disputed || ben.row("f") != "resolved "+c3+" fixed again" {
		t.Errorf("after the second closing: %s, the trail says %q", describe(s), ben.row("f"))
	}
	// Taking that over was no statement of Ben's.
	if n := ben.count("SELECT COUNT(*) FROM evidence WHERE signer=''"); n != 1 {
		t.Errorf("ben made one statement, the log has %d in his name", n)
	}
}

// Who knew what decides, not whose clock is ahead.
func TestAWrongClockDoesNotMatter(t *testing.T) {
	all := friends(t, 2)
	ada, ben := all[0], all[1]
	ada.report("f", c1)
	ben.receive(ada.lines())
	ben.report("f", c1)
	ben.close("f", "dismissed", c1, "by design")
	ben.exec("UPDATE evidence SET at=1000 WHERE signer=''") // 1970
	ada.receive(ben.lines())
	if s := ada.state("f"); s.Open || s.Shown.Finding.Reason != "by design" {
		t.Errorf("a closing with an old time: %s", describe(s))
	}
}

func TestReceivingAgainChangesNothing(t *testing.T) {
	all := friends(t, 2)
	ada, ben := all[0], all[1]
	ada.report("f", c1)
	ada.close("f", "resolved", c1, "")
	lines := ada.lines()
	if got := ben.receive(append(slices.Clone(lines), lines...)); got.Added != 2 || got.Known != 2 {
		t.Errorf("twice in one go: %+v", got)
	}
	before := ben.count("SELECT COUNT(*) FROM evidence")
	if got := ben.receive(lines); got.Added != 0 || got.Known != 2 || len(got.Changed) != 0 || ben.count("SELECT COUNT(*) FROM evidence") != before {
		t.Errorf("once more: %+v", got)
	}
	// Ada's own statements come back to her.
	if got := ada.receive(ben.lines()); got.Added != 0 || got.Known != 2 || ada.count("SELECT COUNT(*) FROM evidence") != 2 {
		t.Errorf("own statements: %+v", got)
	}
}

func TestStrangersMayReportButNotClose(t *testing.T) {
	all := friends(t, 2)
	ada, ben, eve := all[0], all[1], newComputer(t, 9)
	ada.report("f", c1)
	ben.receive(ada.lines())
	eve.receive(ada.lines())
	eve.report("f", c1)
	eve.close("f", "resolved", c1, "trust me")
	got := ben.receive(eve.lines())
	if s := ben.state("f"); !s.Open || s.Disputed || len(s.Claims) != 1 || !s.Shown.Trusted || len(got.Changed) != 0 {
		t.Errorf("a stranger's closing: %s, %+v", describe(s), got)
	}

	// Ada's closing stands. A stranger's new report opens it again, since
	// nobody has to be trusted to point at a problem.
	ada.close("f", "resolved", c2, "")
	ben.receive(ada.lines())
	if s := ben.state("f"); s.Open {
		t.Fatalf("ada's closing: %s", describe(s))
	}
	eve.receive(ada.lines())
	eve.report("f", c3)
	ben.receive(eve.lines())
	if s := ben.state("f"); !s.Open || !s.Disputed || s.Shown.Trusted {
		t.Errorf("a stranger's report: %s", describe(s))
	}

	// Eve's key is added to the list, and later taken out again.
	trusted := notesig.Trust{}
	for _, c := range []*computer{ada, ben, eve} {
		trusted.Add(c.r.Key)
	}
	was := ben.r.Trust
	eve.close("f", "dismissed", c3, "")
	ben.r.Trust = trusted
	ben.report("f", c1)
	eve.receive(ben.lines())
	eve.close("f", "dismissed", c3, "not a bug")
	eve.exec("UPDATE trail_findings SET severity='low' WHERE finding_id='f'")
	ben.receive(eve.lines())
	if s := ben.state("f"); s.Open || !strings.HasPrefix(ben.row("f"), "dismissed") {
		t.Fatalf("eve is trusted now: %s, the trail says %q", describe(s), ben.row("f"))
	}
	own := ben.count("SELECT COUNT(*) FROM evidence WHERE signer=''")
	ben.r.Trust = was
	ben.receiveWith(nil, Rules{Again: true})
	if s := ben.state("f"); !s.Open || ben.row("f") != "open" {
		t.Errorf("eve's key is gone: %s, the trail says %q", describe(s), ben.row("f"))
	}
	if n := ben.count("SELECT COUNT(*) FROM evidence WHERE signer=''"); n != own {
		t.Errorf("that added %d statements in ben's name", n-own)
	}
}

func TestLinesThatAreRefused(t *testing.T) {
	ada := newComputer(t, 1)
	good := Statement{Kind: Finding, ID: "0123456789abcdef", Revision: c1, At: 7, Audience: ForRepository,
		Finding: &FindingVersion{Trail: "t", ID: "f", Status: "open", Severity: "high", Title: "t", File: "a/b.go", Line: 3}}
	sign := func(change func(*Statement)) []byte {
		s := good
		f := *good.Finding
		s.Finding = &f
		change(&s)
		b, err := Encode(Statement{Version: 1, Kind: s.Kind, ID: s.ID, Repository: s.Repository, Revision: s.Revision, At: s.At, Audience: s.Audience,
			ExpiresAt: s.ExpiresAt, Withheld: s.Withheld, Finding: s.Finding, Check: s.Check, Withdrawal: s.Withdrawal, Authorship: s.Authorship, Decision: s.Decision})
		if err != nil {
			t.Fatal(err)
		}
		line, err := notesig.SignRecord(b, ada.key)
		if err != nil {
			t.Fatal(err)
		}
		return line
	}
	fine := sign(func(*Statement) {})
	if _, err := Parse(fine); err != nil {
		t.Fatalf("a good line: %v", err)
	}
	unsigned, err := Encode(Statement{Version: 1, Kind: good.Kind, ID: good.ID, At: 7, Audience: ForRepository, Finding: good.Finding})
	if err != nil {
		t.Fatal(err)
	}
	secret := "ghp_" + strings.Repeat("aB3dE6gH9", 4)
	for name, c := range map[string]struct {
		line []byte
		want Problem
	}{
		"no JSON":         {[]byte("hello"), ErrDamaged},
		"cut off":         {fine[:len(fine)-9], ErrDamaged},
		"a note":          {[]byte(`{"version":"0.1.0"}`), ErrDamaged},
		"too long":        {sign(func(s *Statement) { s.Finding.Title = strings.Repeat("x", MaxLine) }), ErrDamaged},
		"unsigned":        {unsigned, ErrUnsigned},
		"changed":         {bytes.Replace(fine, []byte(`"open"`), []byte(`"resolved"`), 1), ErrForged},
		"changed time":    {bytes.Replace(fine, []byte(`"at":7`), []byte(`"at":8`), 1), ErrForged},
		"newer":           {bytes.Replace(fine, []byte(`"trace_evidence":1`), []byte(`"trace_evidence":2`), 1), ErrNewer},
		"a secret":        {sign(func(s *Statement) { s.Finding.Title = "uses " + secret }), ErrSecret},
		"secret reason":   {sign(func(s *Statement) { s.Finding.Reason = "key is " + secret }), ErrSecret},
		"unknown kind":    {sign(func(s *Statement) { s.Kind = "opinion" }), ErrInvalid},
		"wrong body":      {sign(func(s *Statement) { s.Kind = Check }), ErrInvalid},
		"two bodies":      {sign(func(s *Statement) { s.Decision = &ReviewDecision{Verdict: "approved"} }), ErrInvalid},
		"unknown status":  {sign(func(s *Statement) { s.Finding.Status = "fixed" }), ErrInvalid},
		"a path outside":  {sign(func(s *Statement) { s.Finding.File = "../../etc/passwd" }), ErrInvalid},
		"absolute path":   {sign(func(s *Statement) { s.Finding.File = "/home/ada/a.go" }), ErrInvalid},
		"escape codes":    {sign(func(s *Statement) { s.Finding.Title = "\x1b[2Jgone" }), ErrInvalid},
		"no time":         {sign(func(s *Statement) { s.At = 0 }), ErrInvalid},
		"no commit":       {sign(func(s *Statement) { s.Revision = "main" }), ErrInvalid},
		"spaces in an ID": {sign(func(s *Statement) { s.ID = "0123 4567 89ab" }), ErrInvalid},
		"no audience":     {sign(func(s *Statement) { s.Audience = "" }), ErrInvalid},
		"wrong sum": {sign(func(s *Statement) {
			s.Kind, s.Finding, s.Authorship = Authorship, nil, &AuthorshipSummary{Base: c2, Lines: 3, AI: 1, Human: 1}
		}), ErrInvalid},
	} {
		if _, err := Parse(c.line); err != c.want {
			t.Errorf("%s: %v, want %v", name, err, c.want)
		}
		if got := ada.receive([][]byte{c.line}); got.Added != 0 || got.Refused[c.want.Error()] != 1 {
			t.Errorf("%s was not refused: %+v", name, got)
		}
	}
	if n := ada.count("SELECT COUNT(*) FROM evidence"); n != 0 {
		t.Errorf("%d refused lines were stored", n)
	}
	if err := (Statement{Version: 1}).validate(); err != ErrInvalid {
		t.Errorf("an empty statement: %v", err)
	}
}

func TestRules(t *testing.T) {
	all := friends(t, 2)
	ada, ben := all[0], all[1]
	ada.report("f", c1)
	ada.report("g", c1)
	ada.exec("UPDATE trail_findings SET file='private/key.go' WHERE finding_id='g'")
	private := func(s Statement) string {
		if strings.HasPrefix(s.Finding.File, "private/") {
			return "it is private"
		}
		return ""
	}
	got := ben.receiveWith(ada.lines(), Rules{Withhold: private})
	if got.Added != 2 || got.Refused["it is private"] != 1 || len(got.Changed) != 2 {
		t.Errorf("%+v", got) // g was first reported in another file
	}
	got = ben.receiveWith(ada.lines(), Rules{Belongs: func(Statement) bool { return false }})
	if got.Added+got.Known != 0 || got.Refused[refusedElsewhere] != 3 {
		t.Errorf("another repository: %+v", got)
	}
}

func TestWithdrawal(t *testing.T) {
	all := friends(t, 3)
	ada, ben, cem := all[0], all[1], all[2]
	ada.report("f", c1)
	lines := ada.lines()
	ben.receive(lines)
	ids := []string{ada.state("f").Shown.ID}
	withdraw := func(c *computer) [][]byte {
		s := Statement{Kind: Withdrawal, ID: "withdrawal-1", At: 9, Audience: ForRepository, Withdrawal: &WithdrawnIDs{IDs: ids}}
		signed, err := Sign(s, c.key)
		if err != nil {
			t.Fatal(err)
		}
		return [][]byte{signed.Line}
	}
	if got := ben.receive(withdraw(cem)); got.Withdrawn != 0 || ben.count("SELECT COUNT(*) FROM evidence WHERE kind='finding'") != 1 {
		t.Errorf("somebody else's withdrawal: %+v", got)
	}
	if got := ben.receive(withdraw(ada)); got.Withdrawn != 1 || ben.count("SELECT COUNT(*) FROM evidence WHERE kind='finding'") != 0 {
		t.Errorf("withdrawal: %+v", got)
	}
	// An old copy of the line does not bring it back, in either order.
	if got := ben.receive(lines); got.Refused[refusedWithdrawn] != 1 {
		t.Errorf("an old copy: %+v", got)
	}
	if got := cem.receive(append(slices.Clone(lines), withdraw(ada)...)); got.Withdrawn != 1 || cem.count("SELECT COUNT(*) FROM evidence WHERE kind='finding'") != 0 {
		t.Errorf("both at once: %+v", got)
	}
	// Ada keeps her own history.
	if ada.receive(withdraw(ada)); ada.count("SELECT COUNT(*) FROM evidence WHERE kind='finding'") != 1 || ada.row("f") != "open" {
		t.Error("ada lost her own finding")
	}
}

func TestExpiry(t *testing.T) {
	all := friends(t, 2)
	ada, ben := all[0], all[1]
	ada.report("f", c1)
	e := ada.state("f").Shown
	line := func(expires int64, audience string, withheld ...string) [][]byte {
		s := e.Statement
		f := *e.Finding
		s.ExpiresAt, s.Audience, s.Withheld = expires, audience, withheld
		if len(withheld) > 0 {
			f.Title = ""
		}
		s.Finding = &f
		signed, err := Sign(s, ada.key)
		if err != nil {
			t.Fatal(err)
		}
		return [][]byte{signed.Line}
	}
	now := ben.r.Now.UnixMilli()
	if got := ben.receive(line(now, ForRepository)); got.Refused[refusedExpired] != 1 {
		t.Errorf("past its end: %+v", got)
	}
	ben.receive(line(now+1000, ForRecipients, "title"))
	if s := ben.state("f"); s.Shown.Finding.Title != "" || s.Shown.Audience != ForRecipients {
		t.Errorf("%+v", s.Shown)
	}
	// The same statement with its title is worth keeping, the other way round
	// is not.
	if got := ben.receive(line(now+1000, ForRecipients)); got.Known != 1 || ben.state("f").Shown.Finding.Title == "" {
		t.Errorf("a fuller copy: %+v", got)
	}
	ben.receive(line(now+1000, ForRepository, "title"))
	if ben.state("f").Shown.Finding.Title == "" {
		t.Error("a copy without the title replaced the fuller one")
	}
	ben.receive(line(now+1000, ForRepository))
	if ben.state("f").Shown.Audience != ForRepository {
		t.Error("a copy for everybody did not replace the one for recipients")
	}
	ben.r.Now = ben.r.Now.Add(time.Second)
	if states, err := ben.r.Findings(context.Background(), ""); err != nil || len(states) != 0 {
		t.Errorf("after its end: %v, %v", states, err)
	}
	ben.receive(nil)
	if n := ben.count("SELECT COUNT(*) FROM evidence"); n != 0 {
		t.Errorf("%d expired statements stay stored", n)
	}
}

// Whatever people do offline and in whatever order their statements travel,
// everybody ends with the same answer, and a report that no closing knew of
// is open.
func TestEverybodyReachesTheSameAnswer(t *testing.T) {
	for seed := range uint64(24) {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			t.Parallel()
			rnd := rand.New(rand.NewPCG(seed, 7))
			all := friends(t, 3)
			commits := []string{c1, c2, c3}
			findings := []string{"f", "g"}
			for range 40 {
				c := all[rnd.IntN(len(all))]
				finding, commit := findings[rnd.IntN(2)], commits[rnd.IntN(3)]
				switch rnd.IntN(6) {
				case 0, 1:
					c.report(finding, commit)
				case 2:
					c.close(finding, "resolved", commit, "")
				case 3:
					c.close(finding, "dismissed", commit, fmt.Sprint("reason ", rnd.IntN(9)))
				default: // a part of somebody's statements arrives
					lines := all[rnd.IntN(len(all))].lines()
					rnd.Shuffle(len(lines), func(i, j int) { lines[i], lines[j] = lines[j], lines[i] })
					c.receive(lines[:rnd.IntN(len(lines)+1)])
				}
			}
			for range 2 {
				for _, c := range all {
					for _, other := range all {
						lines := other.lines()
						rnd.Shuffle(len(lines), func(i, j int) { lines[i], lines[j] = lines[j], lines[i] })
						c.receive(lines)
					}
				}
			}
			answers := map[string]bool{}
			for _, c := range all {
				states, err := c.r.Findings(context.Background(), "")
				if err != nil {
					t.Fatal(err)
				}
				var lines []string
				for _, s := range states {
					lines = append(lines, describe(s))
					if c.count("SELECT COUNT(*) FROM trail_findings WHERE finding_id='"+s.ID+"'") == 1 && strings.HasPrefix(c.row(s.ID), "open") != s.Open {
						t.Errorf("the trail says %q: %s", c.row(s.ID), describe(s))
					}
					known := map[string]bool{}
					for _, v := range s.History {
						for _, id := range v.Finding.After {
							known[id] = true
						}
					}
					for _, v := range s.History {
						if v.Finding.Open() && !known[v.ID] && !s.Open {
							t.Errorf("report %s was hidden by a closing that did not know it", v.ID)
						}
					}
				}
				slices.Sort(lines)
				answers[strings.Join(lines, "\n")] = true
			}
			if len(answers) != 1 {
				t.Errorf("the computers disagree:\n%s", strings.Join(slices.Collect(maps.Keys(answers)), "\n---\n"))
			}
		})
	}
}

func keyOf(seed byte) ed25519.PrivateKey {
	return ed25519.NewKeyFromSeed(bytes.Repeat([]byte{seed}, ed25519.SeedSize))
}

// About must find what reading everything and looking at each finding finds.
func TestAboutMissesNothing(t *testing.T) {
	c := newComputer(t, 1)
	commits, files := []string{"", c1, c2, c3}, []string{"", "a.go", "b.go", "dir/c d.go"}
	rng := rand.New(rand.NewPCG(3, 4))
	pick := func(from []string) string { return from[rng.IntN(len(from))] }
	for i := range 60 {
		c.exec("INSERT INTO trail_findings(trail_id,finding_id,severity,summary,file,status,review_head) VALUES('t',?,'low','x',?,'open',?)", fmt.Sprint(i), pick(files), pick(commits))
		if rng.IntN(2) == 0 {
			c.close(fmt.Sprint(i), "resolved", pick(commits), "")
		}
		if rng.IntN(4) == 0 {
			c.exec("UPDATE trail_findings SET file=?,review_head=?,status='open' WHERE finding_id=?", pick(files), pick(commits), fmt.Sprint(i))
		}
	}
	all, err := c.r.Findings(t.Context(), "")
	if err != nil || len(all) != 60 {
		t.Fatalf("%d findings, %v", len(all), err)
	}
	names := func(states []State) (out []string) {
		for _, s := range states {
			out = append(out, s.ID+" "+describe(s))
		}
		slices.Sort(out)
		return out
	}
	for round := range 40 {
		var askCommits, askFiles []string
		for range rng.IntN(3) {
			askCommits = append(askCommits, pick(commits[1:]))
		}
		for range rng.IntN(3) {
			askFiles = append(askFiles, pick(files))
		}
		want := slices.DeleteFunc(slices.Clone(all), func(s State) bool {
			return !slices.ContainsFunc(s.History, func(e Entry) bool {
				return slices.Contains(askCommits, e.Revision) || slices.Contains(askCommits, e.Finding.ClosedRevision) || slices.Contains(askFiles, e.Finding.File)
			})
		})
		got, err := c.r.About(t.Context(), askCommits, askFiles)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(names(got), names(want)) {
			t.Fatalf("round %d, about %v and %q:\n got %q\nwant %q", round, askCommits, askFiles, names(got), names(want))
		}
	}
}
