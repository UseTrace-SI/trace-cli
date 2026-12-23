package engine

import (
	"cmp"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"

	"github.com/UseTrace-SI/trace-cli/internal/adapters"
	"github.com/UseTrace-SI/trace-cli/internal/attribution"
	"github.com/UseTrace-SI/trace-cli/internal/store"
)

const (
	// reportDelay is how long after an edit its report can come. A hook runs
	// right after the tool, but a busy machine is slow to start it.
	reportDelay = 10_000 // milliseconds
	// settleTime allows for a change noticed late, and for a formatter that
	// runs after the edit.
	settleTime = 2_000 // milliseconds
	// silence is how long after its last tool call a running turn is not taken
	// to have changed a file. Its agent may have been killed: nothing reports
	// that. A command that does run for so long is credited when it returns.
	silence = 15 * 60_000 // milliseconds
)

// turnWindow is a turn that a change may belong to. An open turn has no end.
type turnWindow struct {
	id, session, agent string
	// family is the main session. A subagent works for the one that started it.
	family     string
	start, end int64
	// heard is when an open turn's last tool call ended, 0 without one.
	heard int64
}

// silentAt reports whether the turn had gone quiet long before at.
func (w turnWindow) silentAt(at int64) bool { return w.heard > 0 && at > w.heard+silence }

// toolReport is a tool call that could have changed files while it ran. path
// is empty for a command or another call that does not name the files.
type toolReport struct {
	turn     *turnWindow
	path     string
	from, to int64
	vague    bool // when a command began is only estimated
}

// fileChange is one recorded change of a file, stored as an op for each hunk
// and symbol.
type fileChange struct {
	ops           []string
	path          string
	before, after string
	at            int64
	undated       bool // it happened during the turn, but not known when
	turn, source  string
	contested     bool // as recorded so far
	early         bool // dated just before the turn, by the clock of files
	fresh         bool // written by the transaction that ends the turn
	named, nearby []claim
}

// claim is a tool call that can account for a change. The smallest distance in
// time is the likeliest.
type claim struct {
	turn     *turnWindow
	distance int64
}

// turnEnding is a turn whose changes are settled: it ends or, when running is
// set, made a commit.
type turnEnding struct {
	turnWindow
	running bool
	// found are the ops the final scan wrote, and undated those of them whose
	// file does not tell when it changed.
	found, undated map[string]bool
	// calls are the tool calls the agent's own transcript shows. allCalls is
	// set when the agent said when each of its calls ran.
	calls    []adapters.ToolCall
	allCalls bool
	// cutShort is set when the agent reported that the turn was cancelled or
	// failed, so its last tool call may be missing.
	cutShort bool
}

