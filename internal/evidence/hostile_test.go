package evidence

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/UseTrace-SI/trace-cli/internal/notesig"
)

// signed is a statement of c as a line. Extra is put in front of its fields.
func (c *computer) signed(s Statement, extra string) []byte {
	c.t.Helper()
	s.Version, s.Revision, s.At, s.Audience = Version, c1, 10, ForRepository
	b, err := Encode(s)
	if err != nil {
		c.t.Fatal(err)
	}
	line, err := notesig.SignRecord(append([]byte("{"+extra), b[1:]...), c.key)
	if err != nil {
		c.t.Fatal(err)
	}
	return line
}

// A signer can use one ID for two statements. That may confuse what it said
// itself, but must neither break the log of others nor depend on the order.
func TestOneIDForTwoStatements(t *testing.T) {
	const shared = "aaaaaaaaaaaa"
	finding := func(id string, withheld ...string) Statement {
		return Statement{Kind: Finding, ID: shared, Withheld: withheld, Finding: &FindingVersion{Trail: "t", ID: id, Status: "open", Severity: "high"}}
	}
	check := Statement{Kind: Check, ID: shared, Check: &CheckRun{Name: "unit", Result: "passed"}}
	other := Statement{Kind: Check, ID: "bbbbbbbbbbbb", Check: &CheckRun{Name: "lint", Result: "passed"}}
	withdrawal := Statement{Kind: Withdrawal, ID: shared, Withheld: []string{"a", "b"}, Withdrawal: &WithdrawnIDs{IDs: []string{other.ID}}}
	for name, c := range map[string]struct {
		a, b Statement
		want string
	}{
		"a finding turns into a check":   {finding("f1", "title"), check, "bbbbbbbbbbbb check  check, aaaaaaaaaaaa check  check"},
		"a check turns into a finding":   {check, finding("f1"), ""},
		"another finding":                {finding("f1", "title"), finding("f2"), "bbbbbbbbbbbb check  check, aaaaaaaaaaaa finding t/f2 finding"},
		"a withdrawal is never replaced": {finding("f1"), withdrawal, "aaaaaaaaaaaa withdrawal  withdrawal"},
	} {
		t.Run(name, func(t *testing.T) {
			var logs []string
			for _, swap := range []bool{false, true} {
				me, stranger := newComputer(t, 1), newComputer(t, 2)
				lines := [][]byte{stranger.signed(c.a, ""), stranger.signed(c.b, "")}
				if swap {
					lines[0], lines[1] = lines[1], lines[0]
				}
				me.receive([][]byte{stranger.signed(other, "")})
				for _, line := range lines {
					me.receive([][]byte{line})
				}
				states, err := me.r.Findings(context.Background(), "")
				if err != nil {
					t.Fatal(err)
				}
				for _, s := range states {
					of, err := me.r.Findings(context.Background(), Subject(s.Trail, s.ID))
					if err != nil || len(of) != 1 || of[0].ID != s.ID {
						t.Errorf("asked for %s: %+v, %v", s.ID, of, err)
					}
				}
				logs = append(logs, me.columns())
			}
			if logs[0] != logs[1] {
				t.Errorf("the order matters:\n%s\n%s", logs[0], logs[1])
			}
			if c.want != "" && logs[0] != c.want {
				t.Errorf("log: %s\nwant %s", logs[0], c.want)
			}
		})
	}
}

// columns lists what the log says of its statements, and the kind of the body.
func (c *computer) columns() string {
	c.t.Helper()
	rows, err := c.db.Query("SELECT id||' '||kind||' '||subject||' '||json_extract(body,'$.kind') FROM evidence ORDER BY id DESC")
	if err != nil {
		c.t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var row string
		if err := rows.Scan(&row); err != nil {
			c.t.Fatal(err)
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		c.t.Fatal(err)
	}
	return strings.Join(out, ", ")
}

func TestSecretsOutsideTheKnownText(t *testing.T) {
	me, stranger := newComputer(t, 1), newComputer(t, 2)
	secret := "ghp_" + strings.Repeat("aB3dE6gH9", 4)
	check := Statement{Kind: Check, ID: "aaaaaaaaaaaa", Check: &CheckRun{Name: "unit", Result: "passed"}}
	fine := stranger.signed(check, "")
	authorship := Statement{Kind: Authorship, ID: "aaaaaaaaaaaa", Authorship: &AuthorshipSummary{Base: c2, Lines: 1, AI: 1, Agents: map[string]int{secret: 1}}}
	for name, line := range map[string][]byte{
		"an unknown field":         stranger.signed(check, `"note":"use `+secret+`",`),
		"inside an unknown field":  stranger.signed(check, `"note":{"list":["`+secret+`"]},`),
		"the name of a field":      stranger.signed(check, `"`+secret+`":1,`),
		"a password by its name":   stranger.signed(check, `"password":"correct horse",`),
		"the name of an agent":     stranger.signed(authorship, ""),
		"a field of the signature": bytes.Replace(fine, []byte(`"alg":`), []byte(`"note":"`+secret+`","alg":`), 1),
	} {
		if _, err := Parse(line); err != ErrSecret {
			t.Errorf("%s: %v, want %v", name, err, ErrSecret)
		}
		me.receive([][]byte{line})
	}
	// Readers disagree on which of two equal fields counts, so neither does.
	twice := bytes.Replace(fine, []byte(`"name":`), []byte(`"name":"`+secret+`","name":`), 1)
	if got := me.receive([][]byte{twice}); got.Added != 0 || got.Refused[ErrForged.Error()] != 1 {
		t.Errorf("a repeated field: %+v", got)
	}
	if n := me.count("SELECT COUNT(*) FROM evidence WHERE body LIKE '%ghp_%' OR body LIKE '%horse%'"); n != 0 {
		t.Errorf("%d secrets were stored", n)
	}
	if s, err := Parse(stranger.signed(check, `"later":"harmless",`)); err != nil || !bytes.Contains(s.Line, []byte("harmless")) {
		t.Errorf("a harmless unknown field: %v", err)
	}
}
