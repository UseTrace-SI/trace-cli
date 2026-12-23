package explain

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/UseTrace-SI/trace-cli/internal/attribution"
	"github.com/UseTrace-SI/trace-cli/internal/checks"
	"github.com/UseTrace-SI/trace-cli/internal/companions"
	"github.com/UseTrace-SI/trace-cli/internal/gitx"
	"github.com/UseTrace-SI/trace-cli/internal/interop"
	"github.com/UseTrace-SI/trace-cli/internal/manifest"
	"github.com/UseTrace-SI/trace-cli/internal/redact"
	"github.com/UseTrace-SI/trace-cli/internal/relevant"
	"github.com/UseTrace-SI/trace-cli/internal/report"
	"github.com/UseTrace-SI/trace-cli/internal/verify"
)

// Schema is the version of the JSON form.
const Schema = 1

// Answer says why a line is there. Whoever may read the code may read it: of
// the conversation it holds one line, what the turn was asked to do, unless
// the messages were asked for.
type Answer struct {
	Schema   int      `json:"schema"`
	File     string   `json:"file"`
	Line     int      `json:"line"`
	Code     string   `json:"code"`
	Checkout Checkout `json:"checkout"`
	Origin   Origin   `json:"origin"`
	Commit   *Commit  `json:"commit,omitempty"`
	Change   *Change  `json:"change,omitempty"`
	// Files are the others that the turn, or else the commit, changed too.
	Files     []string `json:"related_files"`
	FileCount int      `json:"related_file_count"`
	// Tools are the ones the turn used. What they were given and what they
	// returned stays in the conversation.
	Tools []Tool `json:"tools"`
	// Use says who uses the code around the line and which tests reach it.
	Use          *Use             `json:"use,omitempty"`
	Checks       []verify.Check   `json:"checks"`
	Findings     []checks.Finding `json:"findings"`
	Recovery     []Option         `json:"recovery"`
	Conversation Conversation     `json:"conversation"`
	Notes        []string         `json:"notes,omitempty"`
	// Missing names what is not known, and why.
	Missing []Missing `json:"missing"`
}

// Checkout says which files and which commit the answer is about.
type Checkout struct {
	Repository string `json:"repository,omitempty"` // HOST/OWNER/NAME of the remote
	Folder     string `json:"folder,omitempty"`
	Branch     string `json:"branch,omitempty"`
	Head       string `json:"head,omitempty"`
	// Revision is the commit whose file was read. It is empty for the file as
	// it is now, and Uncommitted then says that it differs from Head.
	Revision    string `json:"revision,omitempty"`
	Uncommitted bool   `json:"uncommitted"`
}

// Origin is who wrote the line, in which turn and what for.
type Origin struct {
	Who
	Step    int64  `json:"step,omitempty"`
	Session string `json:"session_id,omitempty"`
	Time    int64  `json:"time,omitempty"`
	// Intent is what the turn was asked to do, in one line.
	Intent string `json:"intent,omitempty"`
	// Reason says in words what ties the line to its author, or why nothing
	// does. Candidates are the turns that could have written it then.
	Reason     string                  `json:"reason,omitempty"`
	Candidates []attribution.Candidate `json:"candidates,omitempty"`
	Reformed   bool                    `json:"reformatted_since,omitempty"`
	Signer     string                  `json:"signer,omitempty"`
	// Path is the file's name when the line was written, if it had another.
	Path string `json:"original_path,omitempty"`
}

// Commit is the one that holds the line. Its author is who made the commit,
// which does not say who wrote the line.
type Commit struct {
	SHA     string `json:"sha"`
	Subject string `json:"subject"`
	Author  string `json:"author"`
	Time    int64  `json:"time"`
	// First is where the line was first committed, when Git rewrote that
	// commit since.
	First    string                `json:"first_commit,omitempty"`
	Rewrites []attribution.Rewrite `json:"rewrites,omitempty"`
}

// Tool counts the calls of one tool in the turn.
type Tool struct {
	Name  string `json:"name"`
	Calls int    `json:"calls"`
	// OnFile counts the calls that named the line's file.
	OnFile int `json:"on_file"`
}

