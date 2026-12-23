package evidence

import (
	"context"
	"crypto/ed25519"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/UseTrace-SI/trace-cli/internal/id"
	"github.com/UseTrace-SI/trace-cli/internal/notesig"
	"github.com/UseTrace-SI/trace-cli/internal/store"
)

// The log is the evidence table. Database triggers add a version whenever a
// row of trail_findings changes, so no command can change a finding without
// leaving one. Statements of others are kept as they came. Personal sync does
// not upload the table.

// Querier reads the log.
type Querier interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

// Execer also writes it.
type Execer interface {
	Querier
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

// Entry is a statement as this computer holds it.
type Entry struct {
	Signed
	// Own is set for a statement of this computer, signed or not yet.
	Own bool
	// Trusted is set when the key is in the repository's list.
	Trusted bool
	// Source says how the statement came: "" for one made here.
	Source     string
	ReceivedAt int64
}

// Reliable reports whether the statement's word counts here.
func (e Entry) Reliable() bool { return e.Own || e.Trusted }

// KeyID names the key, or is empty for a statement of this computer.
func (e Entry) KeyID() string {
	if e.Key == nil {
		return ""
	}
	return notesig.KeyID(e.Key)
}

// Reader reads the log and judges its statements by the keys it is given.
type Reader struct {
	DB    Querier
	Trust notesig.Trust
	// Key is this computer's key, when it has one.
	Key ed25519.PublicKey
	Now time.Time
}

// NewReader reads db with this computer's key and trust.
func NewReader(db Querier, trust notesig.Trust) Reader {
	r := Reader{DB: db, Trust: trust, Now: time.Now()}
	if key, ok, err := notesig.LoadKey(); err == nil && ok {
		r.Key = key.Public().(ed25519.PublicKey)
	}
	return r
}

// Subject is the key under which the versions of a finding are kept.
func Subject(trail, finding string) string { return trail + "/" + finding }

// List returns the statements of a kind, or all with kind "", oldest first.
// Subject limits them to one finding. Those past their end are left out.
func (r Reader) List(ctx context.Context, kind, subject string) ([]Entry, error) {
	where, args := "(expires_at=0 OR expires_at>?)", []any{r.Now.UnixMilli()}
	if subject != "" {
		where, args = where+" AND subject=?", append(args, subject)
	}
	if kind != "" {
		where, args = where+" AND kind=?", append(args, kind)
	}
	return r.query(ctx, where, args...)
}

func (r Reader) query(ctx context.Context, where string, args ...any) ([]Entry, error) {
	rows, err := r.DB.QueryContext(ctx, "SELECT signer,id,after,at,body,source,received_at FROM evidence WHERE "+where+" ORDER BY at,id,signer", args...)
	if err != nil {
		return nil, fmt.Errorf("reading shared evidence: %w", err)
	}
	defer rows.Close()
	var out []Entry
	for rows.Next() {
		var signer, id, after, body string
		var at int64
		var e Entry
		if err := rows.Scan(&signer, &id, &after, &at, &body, &e.Source, &e.ReceivedAt); err != nil {
			return nil, fmt.Errorf("reading shared evidence: %w", err)
		}
		if e.Statement, err = decode([]byte(body)); err != nil {
			return nil, fmt.Errorf("reading shared evidence: a stored statement is damaged")
		}
		e.Line = []byte(body)
		if signer == "" {
			// The database wrote this version of a finding and knows its ID, its
			// time and what it replaces only as columns.
			e.ID, e.At = id, at
			if e.Finding != nil {
				e.Finding.After = strings.Fields(after)
			}
		} else {
			if e.Key, err = base64.StdEncoding.DecodeString(signer); err != nil || len(e.Key) != ed25519.PublicKeySize {
				return nil, fmt.Errorf("reading shared evidence: a stored key is damaged")
			}
		}
		e.Own = e.Key == nil || r.Key != nil && r.Key.Equal(e.Key)
		e.Trusted = e.Key != nil && r.Trust.Has(e.Key)
		out = append(out, e)
	}
	return out, rows.Err()
}

// Findings folds the versions of every finding, or of one with subject.
func (r Reader) Findings(ctx context.Context, subject string) ([]State, error) {
	entries, err := r.List(ctx, Finding, subject)
	if err != nil {
		return nil, err
	}
	return foldAll(entries), nil
}

// About folds the findings that name one of the commits, as the one that was
// reviewed or the one that closed it, or one of the files. The file "" stands
// for findings that name none.
func (r Reader) About(ctx context.Context, commits, files []string) ([]State, error) {
	c, err := json.Marshal(append([]string{}, commits...))
	if err != nil {
		return nil, err
	}
	f, err := json.Marshal(append([]string{}, files...))
	if err != nil {
		return nil, err
	}
	// Left alone, SQLite reads every finding instead of using these indexes.
	entries, err := r.query(ctx, `(expires_at=0 OR expires_at>?1) AND subject IN (
		SELECT subject FROM evidence INDEXED BY evidence_kind WHERE kind='finding' AND revision IN (SELECT value FROM json_each(?2))
		UNION SELECT subject FROM evidence INDEXED BY evidence_closed WHERE kind='finding' AND `+store.EvidenceClosed+` IN (SELECT value FROM json_each(?2))
		UNION SELECT subject FROM evidence INDEXED BY evidence_file WHERE kind='finding' AND `+store.EvidenceFile+` IN (SELECT value FROM json_each(?3)))`,
		r.Now.UnixMilli(), string(c), string(f))
	if err != nil {
		return nil, err
	}
	return foldAll(entries), nil
}

func foldAll(entries []Entry) []State {
	bySubject := map[string][]Entry{}
	var order []string
	for _, e := range entries {
		s := Subject(e.Finding.Trail, e.Finding.ID)
		if bySubject[s] == nil {
			order = append(order, s)
		}
		bySubject[s] = append(bySubject[s], e)
	}
	states := make([]State, len(order))
	for i, s := range order {
		states[i] = Fold(bySubject[s])
	}
	return states
}

// Received is what became of statements that arrived.
type Received struct {
	// Added are new. Known were here already.
	Added int `json:"added"`
	Known int `json:"known"`
	// Own counts those of Added that this computer signed itself.
	Own int `json:"own,omitempty"`
	// Refused counts lines by the reason they were left out.
	Refused map[string]int `json:"refused,omitempty"`
	// Withdrawn counts statements that their signer took back.
	Withdrawn int `json:"withdrawn,omitempty"`
	// Changed lists findings that now stand differently.
	Changed []Change `json:"changed_findings,omitempty"`
}

// Change is a finding that others opened or closed.
type Change struct {
	Trail   string `json:"trail"`
	Finding string `json:"finding"`
	Before  string `json:"before,omitempty"` // empty when it is new here
	After   string `json:"after"`
}

func (r *Received) refuse(reason string) {
	if r.Refused == nil {
		r.Refused = map[string]int{}
	}
	r.Refused[reason]++
}

// Reasons that depend on where a statement arrives.
const (
	refusedExpired   = "it has expired"
	refusedElsewhere = "it names neither this repository nor one of its commits"
	refusedWithdrawn = "its signer took it back"
)

// Rules decides which statements may be kept here.
type Rules struct {
	// ID changes with the rules.
	ID string
	// Again asks to judge every finding again, and not only those that
	// something arrived for, because the rules or the trusted keys changed.
	Again bool
	// Belongs reports whether a statement is about this repository.
	Belongs func(Statement) bool
	// Withhold gives the reason why a statement may not be shared, or "". It
	// is asked on both ends, so a rule holds even for a teammate's old copy of
	// the program.
	Withhold func(Statement) string
}

// Receive adds lines from source to the log. Receiving the same lines again
// changes nothing, and neither does their order.
func Receive(ctx context.Context, tx Execer, r Reader, source string, lines [][]byte, rules Rules) (Received, error) {
	r.DB = tx
	in := intake{ctx: ctx, tx: tx, r: r, source: source, before: map[string]State{}, all: rules.Again}
	if err := in.start(); err != nil {
		return in.report, err
	}
	for _, line := range lines {
		if err := in.line(line, rules); err != nil {
			return in.report, err
		}
	}
	return in.report, in.settle()
}

// intake takes in statements. It looks only at the findings that they are
// about, so a long log does not make a short message slow.
type intake struct {
	ctx    context.Context
	tx     Execer
	r      Reader
	source string
	report Received
	// before says how findings stood: all of them, or those that something
	// happened to. The state is empty for a finding that is new here.
	before map[string]State
	all    bool
	// gone are the statements that were taken back, see key.
	gone map[string]bool
}

// key names a statement. What this computer says has the same name before and
// after it was signed.
func (in *intake) key(signer ed25519.PublicKey, id string) string {
	if signer == nil || in.r.Key != nil && in.r.Key.Equal(signer) {
		return " " + id
	}
	return string(signer) + " " + id
}

func (in *intake) start() error {
	if in.all {
		states, err := in.earlier().Findings(in.ctx, "")
		if err != nil {
			return err
		}
		for _, s := range states {
			in.before[Subject(s.Trail, s.ID)] = s
		}
	}
	withdrawals, err := in.r.List(in.ctx, Withdrawal, "")
	if err != nil {
		return err
	}
	in.gone = map[string]bool{}
	for _, w := range withdrawals {
		for _, id := range w.Withdrawal.IDs {
			in.gone[in.key(w.Key, id)] = true
		}
	}
	// What has expired goes, and a finding may stand differently without it.
	const expired = "signer<>'' AND expires_at>0 AND expires_at<=?"
	rows, err := in.tx.QueryContext(in.ctx, "SELECT DISTINCT subject FROM evidence WHERE "+expired, in.r.Now.UnixMilli())
	if err != nil {
		return fmt.Errorf("reading expired evidence: %w", err)
	}
	var subjects []string
	for rows.Next() {
		var subject string
		if err := rows.Scan(&subject); err != nil {
			return errors.Join(err, rows.Close())
		}
		subjects = append(subjects, subject)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return fmt.Errorf("reading expired evidence: %w", err)
	}
	for _, subject := range subjects {
		if err := in.remember(subject); err != nil {
			return err
		}
	}
	if _, err := in.tx.ExecContext(in.ctx, "DELETE FROM evidence WHERE "+expired, in.r.Now.UnixMilli()); err != nil {
		return fmt.Errorf("removing expired evidence: %w", err)
	}
	return nil
}

// earlier reads what the log says when nothing has expired.
func (in *intake) earlier() Reader {
	r := in.r
	r.Now = time.UnixMilli(0)
	return r
}

// remember notes how a finding stands before something happens to it.
func (in *intake) remember(subject string) error {
	if _, known := in.before[subject]; known || subject == "" || in.all {
		return nil
	}
	states, err := in.earlier().Findings(in.ctx, subject)
	if err != nil {
		return err
	}
	in.before[subject] = State{}
	if len(states) > 0 {
		in.before[subject] = states[0]
	}
	return nil
}

func (in *intake) line(line []byte, rules Rules) error {
	s, err := Parse(line)
	var problem Problem
	switch {
	case errors.As(err, &problem):
		in.report.refuse(problem.Error())
		return nil
	case err != nil:
		return err
	case s.ExpiresAt > 0 && s.ExpiresAt <= in.r.Now.UnixMilli():
		in.report.refuse(refusedExpired)
		return nil
	case rules.Belongs != nil && !rules.Belongs(s.Statement):
		in.report.refuse(refusedElsewhere)
		return nil
	}
	if rules.Withhold != nil {
		if reason := rules.Withhold(s.Statement); reason != "" {
			in.report.refuse(reason)
			return nil
		}
	}
	return in.keep(s)
}

// keep stores one signed statement.
func (in *intake) keep(s Signed) error {
	subject, after := columns(s)
	signer, unsigned := s.Signer(), s.Signer()
	own := in.r.Key != nil && in.r.Key.Equal(s.Key)
	if own {
		unsigned = ""
	}
	var stored, was string
	err := in.tx.QueryRowContext(in.ctx, "SELECT body,subject FROM evidence WHERE id=? AND signer IN (?,?) ORDER BY signer LIMIT 1", s.ID, signer, unsigned).Scan(&stored, &was)
	switch {
	case err == nil:
		in.report.Known++
		old, err := decode([]byte(stored))
		if err != nil {
			return err
		}
		// This computer's own version needs no copy.
		if own || !Fuller(s, Signed{Statement: old, Line: []byte(stored)}) {
			return nil
		}
		// A signer can give one ID to two different statements. The columns
		// follow the body, or the log would name a finding that is none.
		for _, about := range []string{was, subject} {
			if err := in.remember(about); err != nil {
				return err
			}
		}
		if _, err := in.tx.ExecContext(in.ctx, "UPDATE evidence SET kind=?,revision=?,subject=?,after=?,at=?,expires_at=?,body=? WHERE signer=? AND id=?",
			s.Kind, s.Revision, subject, after, s.At, s.ExpiresAt, string(s.Line), signer, s.ID); err != nil {
			return fmt.Errorf("storing evidence: %w", err)
		}
		if s.Withdrawal != nil {
			return in.takeBack(s)
		}
		return nil
	case !errors.Is(err, sql.ErrNoRows):
		return fmt.Errorf("reading shared evidence: %w", err)
	}
	if in.gone[in.key(s.Key, s.ID)] {
		in.report.refuse(refusedWithdrawn)
		return nil
	}
	if err := in.remember(subject); err != nil {
		return err
	}
	if err := insert(in.ctx, in.tx, s, in.source, in.r.Now.UnixMilli()); err != nil {
		return err
	}
	in.report.Added++
	if own {
		in.report.Own++
	}
	if s.Withdrawal != nil {
		return in.takeBack(s)
	}
	return nil
}

// takeBack removes the statements that their signer takes back. What this
// computer said itself stays in its history, unsigned.
func (in *intake) takeBack(s Signed) error {
	for _, id := range s.Withdrawal.IDs {
		in.gone[in.key(s.Key, id)] = true
		var subject string
		err := in.tx.QueryRowContext(in.ctx, "SELECT subject FROM evidence WHERE signer=? AND id=? AND kind<>'withdrawal'", s.Signer(), id).Scan(&subject)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return fmt.Errorf("applying a withdrawal: %w", err)
		}
		if err := in.remember(subject); err != nil {
			return err
		}
		if _, err := in.tx.ExecContext(in.ctx, "DELETE FROM evidence WHERE signer=? AND id=?", s.Signer(), id); err != nil {
			return fmt.Errorf("applying a withdrawal: %w", err)
		}
		in.report.Withdrawn++
	}
	return nil
}