// creditChanges settles who made the changes recorded while a turn was
// running, and returns the paths of those it settled.
//
// A change belongs to the tool call that named its file, or else to a command
// that was running when it was made. What is left over when the turn ends was
// made while it was running, but not by a tool call its agent reported.
func (e *Engine) creditChanges(tx *sql.Tx, ending turnEnding) (map[string]bool, error) {
	settled := map[string]bool{}
	windows, err := e.overlappingTurns(tx, ending.turnWindow)
	if err != nil {
		return nil, err
	}
	changes, err := recordedChanges(tx, windows, ending)
	if err != nil || len(changes) == 0 {
		return settled, err
	}
	reports, err := toolReports(tx, windows)
	if err != nil {
		return nil, err
	}
	var calls []*toolReport
	for _, call := range ending.calls {
		calls = append(calls, &toolReport{turn: windows[0], path: call.Path, from: call.From, to: min(call.To, ending.end)})
	}
	reports = withoutRepeats(reports, calls)
	matchReports(changes, reports, calls)
	// heardBy is when the last of the turn's tool calls begun by then ended.
	heardBy := func(at int64) (last int64) {
		for _, r := range slices.Concat(reports, calls) {
			if r.turn == windows[0] && r.from <= at {
				last = max(last, r.to)
			}
		}
		return last
	}
	lastReport := heardBy(math.MaxInt64)
	complete := ending.allCalls
	if a, ok := adapters.Lookup(ending.agent); ok && !complete {
		reporter, ok := a.(adapters.ChangeReporter)
		complete = ok && reporter.ReportsEveryChange()
	}
	for _, ch := range changes {
		turn, source, contested := windows[0], attribution.SourceTurn, false
		switch {
		case len(ch.named) > 0:
			turn, source = ch.named[0].turn, attribution.SourceTool
			contested = !oneFamily(ch.named)
		case len(ch.nearby) > 0:
			turn, source = ch.nearby[0].turn, attribution.SourceCommand
			contested = !oneFamily(ch.nearby)
		case ch.early, ending.running, ch.turn != "" && ch.turn != ending.id, ch.source == attribution.SourceUnwatched:
			continue // not settled yet, another turn's, or nobody's
		case complete && !(ending.cutShort && (ch.undated || ch.at >= lastReport)),
			!ch.undated && turnWindow{heard: heardBy(ch.at)}.silentAt(ch.at):
			turn, source = &turnWindow{agent: "unknown"}, attribution.SourceUnreported
		}
		settled[ch.path] = true
		if ch.turn == turn.id && ch.source == source && ch.contested == contested {
			continue
		}
		for _, op := range ch.ops {
			if _, err := tx.Exec(`UPDATE ops SET turn_id=NULLIF(?1,''),session_id=NULLIF(?2,''),actor=?3,source=?4,
				kind=CASE WHEN detail IS NOT NULL THEN kind WHEN ?5 THEN ?6 WHEN kind<>?6 THEN kind
					WHEN COALESCE(before_hash,'')='' THEN 'add' WHEN COALESCE(after_hash,'')='' THEN 'delete' ELSE 'modify' END
				WHERE id=?7`,
				turn.id, turn.session, turn.agent, source, contested, attribution.KindContested, op); err != nil {
				return nil, fmt.Errorf("crediting a file change: %w", err)
			}
			if ch.early {
				if _, err := tx.Exec("UPDATE ops SET at=? WHERE id=?", ch.at, op); err != nil {
					return nil, fmt.Errorf("dating a file change: %w", err)
				}
			}
			if ch.fresh {
				continue // written by this transaction
			}
			if err := store.RecordUpdate(tx, "ops", op); err != nil {
				return nil, fmt.Errorf("recording a credited file change: %w", err)
			}
		}
	}
	return settled, nil
}

// creditRunningTurns settles the changes that a tool call of a running turn
// already accounts for.
func (e *Engine) creditRunningTurns(until int64) error {
	tx, err := e.DB.Begin()
	if err != nil {
		return fmt.Errorf("starting to credit file changes: %w", err)
	}
	defer tx.Rollback()
	open, err := e.openTurns(tx)
	if err != nil {
		return err
	}
	for _, turn := range open {
		if turn.end = until; turn.start > until {
			continue
		}
		if _, err := e.creditChanges(tx, turnEnding{turnWindow: turn, running: true}); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("saving credited file changes: %w", err)
	}
	return nil
}

func oneFamily(claims []claim) bool {
	return !slices.ContainsFunc(claims, func(c claim) bool { return c.turn.family != claims[0].turn.family })
}

