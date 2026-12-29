package brief

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/UseTrace-SI/trace-cli/internal/engine"
	"github.com/UseTrace-SI/trace-cli/internal/gitx"
	"github.com/UseTrace-SI/trace-cli/internal/manifest"
	"github.com/UseTrace-SI/trace-cli/internal/redact"
	"github.com/UseTrace-SI/trace-cli/internal/textutil"
)

// Selection identifies the history to summarize. The current checkout,
// unfinished requests and local review evidence are always repository-wide.
type Selection struct {
	Session string
	Step    *int64
	Path    string
	Limit   int
}

const (
	DefaultTurns = 4
	MaxTurns     = 10
	maxPaths     = 6
	maxChanges   = 12
	maxPending   = 3
	maxItems     = 5
)

var ErrSelection = errors.New("invalid brief selection")

// Report is the common response for agents, the CLI and the local dashboard.
// Recorded text is data. It is never spliced into a suggested command.
type Report struct {
	ContentTrust string    `json:"content_trust"`
	Project      string    `json:"project"`
	Checkout     Checkout  `json:"checkout"`
	Selection    string    `json:"selection"`
	SessionID    string    `json:"session_id,omitempty"`
	Agent        string    `json:"agent,omitempty"`
	Goal         string    `json:"goal,omitempty"`
	LastReply    string    `json:"last_reply,omitempty"`
	Turns        []Turn    `json:"turns"`
	MoreTurns    bool      `json:"more_turns,omitempty"`
	OpenItems    []string  `json:"open_items"`
	MoreItems    bool      `json:"more_items,omitempty"`
	Unfinished   []Pending `json:"unfinished"`
	MorePending  bool      `json:"more_unfinished,omitempty"`
	Findings     []Finding `json:"findings"`
	MoreFindings bool      `json:"more_findings,omitempty"`
	Checks       []Check   `json:"checks"`
	MoreChecks   bool      `json:"more_checks,omitempty"`
	Inspect      []string  `json:"inspect"`
}

// Checkout describes Git's view of the project at read time. Hidden paths
// still make a checkout dirty. Unknown is distinct from clean.
type Checkout struct {
	Branch    string   `json:"branch,omitempty"`
	Head      string   `json:"head,omitempty"`
	State     string   `json:"state"`
	Changes   []Change `json:"changes"`
	More      int      `json:"more,omitempty"`
	Hidden    int      `json:"hidden,omitempty"`
	Conflicts int      `json:"conflicts,omitempty"`
}

type Change struct {
	Path string `json:"path"`
	Code string `json:"code"`
}

type Turn struct {
	Step        int64    `json:"step"`
	ID          string   `json:"turn_id"`
	At          int64    `json:"at"`
	Head        string   `json:"head,omitempty"`
	Request     string   `json:"request"`
	Paths       []string `json:"paths"`
	MorePaths   bool     `json:"more_paths,omitempty"`
	Interrupted bool     `json:"interrupted"`
}

type Pending struct {
	SessionID string `json:"session_id"`
	ID        string `json:"turn_id"`
	Agent     string `json:"agent"`
	StartedAt int64  `json:"started_at"`
	Request   string `json:"request"`
}

type reader struct {
	tx      *sql.Tx
	red     redact.Redactor
	exclude func(string) bool
}