// settle brings the findings of this computer's trails in line with what
// others said about them, and lists what changed.
func (in *intake) settle() error {
	states, err := in.after()
	if err != nil || len(states) == 0 {
		return err
	}
	rows, err := in.trailRows()
	if err != nil {
		return err
	}
	for _, s := range states {
		if len(s.Claims) == len(s.History) {
			continue // only claims that do not count
		}
		subject := Subject(s.Trail, s.ID)
		if status, here := rows[subject]; here && (status == "open") != s.Open {
			if err := follow(in.ctx, in.tx, s); err != nil {
				return fmt.Errorf("updating a finding: %w", err)
			}
		}
		change := Change{Trail: s.Trail, Finding: s.ID, After: s.Shown.Finding.Status}
		if was := in.before[subject]; was.Shown.Finding != nil {
			change.Before = was.Shown.Finding.Status
		}
		if change.Before == "" || (change.Before == "open") != s.Open {
			in.report.Changed = append(in.report.Changed, change)
		}
	}
	return nil
}

// after says how the findings stand now that something happened to.
func (in *intake) after() ([]State, error) {
	// Asking for each of very many takes longer than reading everything.
	if in.all || len(in.before) > 1000 {
		states, err := in.r.Findings(in.ctx, "")
		return slices.DeleteFunc(states, func(s State) bool {
			_, touched := in.before[Subject(s.Trail, s.ID)]
			return !in.all && !touched
		}), err
	}
	var out []State
	for _, subject := range slices.Sorted(maps.Keys(in.before)) {
		states, err := in.r.Findings(in.ctx, subject)
		if err != nil {
			return nil, err
		}
		out = append(out, states...)
	}
	return out, nil
}