// overlappingTurns returns ending and every other turn of the worktree that
// was running during it, with ending first.
func (e *Engine) overlappingTurns(tx *sql.Tx, ending turnWindow) ([]*turnWindow, error) {
	windows := []*turnWindow{&ending}
	rows, err := tx.Query(`SELECT t.id,s.id,s.agent,COALESCE(NULLIF(s.parent_session_id,''),s.id),t.started_at,COALESCE(t.ended_at,0)
		FROM sessions s JOIN turns t ON t.session_id=s.id
		WHERE s.worktree=? AND (s.ended_at IS NULL OR s.ended_at>=?) AND (t.ended_at IS NULL OR t.ended_at>=?) AND t.started_at<=?`,
		e.Root, ending.start, ending.start, ending.end)
	if err != nil {
		return nil, fmt.Errorf("finding turns that ran together: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var w turnWindow
		if err := rows.Scan(&w.id, &w.session, &w.agent, &w.family, &w.start, &w.end); err != nil {
			return nil, fmt.Errorf("reading turns that ran together: %w", err)
		}
		if w.id == ending.id {
			windows[0].family = w.family
			continue
		}
		if w.end == 0 {
			w.end = math.MaxInt64
		}
		windows = append(windows, &w)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("reading turns that ran together: %w", err)
	}
	return windows, nil
}

func turnList(windows []*turnWindow) (marks string, args []any) {
	for _, w := range windows {
		args = append(args, w.id)
	}
	return strings.TrimSuffix(strings.Repeat("?,", len(windows)), ","), args
}

// recordedChanges returns the changes made during the ending turn that no tool
// call is known to have named, oldest first. One made before the turn began was
// possibly made in it when the clock of files can explain that.
func recordedChanges(tx *sql.Tx, windows []*turnWindow, ending turnEnding) ([]*fileChange, error) {
	marks, args := turnList(windows)
	// The unary plus makes SQLite use the index on at: most changes ever
	// recorded can be outside a turn.
	rows, err := tx.Query(`SELECT id,path,COALESCE(before_hash,''),COALESCE(after_hash,''),at,COALESCE(turn_id,''),source,kind FROM ops
		WHERE at>=? AND at<=? AND (+turn_id IS NULL OR +turn_id IN (`+marks+`)) AND source NOT IN ('`+attribution.SourceTool+`','`+attribution.SourceUnrecorded+`')
		AND (before_hash IS NOT NULL OR after_hash IS NOT NULL) ORDER BY at,rowid`,
		append([]any{ending.start - fileClockLag, ending.end}, args...)...)
	if err != nil {
		return nil, fmt.Errorf("reading file changes: %w", err)
	}
	defer rows.Close()
	type key struct {
		path, before, after, turn string
		at                        int64
	}
	seen := map[key]*fileChange{}
	var changes []*fileChange
	for rows.Next() {
		var op, kind string
		var ch fileChange
		if err := rows.Scan(&op, &ch.path, &ch.before, &ch.after, &ch.at, &ch.turn, &ch.source, &kind); err != nil {
			return nil, fmt.Errorf("reading file changes: %w", err)
		}
		if ch.at < ending.start {
			if ch.turn != "" {
				continue // of a turn that began earlier
			}
			ch.at, ch.early = ending.start, true
		}
		k := key{ch.path, ch.before, ch.after, ch.turn, ch.at}
		known := seen[k]
		if known == nil {
			ch.undated, ch.fresh = ending.undated[op], ending.found[op]
			known = &ch
			seen[k] = known
			changes = append(changes, known)
		}
		known.ops = append(known.ops, op)
		known.contested = known.contested || kind == attribution.KindContested
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("reading file changes: %w", err)
	}
	return changes, nil
}

// toolReports returns the tool calls reported in the given turns that could
// have changed a file, in the order they ended.
func toolReports(tx *sql.Tx, windows []*turnWindow) ([]*toolReport, error) {
	marks, args := turnList(windows)
	rows, err := tx.Query(`SELECT turn_id,path,at AS start_ms,at AS end_ms FROM ops WHERE turn_id IN (`+marks+`)
			AND source='`+attribution.SourceTool+`' AND path<>'' AND before_hash IS NULL AND after_hash IS NULL
		UNION ALL SELECT turn_id,'',start_ms,end_ms FROM spans WHERE turn_id IN (`+marks+`) AND operation='execute_tool'
			AND json_extract(attrs_json,'$."trace.tool.source"')='edit' AND json_extract(attrs_json,'$."trace.files.count"')=0
		ORDER BY end_ms,start_ms`, slices.Concat(args, args)...)
	if err != nil {
		return nil, fmt.Errorf("reading tool calls: %w", err)
	}
	defer rows.Close()
	byID := map[string]*turnWindow{}
	previous := map[string]int64{}
	for _, w := range windows {
		byID[w.id], previous[w.id] = w, w.start
	}
	var reports []*toolReport
	for rows.Next() {
		var turn string
		var r toolReport
		if err := rows.Scan(&turn, &r.path, &r.from, &r.to); err != nil {
			return nil, fmt.Errorf("reading tool calls: %w", err)
		}
		r.turn = byID[turn]
		if r.path == "" && r.from == r.to {
			// The agent did not say how long the command took. It cannot have
			// started before the previous call ended.
			r.from, r.vague = min(previous[turn], r.to), true
		}
		previous[turn] = r.to
		reports = append(reports, &r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("reading tool calls: %w", err)
	}
	return reports, nil
}

// withoutRepeats drops the reports of a command that do not say when it began,
// if the agent also gave the time it took. Codex's hooks do not have it, but
// its session file does.
func withoutRepeats(reports, calls []*toolReport) []*toolReport {
	exact := slices.DeleteFunc(slices.Concat(reports, calls), func(r *toolReport) bool { return r.vague || r.path != "" })
	return slices.DeleteFunc(reports, func(r *toolReport) bool {
		return r.vague && slices.ContainsFunc(exact, func(call *toolReport) bool {
			return call.turn == r.turn && call.to >= r.to-reportDelay && call.to <= r.to+settleTime
		})
	})
}

// releaseChanges takes back the changes made after a turn ended, and returns
// their paths. The end can be known late: a session file shows that a turn was
// cut off only when the next one starts.
func (e *Engine) releaseChanges(tx *sql.Tx, ended turnWindow) ([]string, error) {
	rows, err := tx.Query(`SELECT id,path,at,source,EXISTS(SELECT 1 FROM sessions s JOIN turns t ON t.session_id=s.id
			WHERE s.worktree=? AND t.started_at<=ops.at AND (t.ended_at IS NULL OR t.ended_at>=ops.at)) FROM ops
		WHERE at>? AND (+turn_id=? AND source='`+attribution.SourceTurn+`' OR +turn_id IS NULL AND source='`+attribution.SourceUnreported+`')`,
		e.Root, ended.end, ended.id)
	if err != nil {
		return nil, fmt.Errorf("finding changes after the end of a turn: %w", err)
	}
	defer rows.Close()
	type release struct{ op, path, source, actor string }
	var released []release
	for rows.Next() {
		var r release
		var at int64
		var source string
		var other bool
		if err := rows.Scan(&r.op, &r.path, &at, &source, &other); err != nil {
			return nil, fmt.Errorf("reading changes after the end of a turn: %w", err)
		}
		r.source, r.actor = attribution.SourceWatcher, "human"
		if other {
			r.source, r.actor = attribution.SourceUnreported, "unknown"
		}
		if r.source != source {
			released = append(released, r)
		}
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return nil, fmt.Errorf("reading changes after the end of a turn: %w", err)
	}
	var paths []string
	for _, r := range released {
		if _, err := tx.Exec("UPDATE ops SET turn_id=NULL,session_id=NULL,source=?,actor=? WHERE id=?", r.source, r.actor, r.op); err != nil {
			return nil, fmt.Errorf("correcting a change after the end of a turn: %w", err)
		}
		if err := store.RecordUpdate(tx, "ops", r.op); err != nil {
			return nil, fmt.Errorf("recording a change after the end of a turn: %w", err)
		}
		paths = append(paths, r.path)
	}
	return paths, nil
}

// matchReports finds the tool calls that account for each change. calls come
// from a transcript, which says when each call began and ended. reports come
// from hooks, which run some time after the call.
func matchReports(changes []*fileChange, reports, calls []*toolReport) {
	byPath := map[string][]*fileChange{}
	for _, ch := range changes {
		byPath[ch.path] = append(byPath[ch.path], ch)
	}
	for _, call := range calls {
		if call.path == "" {
			continue
		}
		for _, ch := range byPath[call.path] {
			if ch.undated || call.covers(ch.at) {
				ch.named = append(ch.named, claim{turn: call.turn})
			}
		}
	}
	for _, r := range reports {
		if r.path == "" || slices.ContainsFunc(calls, func(call *toolReport) bool {
			return call.turn == r.turn && call.path == r.path && call.covers(r.to)
		}) {
			continue // the call itself says more
		}
		var edit *fileChange
		var nearest int64
		for _, ch := range byPath[r.path] {
			distance := r.to - ch.at
			switch {
			case ch.undated:
				distance = reportDelay
			case distance < 0:
				// Noticed after the report, or written again since. An edit
				// before the report is likelier.
				distance *= -2
			}
			if !ch.undated && (distance > reportDelay || ch.at > r.to+settleTime) {
				continue
			}
			if edit == nil || distance <= nearest {
				edit, nearest = ch, distance
			}
		}
		if edit != nil {
			edit.named = append(edit.named, claim{r.turn, nearest})
		}
	}
	for _, ch := range changes {
		if len(ch.named) > 0 {
			slices.SortStableFunc(ch.named, func(a, b claim) int { return cmp.Compare(a.distance, b.distance) })
			continue
		}
		for _, r := range slices.Concat(reports, calls) {
			// A command, or a formatter that an edit of this file triggered.
			if (r.path == "" || r.path == ch.path) && (ch.undated || r.covers(ch.at)) {
				ch.nearby = append(ch.nearby, claim{r.turn, max(ch.at-r.from, r.from-ch.at)})
			}
		}
		// The call that started last before the change is the likeliest.
		slices.SortStableFunc(ch.nearby, func(a, b claim) int { return cmp.Compare(a.distance, b.distance) })
	}
}

func (r *toolReport) covers(at int64) bool {
	return at >= r.from-settleTime && at <= r.to+settleTime
}
