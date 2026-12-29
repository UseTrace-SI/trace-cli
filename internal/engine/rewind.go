package engine

import (
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/UseTrace-SI/trace-cli/internal/attribution"
	"github.com/UseTrace-SI/trace-cli/internal/blob"
	"github.com/UseTrace-SI/trace-cli/internal/id"
	"github.com/UseTrace-SI/trace-cli/internal/manifest"
	"github.com/UseTrace-SI/trace-cli/internal/repo"
	"github.com/UseTrace-SI/trace-cli/internal/restore"
)

type RewindUndo struct {
	Step    int64
	Pending bool
}

// RewindApproval ties a preview to the exact source and destination of each
// affected file. Expected is optional when producing a preview.
type RewindApproval struct {
	Expected string
	ID       string
}

func (a *RewindApproval) check(root, ref, operation string, step int64, before, after manifest.Manifest, changed []string) error {
	if a == nil {
		return nil
	}
	type change struct {
		Path          string
		Before, After manifest.Entry
	}
	plan := struct {
		Root, Ref, Operation string
		Step                 int64
		Changes              []change
	}{Root: root, Ref: ref, Operation: operation, Step: step}
	for _, file := range changed {
		plan.Changes = append(plan.Changes, change{file, before[file], after[file]})
	}
	encoded, err := json.Marshal(plan)
	if err != nil {
		return fmt.Errorf("encoding rewind approval: %w", err)
	}
	a.ID = fmt.Sprintf("%x", sha256.Sum256(encoded))
	if a.Expected != "" && a.ID != a.Expected {
		return fmt.Errorf("rewind preview is stale; preview the operation again before applying it")
	}
	return nil
}

// UndoRewind reverts only the working-tree changes recorded by a rewind.
// Step zero selects the last rewind from this worktree's history.
func (e *Engine) UndoRewind(step int64, dryRun bool) (RewindUndo, int64, []string, error) {
	return e.UndoRewindApproved(step, dryRun, nil)
}

func (e *Engine) UndoRewindApproved(step int64, dryRun bool, approval *RewindApproval) (RewindUndo, int64, []string, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if !dryRun {
		lock, err := repo.LockRestore(e.Root)
		if err != nil {
			return RewindUndo{}, 0, nil, err
		}
		defer lock.Close()
	}
	var undo RewindUndo
	var safetyID, beforeHash string
	var targetHash, gitRef sql.NullString
	var pending sql.NullBool
	err := e.DB.QueryRow(`SELECT k.id,k.seq,k.manifest_hash,p.target_hash,p.git_ref,p.pending
		FROM keyframes k LEFT JOIN rewind_plans p ON p.safety_id=k.id
		WHERE k.tag='pre-rewind' AND (?=0 OR k.seq=?) ORDER BY k.seq DESC LIMIT 1`, step, step).
		Scan(&safetyID, &undo.Step, &beforeHash, &targetHash, &gitRef, &pending)
	if errors.Is(err, sql.ErrNoRows) {
		return undo, 0, nil, fmt.Errorf("no rewind safety step found")
	}
	if err != nil {
		return undo, 0, nil, fmt.Errorf("reading rewind plan: %w", err)
	}
	undo.Pending = pending.Bool
	if !targetHash.Valid {
		return undo, 0, nil, fmt.Errorf("rewind step %d predates scoped undo; use trace rewind %d --dry-run to preview its full safety keyframe", undo.Step, undo.Step)
	}
	ref, err := e.rewindRef()
	if err != nil {
		return undo, 0, nil, err
	}
	if ref != gitRef.String {
		return undo, 0, nil, fmt.Errorf("rewind step %d belongs to Git ref %q; current ref is %q", undo.Step, gitRef.String, ref)
	}
	before, err := manifest.Load(blob.Hash(beforeHash), e.Blobs)
	if err != nil {
		return undo, 0, nil, fmt.Errorf("reading rewind safety keyframe: %w", err)
	}
	after, err := manifest.Load(blob.Hash(targetHash.String), e.Blobs)
	if err != nil {
		return undo, 0, nil, fmt.Errorf("reading rewind target: %w", err)
	}
	current, err := e.rewindTree(dryRun)
	if err != nil {
		return undo, 0, nil, err
	}
	next, changed, err := undoRewindPaths(current, before, after)
	if err != nil {
		return undo, 0, nil, err
	}
	if unsaved := uncapturedTargets(e.Root, current, changed); len(unsaved) > 0 {
		return undo, 0, nil, fmt.Errorf("undo would replace uncaptured paths %q", unsaved)
	}
	if err := restore.CheckPaths(next, e.Root, changed); err != nil {
		return undo, 0, nil, err
	}
	if err := approval.check(e.Root, ref, "undo:"+safetyID, undo.Step, current, next, changed); err != nil {
		return undo, 0, nil, err
	}
	if dryRun {
		return undo, 0, changed, nil
	}
	if len(changed) == 0 {
		if _, err := e.DB.Exec("UPDATE rewind_plans SET pending=0 WHERE safety_id=?", safetyID); err != nil {
			return undo, 0, nil, fmt.Errorf("settling rewind plan: %w", err)
		}
		return undo, 0, changed, nil
	}
	safety, changed, err := e.applyRewind(current, next, changed, ref, safetyID)
	return undo, safety, changed, err
}