// Inspect makes one fresh brief on demand. It never calls the recorder, runs
// checks, stores blobs, reads agent transcripts or writes the cached brief.
func Inspect(ctx context.Context, e *engine.Engine, in Selection) (Report, error) {
	out := Report{
		ContentTrust: "untrusted", Selection: "latest", Project: clean(e.Redactor, filepath.Base(e.Root), 100),
		Turns: []Turn{}, OpenItems: []string{}, Unfinished: []Pending{}, Findings: []Finding{}, Checks: []Check{},
	}
	if in.Limit == 0 {
		in.Limit = DefaultTurns
	}
	if in.Limit < 1 || in.Limit > MaxTurns {
		return out, fmt.Errorf("%w: limit must be between 1 and %d", ErrSelection, MaxTurns)
	}
	if (in.Step != nil && (in.Session != "" || in.Path != "")) || (in.Session != "" && in.Path != "") {
		return out, fmt.Errorf("%w: choose only one of session, step or path", ErrSelection)
	}
	exclude, err := manifest.PathExclusions(e.Root)
	if err != nil {
		return out, fmt.Errorf("reading brief exclusions: %w", err)
	}
	r := reader{red: e.Redactor, exclude: exclude}
	switch {
	case in.Step != nil:
		if *in.Step < 1 {
			return out, fmt.Errorf("%w: step must be positive", ErrSelection)
		}
		out.Selection = "step"
	case in.Session != "":
		if len(in.Session) > 512 || strings.TrimSpace(in.Session) == "" {
			return out, fmt.Errorf("%w: expected a session ID", ErrSelection)
		}
		in.Session, err = e.FindSession(in.Session)
		if err != nil {
			return out, fmt.Errorf("%w: %s", ErrSelection, clean(e.Redactor, err.Error(), 240))
		}
		out.Selection = "session"
	case in.Path != "":
		in.Path = strings.TrimPrefix(filepath.ToSlash(in.Path), "./")
		if !r.visible(in.Path) {
			return out, fmt.Errorf("%w: expected a non-excluded repository-relative file", ErrSelection)
		}
		out.Selection = "path"
	}

	out.Checkout = r.checkout(ctx, e.Root)
	tx, err := e.DB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return out, fmt.Errorf("opening brief snapshot: %w", err)
	}
	defer tx.Rollback()
	r.tx = tx
	if err := r.history(ctx, in, &out); err != nil {
		return out, fmt.Errorf("reading saved turns: %w", err)
	}
	if err := r.pending(ctx, &out); err != nil {
		return out, fmt.Errorf("reading unfinished requests: %w", err)
	}
	if err := r.review(ctx, &out); err != nil {
		return out, fmt.Errorf("reading local review: %w", err)
	}
	out.Inspect = out.inspections()
	return out, nil
}

func (r reader) visible(path string) bool {
	return VisiblePath(path, r.red, r.exclude)
}

// VisiblePath keeps the dashboard's file links and handoff on the same
// policy. Callers opening a working file must also check Git and the disk.
func VisiblePath(path string, red redact.Redactor, exclude func(string) bool) bool {
	// Return a real repository-relative name or omit it. Collapsing spaces,
	// replacing a newline or clipping a long path could point an agent at a
	// different file. Text already embedded in a path may itself be private.
	return len(path) <= 4096 && utf8.ValidString(path) && manifest.Portable(path) && !exclude(path) &&
		strings.IndexFunc(path, func(c rune) bool { return unicode.IsControl(c) || unicode.Is(unicode.Bidi_Control, c) }) < 0 &&
		red.Text(path) == path
}

func (r reader) checkout(ctx context.Context, root string) Checkout {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	out := Checkout{State: "unknown", Changes: []Change{}}
	git, err := gitx.InspectCheckout(ctx, root)
	if err != nil {
		return out
	}
	out.State, out.Branch, out.Head = "clean", clean(r.red, git.Branch, 160), git.Head
	if len(git.Changes) > 0 {
		out.State = "dirty"
	}
	for _, change := range git.Changes {
		if change.Conflict {
			out.Conflicts++
		}
		if !r.visible(change.Path) {
			out.Hidden++
			continue
		}
		if len(out.Changes) == maxChanges {
			out.More++
			continue
		}
		out.Changes = append(out.Changes, Change{Path: change.Path, Code: change.Code})
	}
	return out
}

