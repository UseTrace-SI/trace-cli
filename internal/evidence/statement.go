// Package evidence holds signed statements about a change that a team can
// share without its conversations: what a review found and what became of it,
// how the checks ended, who wrote how many of the lines and what a reviewer
// decided. See docs/evidence.md.
//
// A statement never changes, and a new one says which earlier ones it
// replaces. Two clones that hold the same statements therefore reach the same
// conclusion, in whatever order the statements arrived.
package evidence

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"path"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/UseTrace-SI/trace-cli/internal/gitx"
	"github.com/UseTrace-SI/trace-cli/internal/notesig"
	"github.com/UseTrace-SI/trace-cli/internal/redact"
	"github.com/UseTrace-SI/trace-cli/internal/textutil"
)

// Version is the format of the statements this program writes, and the newest
// one it understands.
const Version = 1

// MaxLine bounds one statement.
const MaxLine = 64 << 10

// Kinds of statements.
const (
	Finding    = "finding"    // one version of a review finding
	Check      = "check"      // how one run of a check ended
	Authorship = "authorship" // who wrote a change, in numbers
	Decision   = "decision"   // what a reviewer decided about a commit
	Rewrite    = "rewrite"    // the commit that Git made out of another one
	Withdrawal = "withdrawal" // statements that their signer takes back
)

// Audiences, from the widest to the narrowest.
const (
	// ForRepository is everybody who may read the repository.
	ForRepository = "repository"
	// ForRecipients is whoever was given the file. Trace does not pass such a
	// statement on.
	ForRecipients = "recipients"
)

// Statement is one line of evidence. It holds no prompt, no message, no code,
// no command and no path outside the repository.
type Statement struct {
	Version int    `json:"trace_evidence"`
	Kind    string `json:"kind"`
	// ID is unique among the statements of its signer.
	ID string `json:"id"`
	// Repository is HOST/OWNER/NAME, or empty when the repository has no
	// remote. Revision is the commit that the statement is about.
	Repository  string `json:"repository,omitempty"`
	Revision    string `json:"revision,omitempty"`
	PullRequest int64  `json:"pull_request,omitempty"`
	At          int64  `json:"at"`
	Audience    string `json:"audience,omitempty"`
	ExpiresAt   int64  `json:"expires_at,omitempty"`
	// Withheld names what the signer left out on purpose.
	Withheld []string `json:"withheld,omitempty"`

	Finding    *FindingVersion    `json:"finding,omitempty"`
	Check      *CheckRun          `json:"check,omitempty"`
	Authorship *AuthorshipSummary `json:"authorship,omitempty"`
	Decision   *ReviewDecision    `json:"decision,omitempty"`
	Rewrite    *CommitRewrite     `json:"rewrite,omitempty"`
	Withdrawal *WithdrawnIDs      `json:"withdrawal,omitempty"`
}

// FindingVersion is a review finding as it stood after one change to it.
type FindingVersion struct {
	Trail    string `json:"trail"`
	ID       string `json:"id"`
	Status   string `json:"status"`
	Severity string `json:"severity"`
	Title    string `json:"title,omitempty"`
	File     string `json:"file,omitempty"`
	Line     int    `json:"line,omitempty"`
	Rule     string `json:"rule,omitempty"`
	Reviewer string `json:"reviewer,omitempty"`
	// ClosedRevision is the commit at which it was closed, and Reason why.
	ClosedRevision string `json:"closed_revision,omitempty"`
	Reason         string `json:"reason,omitempty"`
	// After names the versions that this one replaces: those its author knew.
	After []string `json:"after,omitempty"`
}

// Open reports whether this version asks for work.
func (f FindingVersion) Open() bool { return f.Status == "open" }

// CheckRun is how one run of a check ended on a commit.
type CheckRun struct {
	Name     string `json:"name"`
	Result   string `json:"result"` // passed or failed
	ExitCode int    `json:"exit_code"`
	// InputState says whether the check read exactly the commit's files:
	// clean, dirty, changed, or empty when that was not recorded.
	InputState  string     `json:"input_state,omitempty"`
	DurationMS  int64      `json:"duration_ms"`
	Tests       *TestCount `json:"tests,omitempty"`
	FailedTests []string   `json:"failed_tests,omitempty"`
}

// TestCount counts the single tests of a run.
type TestCount struct {
	Passed  int `json:"passed"`
	Failed  int `json:"failed"`
	Skipped int `json:"skipped"`
}