// trailRows gives the status of the findings in this computer's trails.
func (in *intake) trailRows() (map[string]string, error) {
	rows, err := in.tx.QueryContext(in.ctx, "SELECT trail_id,finding_id,status FROM trail_findings")
	if err != nil {
		return nil, fmt.Errorf("reading findings: %w", err)
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var trail, finding, status string
		if err := rows.Scan(&trail, &finding, &status); err != nil {
			return nil, fmt.Errorf("reading findings: %w", err)
		}
		out[Subject(trail, finding)] = status
	}
	return out, rows.Err()
}

// columns gives what the table keeps of a finding besides its body.
func columns(s Signed) (subject, after string) {
	if s.Finding == nil {
		return "", ""
	}
	return Subject(s.Finding.Trail, s.Finding.ID), strings.Join(s.Finding.After, " ")
}

func insert(ctx context.Context, tx Execer, s Signed, source string, now int64) error {
	subject, after := columns(s)
	_, err := tx.ExecContext(ctx, `INSERT INTO evidence(signer,id,kind,revision,subject,after,at,expires_at,body,source,received_at) VALUES(?,?,?,?,?,?,?,?,?,?,?)`,
		s.Signer(), s.ID, s.Kind, s.Revision, subject, after, s.At, s.ExpiresAt, string(s.Line), source, now)
	if err != nil {
		return fmt.Errorf("storing evidence: %w", err)
	}
	return nil
}

