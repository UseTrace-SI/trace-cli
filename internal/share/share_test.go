package share

import (
	"bytes"
	"crypto/ed25519"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/UseTrace-SI/trace-cli/internal/evidence"
	"github.com/UseTrace-SI/trace-cli/internal/gitx"
)

var (
	ada = ed25519.NewKeyFromSeed(bytes.Repeat([]byte{1}, ed25519.SeedSize))
	ben = ed25519.NewKeyFromSeed(bytes.Repeat([]byte{2}, ed25519.SeedSize))

	first  = strings.Repeat("1", 40)
	second = strings.Repeat("2", 40)
)

const now = 1_000_000

func finding(t *testing.T, key ed25519.PrivateKey, id, file, commit string, change ...func(*evidence.Statement)) evidence.Signed {
	t.Helper()
	s := evidence.Statement{Kind: evidence.Finding, ID: id, Revision: commit, At: 1, Audience: evidence.ForRepository,
		Finding: &evidence.FindingVersion{Trail: "t", ID: "f", Status: "open", Severity: "high", Title: "charges twice", File: file}}
	for _, c := range change {
		c(&s)
	}
	return sign(t, key, s)
}

func sign(t *testing.T, key ed25519.PrivateKey, s evidence.Statement) evidence.Signed {
	t.Helper()
	signed, err := evidence.Sign(s, key)
	if err != nil {
		t.Fatal(err)
	}
	return signed
}

func TestCombine(t *testing.T) {
	place := func(s evidence.Signed) string { return s.Revision }
	withhold := func(file string) string {
		if file == "secret.go" {
			return "no"
		}
		return ""
	}
	until := func(end int64) func(*evidence.Statement) { return func(s *evidence.Statement) { s.ExpiresAt = end } }
	silent := func(s *evidence.Statement) { s.Finding.Title, s.Withheld = "", []string{"title"} }
	const kept1, kept2 = "finding-1", "finding-2"
	one, two := finding(t, ada, kept1, "a.go", first), finding(t, ben, kept2, "a.go", second)
	newer := []byte(`{"trace_evidence":9}`)
	withdrawal := func(key ed25519.PrivateKey, id string) evidence.Signed {
		return sign(t, key, evidence.Statement{Kind: evidence.Withdrawal, ID: "withdrawal-1", At: 1, Audience: evidence.ForRepository, Revision: first, Withdrawal: &evidence.WithdrawnIDs{IDs: []string{id}}})
	}
	adas, bens := withdrawal(ada, kept1), withdrawal(ben, kept1)
	for name, c := range map[string]struct {
		there gitx.EvidenceLines
		add   []evidence.Signed
		again bool
		want  gitx.EvidenceLines
	}{
		"nothing yet":                       {nil, []evidence.Signed{one, two}, false, gitx.EvidenceLines{first: {one.Line}, second: {two.Line}}},
		"what is there stays":               {gitx.EvidenceLines{first: {one.Line, newer}, second: {[]byte("garbage")}}, nil, false, gitx.EvidenceLines{first: {newer, one.Line}, second: {[]byte("garbage")}}},
		"a second copy goes":                {gitx.EvidenceLines{first: {one.Line}, second: {one.Line}}, nil, false, gitx.EvidenceLines{first: {one.Line}}},
		"expired ones go":                   {gitx.EvidenceLines{first: {finding(t, ada, kept1, "a.go", first, until(now)).Line, finding(t, ada, kept2, "a.go", first, until(now+1)).Line}}, nil, false, gitx.EvidenceLines{first: {finding(t, ada, kept2, "a.go", first, until(now+1)).Line}}},
		"what may not be shared goes":       {gitx.EvidenceLines{first: {finding(t, ben, kept1, "secret.go", first).Line, one.Line}}, nil, false, gitx.EvidenceLines{first: {one.Line}}},
		"the fuller one of two wins":        {gitx.EvidenceLines{first: {finding(t, ada, kept1, "a.go", first, silent).Line}}, []evidence.Signed{one}, false, gitx.EvidenceLines{first: {one.Line}}},
		"but does not lose to a poorer one": {gitx.EvidenceLines{first: {one.Line}}, []evidence.Signed{finding(t, ada, kept1, "a.go", first, silent)}, false, gitx.EvidenceLines{first: {one.Line}}},
		"unless it was asked for":           {gitx.EvidenceLines{first: {one.Line}}, []evidence.Signed{finding(t, ada, kept1, "a.go", first, silent)}, true, gitx.EvidenceLines{first: {finding(t, ada, kept1, "a.go", first, silent).Line}}},
		"taken back by its signer":          {gitx.EvidenceLines{first: {one.Line}}, []evidence.Signed{adas}, false, gitx.EvidenceLines{first: {adas.Line}}},
		"but not by somebody else":          {gitx.EvidenceLines{first: {one.Line}}, []evidence.Signed{bens}, false, gitx.EvidenceLines{first: {one.Line, bens.Line}}},
	} {
		got := combine(c.there, c.add, place, withhold, now, c.again)
		if missing(got, c.want) != 0 || missing(c.want, got) != 0 || len(got) != len(c.want) {
			t.Errorf("%s:\n got %q\nwant %q", name, got, c.want)
		}
	}
}