// AuthorshipSummary counts who wrote the lines a change added.
type AuthorshipSummary struct {
	Base    string `json:"base"`
	Lines   int    `json:"lines"`
	AI      int    `json:"ai"`
	Human   int    `json:"human"`
	Unknown int    `json:"unknown"`
	// Inferred counts the lines whose author is not known exactly.
	Inferred int            `json:"inferred"`
	Agents   map[string]int `json:"agents,omitempty"`
	Turns    []TurnLines    `json:"turns,omitempty"`
}

// TurnLines names a turn that wrote lines of the change. Whether somebody may
// read the turn is decided where it is kept.
type TurnLines struct {
	Turn     string `json:"turn"`
	Agent    string `json:"agent"`
	Lines    int    `json:"lines"`
	Evidence string `json:"evidence"`
}

// ReviewDecision is what a person decided about a commit.
type ReviewDecision struct {
	Verdict string `json:"verdict"` // approved or changes_requested
	Reason  string `json:"reason,omitempty"`
}

// CommitRewrite says that the statement's commit replaced another one.
type CommitRewrite struct {
	Was string `json:"was"`
	How string `json:"how"`
}

// WithdrawnIDs names statements of the same signer.
type WithdrawnIDs struct {
	IDs []string `json:"ids"`
}

var (
	validEvidenceID  = textutil.LazyMatcher(`^[0-9A-Za-z._-]{1,64}$`)
	validStatementID = textutil.LazyMatcher(`^[0-9A-Za-z_-]{8,64}$`)
	statuses         = []string{"open", "addressed", "resolved", "dismissed"}
	severities       = []string{"critical", "high", "medium", "low", "info"}
)

// MaxIDs is how many other statements one can name.
const MaxIDs = 200

// Limits of one statement.
const (
	maxText   = 2000
	maxName   = 300
	maxListed = MaxIDs
)

// Problem says why a line is not a statement that can be used.
type Problem string

func (p Problem) Error() string { return string(p) }

// Problems that more than one line can have.
const (
	ErrDamaged  = Problem("it is damaged")
	ErrUnsigned = Problem("it is not signed")
	ErrForged   = Problem("its signature does not match")
	ErrNewer    = Problem("it needs a newer Trace")
	ErrSecret   = Problem("it holds what looks like a secret")
	ErrInvalid  = Problem("it breaks a rule of the format")
)

// Signed is a statement with the line it came in and whose key signed it.
type Signed struct {
	Statement
	// Line is the signed line in its canonical form, or the bare statement when
	// Key is nil.
	Line []byte
	// Key is nil for a statement that this computer has not signed yet.
	Key ed25519.PublicKey
}

// Signer names the key for the database. A statement made here has none.
func (s Signed) Signer() string {
	if s.Key == nil {
		return ""
	}
	return base64.StdEncoding.EncodeToString(s.Key)
}

// Sign returns the statement as one signed line.
func Sign(s Statement, key ed25519.PrivateKey) (Signed, error) {
	s.Version = Version
	if err := s.validate(); err != nil {
		return Signed{}, err
	}
	b, err := json.Marshal(s)
	if err != nil {
		return Signed{}, err
	}
	line, err := notesig.SignRecord(b, key)
	if err != nil {
		return Signed{}, err
	}
	if len(line) > MaxLine {
		return Signed{}, fmt.Errorf("the statement is larger than %d bytes", MaxLine)
	}
	return Signed{Statement: s, Line: bytes.TrimSpace(line), Key: key.Public().(ed25519.PublicKey)}, nil
}

// Parse reads a signed line from somebody else. It fails with a Problem.
func Parse(line []byte) (Signed, error) {
	line = bytes.TrimSpace(line)
	if len(line) > MaxLine || !utf8.Valid(line) {
		return Signed{}, ErrDamaged
	}
	var head struct {
		Version int `json:"trace_evidence"`
	}
	if err := json.Unmarshal(line, &head); err != nil || head.Version < 1 {
		return Signed{}, ErrDamaged
	}
	if head.Version > Version {
		return Signed{}, ErrNewer
	}
	switch result := notesig.VerifyRecord(line, notesig.Trust{}); result.Status {
	case notesig.Unsigned:
		return Signed{}, ErrUnsigned
	case notesig.Invalid:
		return Signed{}, ErrForged
	default:
		// The signature covers this form. A repeated field would hide its first
		// value from every check, yet be stored with the line.
		record, line, err := canonical(line)
		if err != nil || len(line) > MaxLine {
			return Signed{}, ErrDamaged
		}
		s, err := decode(line)
		if err != nil {
			return Signed{}, err
		}
		if err := s.validate(); err != nil {
			return Signed{}, err
		}
		// Whoever signed it had to mask secrets. Keeping one would put it into
		// this history too, and masking it here would break the signature.
		if (redact.Redactor{}).Text(s.words()) != s.words() || holdsSecret(record) {
			return Signed{}, ErrSecret
		}
		return Signed{Statement: s, Line: line, Key: result.Key}, nil
	}
}