// Use is the declaration around the line, its tests and its callers.
type Use struct {
	relevant.Code
	Callers []companions.CodeLink `json:"callers"`
}

// Option is a way to take the change back. Nothing is changed by listing it.
type Option struct {
	// Kind is turn (its change alone) or commit (everything in it).
	Kind    string `json:"kind"`
	Command string `json:"command"`
	// State is ready, blocked (something is in the way), nothing (nothing is
	// left to take back) or unchecked.
	State  string `json:"state"`
	Detail string `json:"detail"`
}

// Conversation says where the turn's messages are.
type Conversation struct {
	// State is here, elsewhere or none.
	State    string `json:"state"`
	Messages int    `json:"messages"`
	Command  string `json:"command,omitempty"`
	// URL is the turn's page on the dashboard, when it was uploaded. It opens
	// for those who may read this history.
	URL string `json:"url,omitempty"`
	// Items are the messages, only when they were asked for.
	Items []Message `json:"items,omitempty"`
}

// Message is one message of the turn.
type Message struct {
	Role string `json:"role"`
	At   int64  `json:"at"`
	Text string `json:"text"`
}

// Missing is a part of the answer that is not known.
type Missing struct {
	What string `json:"what"`
	Why  string `json:"why"`
	Next string `json:"next,omitempty"`
}

const (
	maxFiles    = 10
	maxChecks   = 5
	maxCallers  = 5
	MaxMessages = 20
	maxMessage  = 4000
	// graphTime is how long Trace Graph may take. The index answers at once;
	// for another commit it has to read all of it first.
	graphTime = 25 * time.Second
)

// Options asks for more than the summary.
type Options struct {
	// Conversation adds the turn's messages.
	Conversation bool
	// Notes go into the answer, such as those of Target.Resolve.
	Notes []string
	// TurnURL, when set, returns the dashboard's page for a turn or "".
	TurnURL func(session, turn string) string
}

func (a *Answer) miss(what, why, next string) {
	a.Missing = append(a.Missing, Missing{What: what, Why: why, Next: next})
}

// Explain answers for one line. A part that cannot be found out is listed in
// Missing, and the others are still given.
func (s *Source) Explain(ctx context.Context, p Place, opts Options) (*Answer, error) {
	a := &Answer{Schema: Schema, File: p.File, Line: p.Line, Code: shown(p.Text)[p.Line-1], Files: []string{}, Tools: []Tool{}, Checks: []verify.Check{},
		Findings: []checks.Finding{}, Recovery: []Option{}, Notes: opts.Notes, Missing: []Missing{}}
	origins, err := s.At(p, false)
	if err != nil {
		return nil, err
	}
	if len(origins) == 0 {
		return nil, errors.New("no origin was found for the line")
	}
	o := origins[len(origins)-1]
	clean, err := a.addCheckout(ctx, s.Root, p)
	if err != nil {
		return nil, err
	}
	a.addOrigin(s, o)
	at, err := lineCommit(s.Root, p)
	if err != nil {
		return nil, err
	}
	evals, unread := checks.List(ctx, s.Engine.DB, "")
	// Without the results neither part may say that nothing was tested.
	needsEvals := func(add func() error) func() error {
		if unread != nil {
			return func() error { return unread }
		}
		return add
	}
	for _, part := range []struct {
		name string
		add  func() error
	}{
		{"commit", func() error { return a.addCommit(s.Root, o, at.Commit) }},
		{"change", func() error { return a.addChange(ctx, s, p, o, at) }},
		{"turn", func() error { return a.addTurn(ctx, s, at.Commit, opts) }},
		{"checks", needsEvals(func() error { return a.addChecks(ctx, s, evals) })},
		{"callers and tests", needsEvals(func() error { return a.addUse(ctx, s, p, clean, evals) })},
		{"recovery", func() error { return a.addRecovery(ctx, s, at.Commit) }},
	} {
		if err := part.add(); err != nil {
			if ctx.Err() != nil {
				return nil, context.Cause(ctx)
			}
			a.miss(part.name, err.Error(), "")
		}
	}
	return a, nil
}