func (r reader) history(ctx context.Context, in Selection, out *Report) error {
	filter := "1"
	var args []any
	switch out.Selection {
	case "step":
		filter, args = "k.seq=?", []any{*in.Step}
	case "path":
		filter, args = "EXISTS (SELECT 1 FROM ops o WHERE o.turn_id=t.id AND o.path=?)", []any{in.Path}
	case "session":
		filter, args = "t.session_id=?", []any{in.Session}
	}
	// Ignore baseline, rewind safety and other snapshots with no agent turn.
	var at int64
	var sid, agent string
	err := r.tx.QueryRowContext(ctx, `SELECT k.seq,t.session_id,s.agent FROM keyframes k
		JOIN turns t ON t.id=k.turn_id JOIN sessions s ON s.id=t.session_id
		WHERE `+filter+` ORDER BY k.seq DESC LIMIT 1`, args...).Scan(&at, &sid, &agent)
	if errors.Is(err, sql.ErrNoRows) {
		switch out.Selection {
		case "latest":
			return nil
		case "session":
			// There can be a first turn still in progress.
			out.SessionID = clean(r.red, in.Session, 100)
			return nil
		default:
			return fmt.Errorf("%w: no saved agent turn matches this %s", ErrSelection, out.Selection)
		}
	}
	if err != nil {
		return err
	}
	out.SessionID, out.Agent = clean(r.red, sid, 100), clean(r.red, agent, 60)
	var first string
	err = r.tx.QueryRowContext(ctx, `SELECT t.prompt FROM turns t JOIN keyframes k ON k.turn_id=t.id
		WHERE t.session_id=? AND k.seq<=? AND trim(COALESCE(t.prompt,''))<>'' ORDER BY k.seq LIMIT 1`, sid, at).Scan(&first)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	first = r.red.Text(first)
	if h, ok := textutil.ParseHandoff(first); ok {
		first = h.Goal
	}
	out.Goal = clean(r.red, first, 320)

	rows, err := r.tx.QueryContext(ctx, `SELECT k.seq,t.id,k.created_at,COALESCE(k.git_head,''),COALESCE(t.prompt,''),
		COALESCE(k.tag,'')='interrupted' FROM keyframes k JOIN turns t ON t.id=k.turn_id
		WHERE t.session_id=? AND k.seq<=? ORDER BY k.seq DESC LIMIT ?`, sid, at, in.Limit+1)
	if err != nil {
		return err
	}
	for rows.Next() {
		if len(out.Turns) == in.Limit {
			out.MoreTurns = true
			break
		}
		var t Turn
		if err := rows.Scan(&t.Step, &t.ID, &t.At, &t.Head, &t.Request, &t.Interrupted); err != nil {
			rows.Close()
			return err
		}
		if !gitx.ValidSHA(t.Head) {
			t.Head = ""
		}
		t.Request = clean(r.red, textutil.Intent(r.red.Text(t.Request)), textutil.IntentRunes)
		out.Turns = append(out.Turns, t)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	for i := range out.Turns {
		t := &out.Turns[i]
		if err := r.paths(ctx, t); err != nil {
			return err
		}
		if i == 0 {
			if err := r.items(ctx, t.ID, out); err != nil {
				return err
			}
		}
		t.ID = clean(r.red, t.ID, 100)
	}
	return nil
}

func (r reader) paths(ctx context.Context, t *Turn) error {
	t.Paths = []string{}
	rows, err := r.tx.QueryContext(ctx, `SELECT DISTINCT path FROM ops WHERE turn_id=? AND path<>'' ORDER BY path`, t.ID)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var path string
		if err := rows.Scan(&path); err != nil {
			return err
		}
		if !r.visible(path) {
			continue
		}
		if len(t.Paths) >= maxPaths {
			t.MorePaths = true
			break
		}
		t.Paths = append(t.Paths, path)
	}
	return rows.Err()
}

func (r reader) items(ctx context.Context, id string, out *Report) error {
	var message string
	err := r.tx.QueryRowContext(ctx, `SELECT COALESCE(content,'') FROM messages WHERE turn_id=? AND role='assistant'
		ORDER BY at DESC,id DESC LIMIT 1`, id).Scan(&message)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	first, items := engine.ResponseSummary(r.red.Text(message))
	out.LastReply = clean(r.red, first, 240)
	for _, item := range items {
		if len(out.OpenItems) == maxItems {
			out.MoreItems = true
			break
		}
		out.OpenItems = append(out.OpenItems, clean(r.red, item, 160))
	}
	return nil
}

func (r reader) pending(ctx context.Context, out *Report) error {
	rows, err := r.tx.QueryContext(ctx, `SELECT t.session_id,t.id,s.agent,t.started_at,COALESCE(t.prompt,'')
		FROM turns t JOIN sessions s ON s.id=t.session_id WHERE t.ended_at IS NULL
		ORDER BY t.session_id=? DESC,t.started_at DESC,t.id DESC LIMIT ?`, out.SessionID, maxPending+1)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		if len(out.Unfinished) == maxPending {
			out.MorePending = true
			break
		}
		var p Pending
		if err := rows.Scan(&p.SessionID, &p.ID, &p.Agent, &p.StartedAt, &p.Request); err != nil {
			return err
		}
		p.SessionID, p.ID = clean(r.red, p.SessionID, 100), clean(r.red, p.ID, 100)
		p.Agent = clean(r.red, p.Agent, 60)
		p.Request = clean(r.red, textutil.Intent(r.red.Text(p.Request)), textutil.IntentRunes)
		if p.SessionID == out.SessionID && out.Agent == "" {
			out.Agent = p.Agent
		}
		out.Unfinished = append(out.Unfinished, p)
	}
	return rows.Err()
}