func TestExpiry(t *testing.T) {
	at := time.Date(2026, 3, 28, 12, 0, 0, 0, time.UTC)
	for text, want := range map[string]time.Time{"1d": at.AddDate(0, 0, 1), "3650d": at.AddDate(0, 0, 3650), "90m": at.Add(90 * time.Minute), "1m": at.Add(time.Minute)} {
		if got, err := Expiry(text, at); err != nil || got != want.UnixMilli() {
			t.Errorf("%s: %d, %v", text, got, err)
		}
	}
	if got, err := Expiry("", at); err != nil || got != 0 {
		t.Errorf("without one: %d, %v", got, err)
	}
	for _, text := range []string{"0d", "3651d", "-1d", "1.5d", "59s", "-1h", "1", "d", "tomorrow", "99999999999999999999d"} {
		if got, err := Expiry(text, at); err == nil {
			t.Errorf("%q was read as %d", text, got)
		}
	}
}

func TestCut(t *testing.T) {
	for _, s := range []string{"", "short", strings.Repeat("a", 20), strings.Repeat("é", 40), strings.Repeat("😀", 9), "abcdefghijklmnop😀😀"} {
		got := cut(s, 20)
		if len(got) > 20 || !utf8.ValidString(got) || len(s) <= 20 && got != s || len(s) > 20 && !strings.HasPrefix(s, strings.TrimSuffix(got, "…")) {
			t.Errorf("%q became %q", s, got)
		}
	}
}

// Of what one person says about the same thing, the last word counts, and
// what is about the last commit comes before what is about an older one.
func TestLatest(t *testing.T) {
	you, yourKey, them := By{You: true}, By{You: true, KeyID: "k1"}, By{KeyID: "k2"}
	v := View{
		Checks: []Check{
			{Name: "unit", Result: "failed", At: 5, By: you, Current: true},
			{Name: "unit", Result: "passed", At: 9, By: yourKey},
			{Name: "unit", Result: "passed", At: 1, By: them},
			{Name: "unit", Result: "failed", At: 2, By: them},
			{Name: "lint", Result: "passed", At: 1, By: them},
		},
		Decisions:  []Decision{{ID: "1", Verdict: "approved", At: 3, By: them}, {ID: "2", Verdict: "changes_requested", At: 4, By: them}, {ID: "3", Verdict: "approved", At: 1, By: you}},
		Authorship: []Authorship{{Revision: first, AuthorshipSummary: evidence.AuthorshipSummary{Unknown: 0}}, {Revision: second, Current: true, AuthorshipSummary: evidence.AuthorshipSummary{Unknown: 4}}, {Revision: second, Current: true, AuthorshipSummary: evidence.AuthorshipSummary{Unknown: 2}}},
	}
	v.latest()
	if len(v.Checks) != 3 || v.Checks[0].Name != "lint" || !slices.ContainsFunc(v.Checks, func(c Check) bool { return c.By.You && c.Result == "failed" && c.Current }) ||
		!slices.ContainsFunc(v.Checks, func(c Check) bool { return c.Name == "unit" && !c.By.You && c.At == 2 }) {
		t.Errorf("checks: %+v", v.Checks)
	}
	if len(v.Decisions) != 2 || !slices.ContainsFunc(v.Decisions, func(d Decision) bool { return d.ID == "2" }) {
		t.Errorf("decisions: %+v", v.Decisions)
	}
	if len(v.Authorship) != 1 || !v.Authorship[0].Current || v.Authorship[0].Unknown != 2 {
		t.Errorf("authorship: %+v", v.Authorship)
	}
}