// SignedBy reads the lines that key signed. Those of others cost nothing.
func SignedBy(key ed25519.PublicKey, lines [][]byte) []Signed {
	if key == nil {
		return nil
	}
	name := []byte(base64.StdEncoding.EncodeToString(key))
	var out []Signed
	for _, line := range lines {
		if !bytes.Contains(line, name) {
			continue
		}
		if s, err := Parse(line); err == nil && s.Key.Equal(key) {
			out = append(out, s)
		}
	}
	return out
}

func decode(b []byte) (Statement, error) {
	var s Statement
	dec := json.NewDecoder(bytes.NewReader(b))
	if err := dec.Decode(&s); err != nil {
		return s, ErrDamaged
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return s, ErrDamaged
	}
	return s, nil
}

// words is all free text of the statement.
func (s Statement) words() string {
	var parts []string
	switch {
	case s.Finding != nil:
		parts = []string{s.Finding.Title, s.Finding.Reason, s.Finding.File, s.Finding.Rule, s.Finding.Reviewer}
	case s.Check != nil:
		parts = append([]string{s.Check.Name}, s.Check.FailedTests...)
	case s.Decision != nil:
		parts = []string{s.Decision.Reason}
	}
	return strings.Join(parts, "\n")
}

// canonical reads a line and writes it as SignRecord does.
func canonical(line []byte) (map[string]any, []byte, error) {
	dec := json.NewDecoder(bytes.NewReader(line))
	dec.UseNumber()
	var record map[string]any
	if err := dec.Decode(&record); err != nil {
		return nil, nil, err
	}
	b, err := encode(record)
	return record, b, err
}

// holdsSecret looks through the whole record, because fields that this version
// does not know are stored and passed on like all others. It takes what was
// verified out of the record's signature.
func holdsSecret(record map[string]any) bool {
	if sig, ok := record["signature"].(map[string]any); ok {
		// These were checked, and random characters can look like a secret.
		for _, known := range []string{"alg", "key_id", "public_key", "value"} {
			delete(sig, known)
		}
	}
	before, err := json.Marshal(record)
	if err != nil {
		return true
	}
	after, err := (redact.Redactor{}).JSON(before)
	if err != nil || !bytes.Equal(before, after) {
		return true
	}
	keys := strings.Join(fieldNames(record, nil), "\n")
	return (redact.Redactor{}).Text(keys) != keys
}

// fieldNames lists the names of all fields inside v. Some are free text, such
// as the agents of an authorship summary.
func fieldNames(v any, names []string) []string {
	switch v := v.(type) {
	case []any:
		for _, item := range v {
			names = fieldNames(item, names)
		}
	case map[string]any:
		for _, name := range slices.Sorted(maps.Keys(v)) {
			names = fieldNames(v[name], append(names, name))
		}
	}
	return names
}

