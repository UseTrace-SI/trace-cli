package engine

import (
	"database/sql"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"slices"
	"strings"

	"github.com/UseTrace-SI/trace-cli/internal/attribution"
	"github.com/UseTrace-SI/trace-cli/internal/blob"
	"github.com/UseTrace-SI/trace-cli/internal/manifest"
	"github.com/UseTrace-SI/trace-cli/internal/repo"
	"github.com/UseTrace-SI/trace-cli/internal/restore"
	"github.com/UseTrace-SI/trace-cli/internal/revert"
)

// Actions of a RevertFile.
const (
	RevertEdit    = "edit"
	RevertDelete  = "delete"
	RevertRestore = "restore"
	RevertRename  = "rename"
	// RevertNothing means the file no longer holds the turn's change.
	RevertNothing = "nothing left"
)

// RevertFile is what taking a turn back does to one file.
type RevertFile struct {
	Path   string `json:"path"`
	From   string `json:"from,omitempty"` // current name, when it differs
	Action string `json:"action"`
	// Reported is true when the agent said it edited the file. Otherwise the
	// file was only seen changing while the turn ran, for example by a command.
	Reported      bool `json:"reported"`
	LinesRemoved  int  `json:"lines_removed"`
	LinesRestored int  `json:"lines_restored"`
	Adjacent      bool `json:"next_to_later_edit,omitempty"`
	// Lines are the parts of the current file that change.
	Lines []revert.Lines `json:"lines,omitempty"`
}

// RevertEditor made a later edit to a file of the turn.
type RevertEditor struct {
	TurnID string `json:"turn_id,omitempty"` // empty outside every recorded turn
	Agent  string `json:"agent,omitempty"`
}

// RevertConflict is a reason the turn cannot be taken back.
type RevertConflict struct {
	Path string `json:"path"`
	// Lines are those of the file as the turn left it.
	revert.Conflict
	Later []RevertEditor `json:"edited_later_by,omitempty"`
}

// RevertPlan describes taking one turn's change out of a tree.
type RevertPlan struct {
	TurnID    string           `json:"turn_id"`
	Step      int64            `json:"step"`
	Agent     string           `json:"agent"`
	Model     string           `json:"model,omitempty"`
	EndedAt   int64            `json:"ended_at"`
	Files     []RevertFile     `json:"files"`
	Conflicts []RevertConflict `json:"conflicts"`
	// NotReported are files that changed while the turn ran without a tool
	// call of its agent to account for it. Those changes are left alone.
	NotReported []string `json:"not_reported,omitempty"`
	// ID changes with the commit, the branch or any affected file. It is set
	// for the working tree only.
	ID string `json:"plan_id,omitempty"`

	Current manifest.Manifest `json:"-"`
	Next    manifest.Manifest `json:"-"`
	Changed []string          `json:"-"`
}

// ErrRevertConflict is returned when a plan with conflicts is applied.
var ErrRevertConflict = errors.New("this turn cannot be taken back without touching later work")

const maxRevertTextBytes = 1 << 20

type transition struct {
	before, after blob.Hash
	turnID, agent string
}

type revertPlanner struct {
	e         *Engine
	plan      *RevertPlan
	started   manifest.Manifest // before the turn, when known
	finished  manifest.Manifest
	reported  map[string]bool
	contested map[string]bool
	changes   map[string][]transition
	last      map[string]opRow // the turn's last change of each file
	end       opRow            // and of any file
	// unknown gives the reason why a file the turn edited cannot be planned.
	unknown map[string]string
}

const (
	notCaptured      = "the agent reported editing this file, but Trace has no copy of the change (ignored, excluded or missed)"
	notStored        = "it changed while it was too large or not readable, so Trace has no copy of the change"
	simultaneousEdit = "another session edited it at the same time, so who wrote what is not certain"
)

// opRow orders recorded changes.
type opRow struct{ at, id int64 }

// PreviewRevert plans taking a turn out of the working tree. It does not touch
// the working tree, the index or any branch.
func (e *Engine) PreviewRevert(turnID string, files []string) (*RevertPlan, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	plan, _, err := e.revertWorktree(turnID, files, "")
	return plan, err
}