// lineCommit finds the commit that last changed the line and where the line
// was in it. Commit is empty for a line that is not committed.
func lineCommit(root string, p Place) (gitx.BlameLine, error) {
	var lines []gitx.BlameLine
	var err error
	if p.Revision != "" {
		lines, err = gitx.Blame(root, p.Revision, p.File)
	} else if lines, err = gitx.BlameContents(root, p.File, p.Text); err != nil {
		return gitx.BlameLine{}, nil // Git does not know the file yet
	}
	if err != nil || p.Line > len(lines) {
		return gitx.BlameLine{}, err
	}
	return lines[p.Line-1], nil
}

// addCheckout identifies what was read. clean reports that the checkout is
// exactly the commit that was asked about.
func (a *Answer) addCheckout(ctx context.Context, root string, p Place) (clean bool, err error) {
	c := Checkout{Folder: root, Revision: p.Revision, Branch: gitx.CurrentBranch(ctx, root)}
	if remotes, err := gitx.Remotes(ctx, root); err == nil {
		for _, url := range slices.Backward(mainRemote(remotes).URLs) {
			if host, name, ok := RemoteRepository(url); ok {
				c.Repository = host + "/" + name
			}
		}
	}
	// A repository without a commit has no HEAD.
	c.Head, _ = gitx.ResolveCommit(ctx, root, "HEAD")
	switch {
	case p.Revision == "":
		if c.Uncommitted, err = gitx.FileChanged(ctx, root, p.File); err != nil {
			a.miss("checkout", "Git could not compare the file with the last commit: "+err.Error(), "")
		}
	case p.Revision == c.Head:
		state, err := gitx.ReadWorktreeState(ctx, root)
		clean = err == nil && state.Clean
	case !gitx.IsAncestor(root, p.Revision, c.Head):
		a.Notes = append(a.Notes, "commit "+short(p.Revision)+" is not part of what is checked out here")
	}
	a.Checkout = c
	return clean, nil
}

func (a *Answer) addOrigin(s *Source, o attribution.Origin) {
	a.Origin = Origin{Who: WhoOf(o), Step: o.Step, Time: o.Time, Intent: redact.Redactor{}.Text(o.Intent()), Candidates: o.Candidates,
		Reformed: o.Confidence == attribution.Normalized, Path: o.Path}
	who := &a.Origin
	switch h := o.Imported; {
	case h != nil:
		who.Signer = h.Signer
		who.Reason = fromNote(h.Source)
		if sig := Signature(h); sig != "" {
			who.Reason += ", " + sig
		}
		if h.CarriedFrom != "" {
			who.Reason += "; matched by content after a merge, written in " + short(h.CarriedFrom)
		}
		if h.Evidence != "" {
			who.Reason += "; " + cmp.Or(attribution.Evidence(h.Evidence).Reason(), "the note gives no known reason")
		}
	case who.Author == report.Unknown || who.Match == "inferred" || who.Author == report.Human:
		who.Reason = cmp.Or(o.Evidence.Reason(), o.Message)
	default:
		who.Reason = "a tool call of the turn changed it"
	}
	next := ""
	if s.NotesOnly && s.Notes == 0 {
		who.Reason = "this checkout has no Trace history or notes"
		next = "add --fetch to get the notes of the repository"
	}
	if who.Author == report.Unknown {
		a.miss("author", who.Reason, next)
	}
	if who.Author != report.AI {
		return
	}
	source := "the agent did not report it"
	if o.Imported != nil {
		source = "the note does not name it"
	}
	if who.Model == "" {
		a.miss("model", source, "")
	}
	switch {
	case who.Intent != "":
	case o.Imported == nil:
		a.miss("request", "the turn has no recorded prompt", "")
	case o.Imported.Source == interop.SourceTraceNotes:
		a.miss("request", "the note does not say what was asked; notes carry one line of it only where `trace config set notes-intent on` was run", "")
	default:
		a.miss("request", "the "+SourceName(o.Imported.Source)+" does not say what was asked", "")
	}
}