// follow makes the row of a finding say what the log says. That is no
// statement of this computer, so a version that the database adds for it goes
// away again.
func follow(ctx context.Context, tx Execer, s State) error {
	var last int64
	if err := tx.QueryRowContext(ctx, "SELECT COALESCE(MAX(rowid),0) FROM evidence").Scan(&last); err != nil {
		return err
	}
	f := s.Shown.Finding
	if _, err := tx.ExecContext(ctx, `UPDATE trail_findings SET status=?1, severity=?2, summary=CASE WHEN ?3='' THEN summary ELSE ?3 END,
		file=?4, line=?5, review_head=?6, reason=?8,
		closed_head=CASE ?1 WHEN 'addressed' THEN closed_head ELSE ?7 END,
		addressed_head=CASE ?1 WHEN 'addressed' THEN ?7 WHEN 'open' THEN '' ELSE addressed_head END,
		addressed_at=CASE ?1 WHEN 'addressed' THEN ?9 WHEN 'open' THEN 0 ELSE addressed_at END
		WHERE trail_id=?10 AND finding_id=?11`,
		f.Status, f.Severity, f.Title, f.File, f.Line, s.Shown.Revision, f.ClosedRevision, f.Reason, s.Shown.At, s.Trail, s.ID); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, "DELETE FROM evidence WHERE signer='' AND subject=? AND rowid>?", Subject(s.Trail, s.ID), last)
	return err
}

// Add stores a statement that this computer makes itself, unsigned until it
// is shared.
func Add(ctx context.Context, tx Execer, s Statement, now time.Time) (Statement, error) {
	var err error
	if s.ID == "" {
		if s.ID, err = id.New(); err != nil {
			return s, err
		}
	}
	s.Version, s.At = Version, now.UnixMilli()
	b, err := Encode(s)
	if err != nil {
		return s, err
	}
	return s, insert(ctx, tx, Signed{Statement: s, Line: b}, "", now.UnixMilli())
}