// ApplyRevert takes a turn out of the working tree. expected is the ID of the
// preview; the call fails when anything the preview was based on has changed.
// The returned step undoes it. After a failed write the files are put back.
func (e *Engine) ApplyRevert(turnID string, files []string, expected string) (*RevertPlan, int64, error) {
	plan, safety, err := e.applyRevert(turnID, files, expected)
	if err != nil && safety > 0 {
		if _, _, _, undoErr := e.UndoRewind(safety, false); undoErr != nil {
			return plan, safety, fmt.Errorf("%w; putting the files back also failed: %w (run trace rewind --undo %d)", err, undoErr, safety)
		}
		return plan, 0, fmt.Errorf("%w; the files were put back", err)
	}
	return plan, safety, err
}

func (e *Engine) applyRevert(turnID string, files []string, expected string) (*RevertPlan, int64, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	lock, err := repo.LockRestore(e.Root)
	if err != nil {
		return nil, 0, err
	}
	defer lock.Close()
	plan, ref, err := e.revertWorktree(turnID, files, expected)
	if err != nil {
		return plan, 0, err
	}
	if len(plan.Conflicts) > 0 {
		return plan, 0, ErrRevertConflict
	}
	if len(plan.Changed) == 0 {
		return plan, 0, nil
	}
	safety, _, err := e.applyRewind(plan.Current, plan.Next, plan.Changed, ref, "")
	return plan, safety, err
}

func (e *Engine) revertWorktree(turnID string, files []string, expected string) (*RevertPlan, string, error) {
	current, err := manifest.Scan(e.Root, nil, e.Blobs)
	if err != nil {
		return nil, "", err
	}
	ref, err := e.rewindRef()
	if err != nil {
		return nil, "", err
	}
	plan, err := e.PlanRevert(turnID, files, current)
	if err != nil {
		return plan, ref, err
	}
	for _, path := range uncapturedTargets(e.Root, current, plan.Changed) {
		plan.refuse(path, "a file that Trace does not capture is in its place", nil)
	}
	if len(plan.Conflicts) == 0 {
		if err := restore.CheckPaths(plan.Next, e.Root, plan.Changed); err != nil {
			return plan, ref, err
		}
	}
	approval := RewindApproval{Expected: expected}
	operation := "revert:" + turnID + ":" + e.head()
	if err := approval.check(e.Root, ref, operation, plan.Step, current, plan.Next, plan.Changed); err != nil {
		return plan, ref, errors.New("the preview is out of date: the files, the branch or the commit changed; preview again before applying")
	}
	plan.ID = approval.ID
	return plan, ref, nil
}

func (p *RevertPlan) refuse(path, reason string, later []RevertEditor) {
	p.Conflicts = append(p.Conflicts, RevertConflict{Path: path, Conflict: revert.Conflict{Reason: reason}, Later: later})
}

// PlanRevert works out how current looks without the change one turn made.
// Files limits it to those paths of the turn. A turn whose change is not fully
// known, or that later edits overlap, gives conflicts and no new files.
func (e *Engine) PlanRevert(turnID string, files []string, current manifest.Manifest) (*RevertPlan, error) {
	p := &revertPlanner{e: e, plan: &RevertPlan{TurnID: turnID, Files: []RevertFile{}, Conflicts: []RevertConflict{}, Current: current}}
	if err := p.load(turnID); err != nil {
		return nil, err
	}
	if len(p.changes) == 0 && len(p.unknown) == 0 {
		if len(p.plan.NotReported) > 0 {
			return nil, fmt.Errorf("turn %s changed no files: %s changed while it ran, but no tool call of the agent accounts for it", turnID, strings.Join(p.plan.NotReported, ", "))
		}
		return nil, fmt.Errorf("turn %s changed no files", turnID)
	}
	chosen := map[string]bool{}
	for _, file := range files {
		if _, ok := p.changes[file]; !ok && p.unknown[file] == "" {
			if slices.Contains(p.plan.NotReported, file) {
				return nil, fmt.Errorf("%s changed while turn %s ran, but no tool call of the agent accounts for it", file, turnID)
			}
			return nil, fmt.Errorf("turn %s did not change %s; it changed %s", turnID, file, strings.Join(slices.Sorted(maps.Keys(p.changes)), ", "))
		}
		chosen[file] = true
	}
	include := func(path string) bool { return len(chosen) == 0 || chosen[path] }
	for _, path := range slices.Sorted(maps.Keys(p.unknown)) {
		if include(path) {
			p.plan.refuse(path, p.unknown[path], nil)
		}
	}
	next := maps.Clone(current)
	renames := p.renames()
	for _, path := range slices.Sorted(maps.Keys(p.changes)) {
		from, isRename := renames[path]
		if !include(path) && (!isRename || !include(from)) {
			continue
		}
		if slices.Contains(slices.Collect(maps.Values(renames)), path) {
			continue // handled with the file it was renamed to
		}
		if err := p.file(path, from, current, next); err != nil {
			return nil, err
		}
	}
	for path := range next {
		for parent, rest := parentPath(path); rest; parent, rest = parentPath(parent) {
			if _, isFile := next[parent]; isFile {
				p.plan.refuse(parent, "it would have to be a file and a directory at once", nil)
			}
		}
	}
	if len(p.plan.Conflicts) > 0 {
		next = current
	}
	p.plan.Next, p.plan.Changed = next, restore.Plan(current, next)
	return p.plan, nil
}