// validate checks the rules that every reader relies on.
func (s Statement) validate() error {
	bodies := 0
	for _, present := range []bool{s.Finding != nil, s.Check != nil, s.Authorship != nil, s.Decision != nil, s.Rewrite != nil, s.Withdrawal != nil} {
		if present {
			bodies++
		}
	}
	if bodies != 1 || !validStatementID(s.ID) || s.At <= 0 || s.ExpiresAt < 0 || s.PullRequest < 0 ||
		!plain(s.Repository, maxName) || !names(s.Withheld) || s.Audience != ForRepository && s.Audience != ForRecipients ||
		s.Revision != "" && !gitx.ValidSHA(s.Revision) {
		return ErrInvalid
	}
	ok := false
	switch {
	case s.Kind == Finding && s.Finding != nil:
		f := s.Finding
		ok = validEvidenceID(f.Trail) && validEvidenceID(f.ID) && slices.Contains(statuses, f.Status) &&
			slices.Contains(severities, f.Severity) && text(f.Title) && text(f.Reason) && plain(f.Rule, maxName) && plain(f.Reviewer, maxName) &&
			f.Line >= 0 && (f.File == "" || insidePath(f.File)) && (f.ClosedRevision == "" || gitx.ValidSHA(f.ClosedRevision)) && ids(f.After)
	case s.Kind == Check && s.Check != nil:
		c := s.Check
		ok = c.Name != "" && plain(c.Name, maxName) && (c.Result == "passed" || c.Result == "failed") && s.Revision != "" &&
			slices.Contains([]string{"", "clean", "dirty", "changed"}, c.InputState) && names(c.FailedTests) && c.DurationMS >= 0
	case s.Kind == Authorship && s.Authorship != nil:
		a := s.Authorship
		ok = gitx.ValidSHA(a.Base) && s.Revision != "" && min(a.AI, a.Human, a.Unknown, a.Inferred) >= 0 &&
			a.AI+a.Human+a.Unknown == a.Lines && len(a.Agents) <= maxListed && len(a.Turns) <= maxListed
		for name := range a.Agents {
			ok = ok && plain(name, maxName)
		}
		for _, t := range a.Turns {
			ok = ok && plain(t.Turn, maxName) && plain(t.Agent, maxName) && plain(t.Evidence, maxName)
		}
	case s.Kind == Decision && s.Decision != nil:
		ok = s.Revision != "" && (s.Decision.Verdict == "approved" || s.Decision.Verdict == "changes_requested") && text(s.Decision.Reason)
	case s.Kind == Rewrite && s.Rewrite != nil:
		ok = s.Revision != "" && gitx.ValidSHA(s.Rewrite.Was) && s.Rewrite.Was != s.Revision && plain(s.Rewrite.How, maxName)
	case s.Kind == Withdrawal && s.Withdrawal != nil:
		// If it ended, what it takes back could return.
		ok = len(s.Withdrawal.IDs) > 0 && ids(s.Withdrawal.IDs) && s.ExpiresAt == 0
	}
	if !ok {
		return ErrInvalid
	}
	return nil
}

// plain reports whether s is a short text of one line.
func plain(s string, limit int) bool {
	return len(s) <= limit && utf8.ValidString(s) && !strings.ContainsFunc(s, unicode.IsControl)
}

// text reports whether s is free text of a bearable size.
func text(s string) bool {
	return len(s) <= maxText && utf8.ValidString(s) && !strings.ContainsFunc(s, func(r rune) bool { return unicode.IsControl(r) && r != '\n' && r != '\t' })
}

func names(list []string) bool {
	return len(list) <= maxListed && !slices.ContainsFunc(list, func(s string) bool { return s == "" || !plain(s, maxName) })
}

func ids(list []string) bool {
	return len(list) <= maxListed && !slices.ContainsFunc(list, func(s string) bool { return !validStatementID(s) })
}

// insidePath reports whether name is a file inside the repository.
func insidePath(name string) bool {
	return plain(name, 4096) && !path.IsAbs(name) && !strings.Contains(name, `\`) && path.Clean(name) == name &&
		name != ".." && !strings.HasPrefix(name, "../") && name != "."
}

// ContentID names a statement after what it says, so that saying it again
// gives the same ID.
func ContentID(parts ...any) (string, error) {
	b, err := json.Marshal(parts)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:16]), nil
}

// Fuller reports whether a says more than b, which has the same signer and
// ID: it withholds less, may be shown to more people, or lasts longer. Any
// two computers choose the same one.
func Fuller(a, b Signed) bool {
	// What was taken back must not return under the ID of its withdrawal.
	if (a.Withdrawal != nil) != (b.Withdrawal != nil) {
		return a.Withdrawal != nil
	}
	if len(a.Withheld) != len(b.Withheld) {
		return len(a.Withheld) < len(b.Withheld)
	}
	if a.Audience != b.Audience {
		return a.Audience == ForRepository
	}
	if a.ExpiresAt != b.ExpiresAt {
		return a.ExpiresAt == 0 || b.ExpiresAt != 0 && a.ExpiresAt > b.ExpiresAt
	}
	return bytes.Compare(a.Line, b.Line) < 0
}

// Encode writes a statement as one line, with characters such as < as they are.
func Encode(s Statement) ([]byte, error) { return encode(s) }

func encode(v any) ([]byte, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSpace(b.Bytes()), nil
}