func (a *Answer) addCommit(root string, o attribution.Origin, sha string) error {
	if sha == "" {
		a.miss("commit", "the line is not committed yet", "")
		return nil
	}
	c, err := gitx.ReadCommit(root, sha)
	if err != nil {
		return err
	}
	subject, _, _ := strings.Cut(strings.TrimSpace(c.Message), "\n")
	a.Commit = &Commit{SHA: sha, Subject: clip(redact.Redactor{}.Text(subject), 200), Author: c.Author, Time: c.Committed * 1000, First: o.OriginCommit, Rewrites: o.Rewrites}
	return nil
}

// addTurn reads what the turn changed and used. Without its record, the
// commit says which files belong together.
func (a *Answer) addTurn(ctx context.Context, s *Source, sha string, opts Options) error {
	id := a.Origin.TurnID
	a.Conversation.State = "none"
	excluded, err := manifest.PathExclusions(s.Root)
	if err != nil {
		return err
	}
	recorded := false
	if id != "" {
		var calls string
		err := s.Engine.DB.QueryRowContext(ctx, "SELECT session_id,COALESCE(tool_calls,'') FROM turns WHERE id=?", id).Scan(&a.Origin.Session, &calls)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("reading the turn: %w", err)
		}
		if recorded = err == nil; recorded {
			a.Tools = toolsOf(calls, a.File, a.Origin.Path)
		}
	}
	var files []string
	switch {
	case recorded:
		rows, err := s.Engine.DB.QueryContext(ctx, "SELECT DISTINCT path FROM ops WHERE turn_id=? AND path IS NOT NULL ORDER BY path", id)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var file string
			if err := rows.Scan(&file); err != nil {
				return err
			}
			files = append(files, file)
		}
		if err := rows.Err(); err != nil {
			return err
		}
	case sha != "":
		changed, err := gitx.ChangedPaths(s.Root, sha)
		if err != nil {
			return err
		}
		for _, c := range changed {
			files = append(files, c.Path)
		}
	}
	for _, file := range files {
		if file == a.File || file == a.Origin.Path || excluded(file) {
			continue
		}
		if a.FileCount++; len(a.Files) < maxFiles {
			a.Files = append(a.Files, file)
		}
	}
	switch {
	case recorded:
		if opts.TurnURL != nil {
			a.Conversation.URL = opts.TurnURL(a.Origin.Session, id)
		}
		return a.addMessages(ctx, s, id, opts.Conversation)
	case id != "":
		a.Conversation.State = "elsewhere"
		a.miss("conversation", "the turn was recorded on another computer; its messages are only there, or where they were shared", "")
	}
	return nil
}