// rewindTree stores a safety copy only when the restore can take place.
func (e *Engine) rewindTree(preview bool) (manifest.Manifest, error) {
	if preview {
		files, _, err := manifest.Inspect(e.Root)
		return files, err
	}
	return manifest.Scan(e.Root, nil, e.Blobs)
}

// keepsPermissions says whether files here keep the permission bits they are
// given. Windows keeps only whether a file can be written.
var keepsPermissions = runtime.GOOS != "windows"

// storedEntry returns entry as this computer's file system can hold it, so
// history recorded elsewhere compares equal to the files restored from it.
func storedEntry(entry manifest.Entry) manifest.Entry {
	if keepsPermissions || entry == (manifest.Entry{}) {
		return entry
	}
	mode := fs.FileMode(0444)
	if entry.Mode&0200 != 0 {
		mode = 0666
	}
	entry.Mode = entry.Mode&^0777 | mode
	return entry
}

func undoRewindPaths(current, before, after manifest.Manifest) (manifest.Manifest, []string, error) {
	next := maps.Clone(current)
	var changed, conflicts []string
	for _, file := range restore.Plan(before, after) {
		old, exists := before[file]
		now := storedEntry(current[file])
		switch now {
		case storedEntry(old):
			continue // already restored, or the rewind never reached this path
		case storedEntry(after[file]):
			if exists {
				next[file] = old
			} else {
				delete(next, file)
			}
			changed = append(changed, file)
		default:
			conflicts = append(conflicts, file)
		}
	}
	if len(conflicts) > 0 {
		return nil, nil, fmt.Errorf("undo would overwrite edits made after the rewind at %q", conflicts)
	}
	for file := range next {
		for parent := path.Dir(file); parent != "." && parent != "/"; parent = path.Dir(parent) {
			if _, replaced := next[parent]; replaced {
				return nil, nil, fmt.Errorf("undo would replace directory %q containing %q", parent, file)
			}
		}
	}
	return next, changed, nil
}