func parentPath(path string) (string, bool) {
	i := strings.LastIndexByte(path, '/')
	if i < 0 {
		return "", false
	}
	return path[:i], true
}

func (p *revertPlanner) load(turnID string) error {
	db := p.e.DB
	var started int64
	var ended sql.NullInt64
	err := db.QueryRow(`SELECT t.started_at,t.ended_at,COALESCE(s.agent,''),COALESCE(t.model,'') FROM turns t LEFT JOIN sessions s ON s.id=t.session_id WHERE t.id=?`, turnID).
		Scan(&started, &ended, &p.plan.Agent, &p.plan.Model)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("turn %s is not in this checkout's history; it can only be taken back where it was recorded", turnID)
	}
	if err != nil {
		return fmt.Errorf("reading the turn: %w", err)
	}
	if !ended.Valid {
		return fmt.Errorf("turn %s has no recorded end: it is still running or was interrupted, so its change is not fully known", turnID)
	}
	p.plan.EndedAt = ended.Int64
	err = db.QueryRow("SELECT seq FROM keyframes WHERE turn_id=? ORDER BY seq DESC LIMIT 1", turnID).Scan(&p.plan.Step)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("turn %s has no saved step, so its change is not fully known", turnID)
	}
	if err != nil {
		return fmt.Errorf("finding the turn's step: %w", err)
	}
	if p.finished, err = p.e.ManifestAt(p.plan.Step); err != nil {
		return fmt.Errorf("the files saved for turn %s cannot be read: %w", turnID, err)
	}
	var before sql.NullInt64
	if err := db.QueryRow("SELECT MAX(seq) FROM keyframes WHERE seq<?", p.plan.Step).Scan(&before); err != nil {
		return fmt.Errorf("finding the step before the turn: %w", err)
	}
	if before.Valid {
		if p.started, err = p.e.ManifestAt(before.Int64); err != nil {
			return fmt.Errorf("the files saved before turn %s cannot be read: %w", turnID, err)
		}
	}
	rows, err := db.Query(`SELECT rowid,at,path,kind,source,COALESCE(before_hash,''),COALESCE(after_hash,''),before_hash IS NOT NULL OR after_hash IS NOT NULL
		FROM ops WHERE turn_id=? AND path<>'' ORDER BY at,rowid`, turnID)
	if err != nil {
		return fmt.Errorf("reading the turn's changes: %w", err)
	}
	defer rows.Close()
	p.reported, p.contested, p.changes, p.last = map[string]bool{}, map[string]bool{}, map[string][]transition{}, map[string]opRow{}
	p.unknown = map[string]string{}
	for rows.Next() {
		var rowID, at int64
		var path, kind, source, beforeHash, afterHash string
		var content bool
		if err := rows.Scan(&rowID, &at, &path, &kind, &source, &beforeHash, &afterHash, &content); err != nil {
			return fmt.Errorf("reading the turn's changes: %w", err)
		}
		p.reported[path] = p.reported[path] || source == attribution.SourceTool
		if source == attribution.SourceUnrecorded {
			p.unknown[path] = notStored
			continue
		}
		if !content || beforeHash == afterHash {
			continue
		}
		p.contested[path] = p.contested[path] || kind == attribution.KindContested
		p.end = opRow{at, rowID}
		p.last[path] = p.end
		next := transition{before: blob.Hash(beforeHash), after: blob.Hash(afterHash)}
		if steps := p.changes[path]; len(steps) == 0 || steps[len(steps)-1] != next {
			p.changes[path] = append(p.changes[path], next)
		}
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return fmt.Errorf("reading the turn's changes: %w", err)
	}
	if rows, err = db.Query("SELECT DISTINCT path FROM ops WHERE source='"+attribution.SourceUnreported+"' AND at>=? AND at<=? ORDER BY path", started, ended.Int64); err != nil {
		return fmt.Errorf("reading changes made during the turn: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var path string
		if err := rows.Scan(&path); err != nil {
			return fmt.Errorf("reading changes made during the turn: %w", err)
		}
		p.plan.NotReported = append(p.plan.NotReported, path)
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("reading changes made during the turn: %w", err)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return fmt.Errorf("reading changes made during the turn: %w", err)
	}
	// A change that two sessions could have made is recorded in one of them.
	if rows, err = db.Query("SELECT DISTINCT path FROM ops WHERE kind='"+attribution.KindContested+"' AND at>=? AND at<=? ORDER BY path", started, ended.Int64); err != nil {
		return fmt.Errorf("reading simultaneous edits: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var path string
		if err := rows.Scan(&path); err != nil {
			return fmt.Errorf("reading simultaneous edits: %w", err)
		}
		if _, changed := p.changes[path]; p.reported[path] && !changed {
			p.unknown[path] = simultaneousEdit
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("reading simultaneous edits: %w", err)
	}
	for path := range p.unknown {
		delete(p.changes, path)
	}
	for path := range p.reported {
		_, changed := p.changes[path]
		_, wasThere := p.started[path]
		_, isThere := p.finished[path]
		if p.reported[path] && !changed && !wasThere && !isThere && p.unknown[path] == "" {
			p.unknown[path] = notCaptured
		}
	}
	return nil
}

func (p *revertPlanner) before(path string) blob.Hash { return p.changes[path][0].before }
func (p *revertPlanner) after(path string) blob.Hash {
	return p.changes[path][len(p.changes[path])-1].after
}

// renames maps new names to old ones for files the turn moved. A pair must be
// the only match for both names.
func (p *revertPlanner) renames() map[string]string {
	var created, deleted []string
	for path := range p.changes {
		switch before, after := p.before(path), p.after(path); {
		case before == "" && after != "":
			created = append(created, path)
		case before != "" && after == "":
			deleted = append(deleted, path)
		}
	}
	if len(created) == 0 || len(deleted) == 0 || len(created)*len(deleted) > 400 {
		return nil
	}
	matches := func(from, to string) bool {
		if p.before(from) == p.after(to) {
			return true
		}
		a, okA, errA := p.text(p.before(from))
		b, okB, errB := p.text(p.after(to))
		return okA && okB && errA == nil && errB == nil && revert.Similar(a, b)
	}
	uses, out := map[string]int{}, map[string]string{}
	for _, to := range created {
		var found []string
		for _, from := range deleted {
			if matches(from, to) {
				found = append(found, from)
			}
		}
		for _, from := range found {
			uses[from]++
		}
		if len(found) == 1 {
			out[to] = found[0]
		}
	}
	maps.DeleteFunc(out, func(_, from string) bool { return uses[from] != 1 })
	return out
}

func (p *revertPlanner) file(path, renamedFrom string, current, next manifest.Manifest) error {
	steps := p.changes[path]
	for i := 1; i < len(steps); i++ {
		if steps[i].before != steps[i-1].after {
			p.plan.refuse(path, "someone else edited it while this turn was running", nil)
			return nil
		}
	}
	if p.contested[path] || p.contested[renamedFrom] {
		p.plan.refuse(path, simultaneousEdit, nil)
		return nil
	}
	before, after := p.before(path), p.after(path)
	original := path
	if renamedFrom != "" {
		before, original = p.before(renamedFrom), renamedFrom
	}
	if before == after && renamedFrom == "" {
		return nil
	}
	if manifest.Excluded(path) || manifest.Excluded(original) {
		p.plan.refuse(path, "Trace no longer captures or restores this file", nil)
		return nil
	}
	file := RevertFile{Path: original, Reported: p.reported[path] || p.reported[renamedFrom]}
	if after == "" { // the turn deleted it
		file.Action = RevertRestore
		switch entry, exists := current[path]; {
		case !exists:
			if err := p.put(next, path, before); err != nil {
				p.plan.refuse(path, err.Error(), nil)
				return nil
			}
			text, _, _ := p.text(before)
			file.LinesRestored = countLines(text)
		case entry.Hash == before:
			file.Action = RevertNothing
		default:
			_, editors, _, err := p.later(path)
			if err != nil {
				return err
			}
			p.plan.refuse(path, "the turn deleted it, and a different file was created there later", editors)
			return nil
		}
		p.plan.Files = append(p.plan.Files, file)
		return nil
	}
	now, states, editors, err := p.follow(path, current)
	if err != nil {
		return err
	}
	if now != original {
		file.From = now
	}
	switch {
	case now == "" && before == "":
		file.From, file.Action = "", RevertNothing
		p.plan.Files = append(p.plan.Files, file)
		return nil
	case now == "":
		p.plan.refuse(path, "it was deleted or moved later, and where its lines went is not known", editors)
		return nil
	}
	entry := current[now]
	if renamedFrom != "" {
		if now != path {
			p.plan.refuse(path, "it was moved again later", editors)
			return nil
		}
		if _, exists := current[original]; exists {
			p.plan.refuse(original, "the turn moved it away, and a file was created there later", editors)
			return nil
		}
	}
	if before == "" { // the turn created it
		if entry.Hash != after {
			p.plan.refuse(path, "the turn created it, and later edits would be lost with it", editors)
			return nil
		}
		file.Action = RevertDelete
		text, _, _ := p.text(after)
		if file.LinesRemoved = countLines(text); file.LinesRemoved > 0 {
			file.Lines = []revert.Lines{{Start: 1, End: file.LinesRemoved}}
		}
		delete(next, now)
		p.plan.Files = append(p.plan.Files, file)
		return nil
	}
	if entry.Hash == before && renamedFrom == "" {
		file.Action = RevertNothing
		p.plan.Files = append(p.plan.Files, file)
		return nil
	}
	file.Action = RevertEdit
	if renamedFrom != "" {
		file.Action = RevertRename
		delete(next, now)
	}
	target := now
	if renamedFrom != "" {
		target = original
	}
	mode := p.modeAfter(original, path, entry)
	if entry.Hash == after && !p.isText(before, after) {
		next[target] = manifest.Entry{Hash: before, Mode: mode}
		if !p.e.Blobs.Has(before) {
			p.plan.refuse(path, "its earlier contents are no longer stored", nil)
			return nil
		}
		p.plan.Files = append(p.plan.Files, file)
		return nil
	}
	texts := make([]string, 0, 3+len(states))
	for _, hash := range append([]blob.Hash{before, after, entry.Hash}, states...) {
		text, isText, err := p.text(hash)
		if err != nil && len(texts) >= 3 {
			continue // an intermediate state only helps to place lines
		}
		if err != nil {
			p.plan.refuse(path, "its earlier contents are no longer stored", nil)
			return nil
		}
		if !isText {
			p.plan.refuse(path, "it is binary or larger than 1 MiB and was edited later", editors)
			return nil
		}
		texts = append(texts, text)
	}
	result, conflicts := revert.Invert(texts[0], texts[1], texts[3:], texts[2])
	if len(conflicts) > 0 {
		for _, conflict := range conflicts {
			p.plan.Conflicts = append(p.plan.Conflicts, RevertConflict{Path: path, Conflict: conflict, Later: editors})
		}
		return nil
	}
	hash, err := p.e.Blobs.PutBytes([]byte(result.Text))
	if err != nil {
		return fmt.Errorf("storing the corrected %s: %w", target, err)
	}
	next[target] = manifest.Entry{Hash: hash, Mode: mode}
	file.LinesRemoved, file.LinesRestored, file.Adjacent, file.Lines = result.Removed, result.Restored, result.Adjacent, result.Lines
	p.plan.Files = append(p.plan.Files, file)
	return nil
}

// put adds a stored file to next with the mode it had before the turn.
func (p *revertPlanner) put(next manifest.Manifest, path string, hash blob.Hash) error {
	if !p.e.Blobs.Has(hash) {
		return errors.New("its earlier contents are no longer stored")
	}
	entry := manifest.Entry{Hash: hash, Mode: 0644}
	if old, ok := p.started[path]; ok && old.Hash == hash {
		entry.Mode = old.Mode
	}
	next[path] = entry
	return nil
}

// modeAfter keeps the file's permissions, unless the turn itself changed them.
func (p *revertPlanner) modeAfter(original, path string, entry manifest.Entry) fs.FileMode {
	old, hadOld := p.started[original]
	left, hadNew := p.finished[path]
	if hadOld && hadNew && old.Mode != left.Mode && entry.Mode == left.Mode {
		return old.Mode
	}
	return entry.Mode
}

// follow finds a file of the turn in the current tree, through later moves.
// states are its recorded contents after the turn, oldest first.
func (p *revertPlanner) follow(path string, current manifest.Manifest) (now string, states []blob.Hash, editors []RevertEditor, err error) {
	states, editors, deletedAs, err := p.later(path)
	if err != nil {
		return "", nil, nil, err
	}
	if _, exists := current[path]; exists {
		if deletedAs != "" { // deleted and created again: the states do not connect
			return path, nil, editors, nil
		}
		return path, states, editors, nil
	}
	contents := deletedAs
	if contents == "" {
		contents = p.after(path)
		if len(states) > 0 {
			contents = states[len(states)-1]
		}
	}
	found := map[string]bool{}
	rows, err := p.e.DB.Query(`SELECT DISTINCT path FROM ops WHERE after_hash=? AND COALESCE(before_hash,'')='' AND path<>? AND (at>? OR (at=? AND rowid>?))`,
		string(contents), path, p.end.at, p.end.at, p.end.id)
	if err != nil {
		return "", nil, nil, fmt.Errorf("looking for the moved file: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var other string
		if err := rows.Scan(&other); err != nil {
			return "", nil, nil, fmt.Errorf("looking for the moved file: %w", err)
		}
		if _, exists := current[other]; exists {
			found[other] = true
		}
	}
	if err := rows.Err(); err != nil {
		return "", nil, nil, fmt.Errorf("looking for the moved file: %w", err)
	}
	for other, entry := range current { // a move Trace has not recorded yet
		if _, old := p.finished[other]; !old && entry.Hash == contents {
			found[other] = true
		}
	}
	if len(found) != 1 {
		return "", nil, editors, nil
	}
	for other := range found {
		now = other
	}
	moved, movedEditors, _, err := p.later(now)
	if err != nil {
		return "", nil, nil, err
	}
	for _, editor := range movedEditors {
		if !slices.Contains(editors, editor) {
			editors = append(editors, editor)
		}
	}
	return now, append(states, moved...), editors, nil
}

// later reads the recorded contents of path after the turn and who edited it.
// deletedAs holds the last contents when the file was deleted.
func (p *revertPlanner) later(path string) (states []blob.Hash, editors []RevertEditor, deletedAs blob.Hash, err error) {
	from, ok := p.last[path]
	if !ok {
		from = p.end
	}
	rows, err := p.e.DB.Query(`SELECT COALESCE(o.before_hash,''),COALESCE(o.after_hash,''),COALESCE(o.turn_id,''),COALESCE(s.agent,'')
		FROM ops o LEFT JOIN turns t ON t.id=o.turn_id LEFT JOIN sessions s ON s.id=t.session_id
		WHERE o.path=? AND (o.before_hash IS NOT NULL OR o.after_hash IS NOT NULL) AND (o.at>? OR (o.at=? AND o.rowid>?))
		AND COALESCE(o.turn_id,'')<>? ORDER BY o.at,o.rowid`, path, from.at, from.at, from.id, p.plan.TurnID)
	if err != nil {
		return nil, nil, "", fmt.Errorf("reading later changes: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var step transition
		if err := rows.Scan(&step.before, &step.after, &step.turnID, &step.agent); err != nil {
			return nil, nil, "", fmt.Errorf("reading later changes: %w", err)
		}
		if step.before == step.after {
			continue
		}
		if editor := (RevertEditor{TurnID: step.turnID, Agent: step.agent}); !slices.Contains(editors, editor) {
			editors = append(editors, editor)
		}
		if step.after == "" {
			deletedAs = step.before
			continue
		}
		if len(states) == 0 || states[len(states)-1] != step.after {
			states = append(states, step.after)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, nil, "", fmt.Errorf("reading later changes: %w", err)
	}
	return states, editors, deletedAs, nil
}

func (p *revertPlanner) isText(hashes ...blob.Hash) bool {
	for _, hash := range hashes {
		if _, ok, err := p.text(hash); err != nil || !ok {
			return false
		}
	}
	return true
}

// text reads stored contents. ok is false for binary and very large files.
func (p *revertPlanner) text(hash blob.Hash) (text string, ok bool, err error) {
	if hash == "" {
		return "", true, nil
	}
	r, err := p.e.Blobs.Get(hash)
	if err != nil {
		return "", false, err
	}
	defer r.Close()
	b, err := io.ReadAll(io.LimitReader(r, maxRevertTextBytes+1))
	if err != nil {
		return "", false, err
	}
	if len(b) > maxRevertTextBytes || slices.Contains(b, 0) {
		return "", false, nil
	}
	return string(b), true, nil
}

func countLines(text string) int {
	n := strings.Count(text, "\n")
	if text != "" && !strings.HasSuffix(text, "\n") {
		n++
	}
	return n
}