func (a *Answer) addMessages(ctx context.Context, s *Source, id string, wanted bool) error {
	c := &a.Conversation
	if err := s.Engine.DB.QueryRowContext(ctx, "SELECT count(*) FROM messages WHERE turn_id=?", id).Scan(&c.Messages); err != nil {
		return fmt.Errorf("counting messages: %w", err)
	}
	if c.Messages == 0 {
		a.miss("conversation", "no messages of this turn were recorded", "")
		return nil
	}
	c.State = "here"
	if a.Origin.Step > 0 {
		c.Command = fmt.Sprintf("trace messages --step %d", a.Origin.Step)
	}
	if !wanted {
		return nil
	}
	rows, err := s.Engine.DB.QueryContext(ctx, "SELECT role,COALESCE(content,''),at FROM messages WHERE turn_id=? ORDER BY at,rowid LIMIT ?", id, MaxMessages)
	if err != nil {
		return fmt.Errorf("reading messages: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var m Message
		if err := rows.Scan(&m.Role, &m.Text, &m.At); err != nil {
			return err
		}
		m.Text = clip(redact.Redactor{}.Text(m.Text), maxMessage)
		c.Items = append(c.Items, m)
	}
	return rows.Err()
}

// toolsOf counts the calls by tool, the most used first.
func toolsOf(calls string, names ...string) []Tool {
	var recorded []struct{ Name, Path string }
	if json.Unmarshal([]byte(cmp.Or(calls, "[]")), &recorded) != nil {
		return []Tool{}
	}
	tools := []Tool{}
	for _, call := range recorded {
		if call.Name == "" {
			continue
		}
		i := slices.IndexFunc(tools, func(t Tool) bool { return t.Name == call.Name })
		if i < 0 {
			i, tools = len(tools), append(tools, Tool{Name: call.Name})
		}
		tools[i].Calls++
		if call.Path != "" && slices.Contains(names, call.Path) {
			tools[i].OnFile++
		}
	}
	slices.SortStableFunc(tools, func(x, y Tool) int { return cmp.Or(y.OnFile-x.OnFile, y.Calls-x.Calls) })
	return tools
}

// tested is the commit whose results count for the answer.
func (a *Answer) tested() string { return cmp.Or(a.Checkout.Revision, a.Checkout.Head) }

func (a *Answer) addChecks(ctx context.Context, s *Source, evals []checks.Eval) (err error) {
	head := a.tested()
	if a.Findings, err = checks.OpenFindings(ctx, s.Engine.DB, s.Root, head); err != nil {
		return err
	}
	a.Findings = slices.DeleteFunc(a.Findings, func(f checks.Finding) bool { return f.File != a.File })
	var names []string
	for _, ev := range slices.Backward(evals) {
		if !slices.Contains(names, ev.Name) && len(names) < maxChecks {
			names = append(names, ev.Name)
		}
	}
	if len(names) == 0 {
		a.miss("checks", "no check was recorded here; those of a pull request are on its page", "trace trail eval TRAIL --name NAME -- COMMAND")
		return nil
	}
	a.Checks = verify.Evaluate(names, checks.Runs(evals), head, verify.Options{CleanInput: true}).Checks
	return nil
}

// addUse asks Trace Graph who uses the code and which tests reach it.
func (a *Answer) addUse(ctx context.Context, s *Source, p Place, clean bool, evals []checks.Eval) error {
	const part = "callers and tests"
	limited, cancel := context.WithTimeout(ctx, graphTime)
	defer cancel()
	ask := func(rev string) (*companions.TestPlan, error) {
		return companions.TestsForLines(limited, s.Root, rev, companions.CodePlace{File: p.File, CodeLines: companions.CodeLines{Start: p.Line, End: p.Line}})
	}
	rev, head := p.Revision, a.tested()
	if clean {
		rev = "" // the index describes the same files
	}
	plan, err := ask(rev)
	var unanswered companions.GraphError
	if errors.As(err, &unanswered) && (unanswered.Status == "missing_index" || unanswered.Status == "changed_file") && head != "" && !a.Checkout.Uncommitted {
		// The file is as committed, and a commit can be read without an index.
		rev = head
		if state, err := gitx.ReadWorktreeState(limited, s.Root); err != nil || !state.Clean {
			a.Notes = append(a.Notes, "callers and tests are those of commit "+short(head)+"; what is not committed is not in them")
		}
		plan, err = ask(rev)
	}
	switch {
	case errors.As(err, &unanswered):
		a.miss(part, unanswered.Error(), "")
		return nil
	case err != nil && limited.Err() != nil && ctx.Err() == nil:
		a.miss(part, fmt.Sprintf("Trace Graph needed more than %d seconds to read the commit", int(graphTime.Seconds())), fmt.Sprintf("trace-graph tests %s --rev %s", Argument(p.File, p.Line), short(rev)))
		return nil
	case err != nil:
		return err
	case len(plan.Changed) == 0 && len(plan.Skipped) > 0:
		a.miss(part, "Trace Graph does not read this file ("+strings.ReplaceAll(plan.Skipped[0].Reason, "_", " ")+")", "")
		return nil
	case len(plan.Changed) == 0:
		a.miss(part, "Trace Graph found no code at this line", "")
		return nil
	}
	runs, err := checks.TestRuns(evals, head)
	if err != nil {
		return err
	}
	var files []string
	if head != "" {
		if files, err = gitx.FilesAt(ctx, s.Root, head); err != nil {
			return err
		}
	}
	judged := relevant.Judge(plan, runs, head, files)
	if len(judged.Code) == 0 {
		a.miss(part, "Trace Graph found no code at this line", "")
		return nil
	}
	a.Use = &Use{Code: judged.Code[0], Callers: plan.Changed[0].Callers[:min(len(plan.Changed[0].Callers), maxCallers)]}
	if a.Use.Callers == nil {
		a.Use.Callers = []companions.CodeLink{}
	}
	if u := a.Use; a.Checkout.Uncommitted && (u.State == relevant.Passed || u.State == relevant.Failed) {
		// The results are those of the commit. The file is not.
		u.State, u.Reason = relevant.NotRun, u.Reason+" on "+short(head)+", before the changes to this file that are not committed"
		u.Action = "commit, then run the tests again"
	}
	return nil
}

// addRecovery lists the ways to take the change back. The preview reads the
// files and changes nothing.
func (a *Answer) addRecovery(ctx context.Context, s *Source, sha string) error {
	if id := a.Origin.TurnID; id != "" && a.Origin.Session != "" {
		option := Option{Kind: "turn", Command: "trace revert " + id, State: "blocked"}
		plan, err := s.Engine.PreviewRevert(id, nil)
		switch {
		case err != nil:
			option.Detail = err.Error()
		case len(plan.Conflicts) > 0:
			option.Detail = fmt.Sprintf("later work changed the same lines in %s; the command shows where", plural(len(plan.Conflicts), "place"))
		case len(plan.Changed) == 0:
			option.State, option.Detail = "nothing", "nothing of this turn is left to take back in this checkout"
		default:
			option.State = "ready"
			option.Detail = fmt.Sprintf("takes back what this turn changed in %s and keeps later work; shows the change first", plural(len(plan.Changed), "file"))
		}
		a.Recovery = append(a.Recovery, option)
	}
	if sha != "" {
		option, err := revertCommit(ctx, s.Root, sha, a.Checkout.Head)
		if err != nil {
			return err
		}
		a.Recovery = append(a.Recovery, option)
	}
	if len(a.Recovery) == 0 {
		a.miss("recovery", "no recorded turn and no commit holds this line, so there is nothing to take back but the line itself", "")
	}
	return nil
}

func revertCommit(ctx context.Context, root, sha, head string) (Option, error) {
	commit, err := gitx.ReadCommit(root, sha)
	if err != nil {
		return Option{}, err
	}
	changed, err := gitx.ChangedPaths(root, sha)
	if err != nil {
		return Option{}, err
	}
	option := Option{Kind: "commit", Command: "git revert " + short(sha), State: "ready",
		Detail: "takes back everything in the commit (" + plural(len(changed), "file") + "), whoever wrote it"}
	if len(commit.Parents) > 1 {
		option.Command, option.Detail = "git revert -m 1 "+short(sha), "takes back everything that this merge brought in, whoever wrote it"
	}
	if head == "" || !gitx.IsAncestor(root, sha, head) {
		option.State, option.Detail = "blocked", "the commit is not part of what is checked out here"
		return option, nil
	}
	err = errors.New("the first commit has no earlier version")
	var trial gitx.RevertTrial
	if len(commit.Parents) > 0 {
		trial, err = gitx.TryRevert(ctx, root, sha, commit.Parents[0])
	}
	switch {
	case ctx.Err() != nil:
		return Option{}, ctx.Err()
	case len(trial.Conflicts) > 0:
		option.State, option.Detail = "blocked", "later commits changed the same lines in "+some(trial.Conflicts)
	case len(trial.Dirty) > 0:
		option.State, option.Detail = "blocked", "Git asks to commit or stash your changes first: "+some(trial.Dirty)
	case err != nil:
		option.State = "unchecked"
		option.Detail += "; whether later work is in the way was not checked"
	}
	return option, nil
}

// some names the first files of a list.
func some(files []string) string {
	const named = 3
	if len(files) <= named {
		return strings.Join(files, ", ")
	}
	return strings.Join(files[:named], ", ") + fmt.Sprintf(" and %d more", len(files)-named)
}

func plural(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", n, noun)
}