// A branch ref distinguishes checkouts at the same commit. For detached
// checkouts the commit itself identifies where the rewind applies.
func (e *Engine) rewindRef() (string, error) {
	out, err := exec.Command("git", "-C", e.Root, "symbolic-ref", "--quiet", "HEAD").Output()
	if err == nil {
		return strings.TrimSpace(string(out)), nil
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 1 {
		if head := e.head(); head != "" {
			return head, nil
		}
	}
	return "", fmt.Errorf("reading Git ref for rewind: %w", err)
}

func (e *Engine) applyRewind(current, target manifest.Manifest, changed []string, expectedRef, recoveredID string) (int64, []string, error) {
	ref, err := e.rewindRef()
	if err != nil {
		return 0, nil, err
	}
	if expectedRef != "" && expectedRef != ref {
		return 0, nil, fmt.Errorf("current Git ref changed while preparing rewind")
	}
	before, err := current.Save(e.Blobs)
	if err != nil {
		return 0, nil, err
	}
	after, err := target.Save(e.Blobs)
	if err != nil {
		return 0, nil, err
	}
	safetyID, err := id.New()
	if err != nil {
		return 0, nil, err
	}
	// The worktree lock covers this directory. A process killed during a
	// write leaves staging in Trace's private state instead of the source tree.
	staging := filepath.Join(repo.TraceDir(e.Root), "rewind-stage")
	if err := os.RemoveAll(staging); err != nil {
		return 0, nil, fmt.Errorf("clearing previous rewind staging: %w", err)
	}
	if err := os.Mkdir(staging, 0700); err != nil {
		return 0, nil, fmt.Errorf("creating rewind staging: %w", err)
	}
	defer os.RemoveAll(staging)
	safetyStep, err := e.saveRewindPlan(safetyID, ref, before, after)
	if err != nil {
		return 0, nil, err
	}
	changed, err = restore.ApplyPlannedInStage(target, e.Root, changed, e.Blobs, staging)
	if err != nil {
		return safetyStep, nil, err
	}
	if err := e.finishRewindPlan(target, after, safetyID, recoveredID); err != nil {
		return safetyStep, changed, err
	}
	if err := os.WriteFile(filepath.Join(repo.TraceDir(e.Root), "force-scan"), []byte("1\n"), 0600); err != nil {
		return safetyStep, changed, fmt.Errorf("marking full scan after rewind: %w", err)
	}
	return safetyStep, changed, nil
}

func (e *Engine) saveRewindPlan(safetyID, ref string, before, after blob.Hash) (int64, error) {
	gitHead := e.head()
	tx, err := e.DB.Begin()
	if err != nil {
		return 0, fmt.Errorf("starting rewind plan: %w", err)
	}
	defer tx.Rollback()
	var seq int64
	if err := tx.QueryRow(`INSERT INTO keyframes(id,seq,manifest_hash,git_head,tag,created_at)
		SELECT ?,COALESCE(MAX(seq),0)+1,?,?,'pre-rewind',? FROM keyframes RETURNING seq`,
		safetyID, before, gitHead, time.Now().UnixMilli()).Scan(&seq); err != nil {
		return 0, fmt.Errorf("saving safety keyframe: %w", err)
	}
	if _, err := tx.Exec("INSERT INTO rewind_plans(safety_id,target_hash,git_ref,pending) VALUES(?,?,?,1)", safetyID, after, ref); err != nil {
		return 0, fmt.Errorf("saving rewind plan: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("committing rewind plan: %w", err)
	}
	return seq, nil
}

func (e *Engine) finishRewindPlan(target manifest.Manifest, after blob.Hash, safetyID, recoveredID string) error {
	restoredID, err := id.New()
	if err != nil {
		return err
	}
	opID, err := id.New()
	if err != nil {
		return err
	}
	changes, err := e.prepareManifestChanges(target, nil)
	if err != nil {
		return err
	}
	gitHead := e.head()
	tx, err := e.DB.Begin()
	if err != nil {
		return fmt.Errorf("starting rewind completion: %w", err)
	}
	defer tx.Rollback()
	now := time.Now().UnixMilli()
	for i := range changes {
		changes[i].at = now
	}
	if err := e.writeSeenChanges(tx, changes, attribution.SourceWatcher); err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT INTO keyframes(id,seq,manifest_hash,git_head,tag,created_at)
		SELECT ?,COALESCE(MAX(seq),0)+1,?,?,'rewind',? FROM keyframes`, restoredID, after, gitHead, now); err != nil {
		return fmt.Errorf("saving rewind keyframe: %w", err)
	}
	if _, err := tx.Exec("INSERT INTO ops(id,path,kind,source,at) VALUES(?,'','rewind','user',?)", opID, now); err != nil {
		return fmt.Errorf("recording rewind: %w", err)
	}
	if _, err := tx.Exec("UPDATE rewind_plans SET pending=0 WHERE safety_id IN (?,?)", safetyID, recoveredID); err != nil {
		return fmt.Errorf("settling rewind plan: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("committing rewind completion: %w", err)
	}
	e.current = target
	return nil
}
