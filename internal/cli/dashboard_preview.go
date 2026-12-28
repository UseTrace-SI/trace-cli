package cli

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"

	"github.com/UseTrace-SI/trace-cli/internal/engine"
	"github.com/UseTrace-SI/trace-cli/internal/revert"
	"github.com/UseTrace-SI/trace-cli/internal/review"
	"github.com/UseTrace-SI/trace-cli/internal/textutil"
)

// A display-only projection. The real plan contains other path names,
// original blob references and an approval ID. These stay in the CLI.
type dashboardRevert struct {
	Status        string            `json:"status"`
	Action        string            `json:"action,omitempty"`
	Removed       int               `json:"removed"`
	Restored      int               `json:"restored"`
	Adjacent      bool              `json:"adjacent,omitempty"`
	Inferred      bool              `json:"inferred,omitempty"`
	ModeChanged   bool              `json:"mode_changed,omitempty"`
	Conflicts     []revert.Conflict `json:"conflicts,omitempty"`
	MoreConflicts bool              `json:"more_conflicts,omitempty"`
	Patch         string            `json:"patch,omitempty"`
	Partial       bool              `json:"partial,omitempty"`
	Command       string            `json:"command,omitempty"`
}

func dashboardPreview(w http.ResponseWriter, r *http.Request, e *engine.Engine, path string, step int64, version, token string) {
	ctx := r.Context()
	var turn string
	err := e.DB.QueryRowContext(ctx, "SELECT t.id"+dashboardEdits+
		" AND k.seq=? AND o.path=? AND t.ended_at IS NOT NULL LIMIT 1", step, path).Scan(&turn)
	if err != nil || turn == "" {
		http.Error(w, "no completed edit here", http.StatusNotFound)
		return
	}

	// Do not swap the shared engine's blob store, even briefly. The planner
	// reads the working tree and may write both draft and proposed blobs.
	scratch, err := e.Blobs.Scratch()
	if err != nil {
		http.Error(w, "could not prepare the preview", http.StatusInternalServerError)
		return
	}
	defer os.RemoveAll(scratch.Dir())
	local := &engine.Engine{Root: e.Root, DB: e.DB, Blobs: scratch, Redactor: e.Redactor}
	plan, err := local.PreviewRevert(turn, []string{path})
	if err != nil || plan.Step != step {
		http.Error(w, "could not plan this edit", http.StatusUnprocessableEntity)
		return
	}
	if _, ok := dashboardRecordedFile(ctx, e, path); !ok || dashboardVersion(token, path, string(plan.Current[path].Hash)) != version {
		http.Error(w, "reload the working file", http.StatusConflict)
		return
	}
	result, err := displayDashboardRevert(ctx, local, plan, path)
	if err != nil {
		http.Error(w, "this edit requires terminal review", http.StatusUnprocessableEntity)
		return
	}
	writeDashboardJSON(w, result)
}

// Only simple, portable filenames can enter a copyable command. Neither
// commands from history nor an apply command are offered in the browser.
var dashboardCommandPath = textutil.LazyMatcher(`^[a-zA-Z0-9._/ -]+$`)

func displayDashboardRevert(ctx context.Context, e *engine.Engine, plan *engine.RevertPlan, path string) (dashboardRevert, error) {
	out := dashboardRevert{Status: "nothing"}
	if dashboardCommandPath(path) {
		arg := path
		if strings.Contains(path, " ") {
			arg = `"` + path + `"`
		}
		out.Command = fmt.Sprintf("trace revert %d --file=%s --preview", plan.Step, arg)
	}
	// Even a file-scoped revert can involve two paths after a rename.
	// Never show a second path or a partial representation of that action.
	unsupported := errors.New("not a single-file text edit")
	for _, c := range plan.Conflicts {
		if c.Path != path {
			return out, unsupported
		}
		if len(out.Conflicts) == 5 {
			out.MoreConflicts = true
			break
		}
		out.Conflicts = append(out.Conflicts, c.Conflict)
	}
	if len(out.Conflicts) != 0 {
		out.Status = "conflict"
		return out, nil
	}
	if len(plan.Changed) == 0 {
		return out, nil
	}
	if len(plan.Changed) != 1 || plan.Changed[0] != path || len(plan.Files) != 1 ||
		plan.Files[0].Path != path || plan.Files[0].From != "" {
		return out, unsupported
	}
	f := plan.Files[0]
	out.Status, out.Action = "clean", f.Action
	out.Removed, out.Restored = f.LinesRemoved, f.LinesRestored
	out.Adjacent, out.Inferred = f.Adjacent, !f.Reported
	before, after := plan.Current[path], plan.Next[path]
	out.ModeChanged = before.Hash != "" && after.Hash != "" && before.Mode != after.Mode
	if before.Hash == after.Hash {
		return out, nil
	}
	old, truncated, err := blobTextLimited(e.Blobs, before.Hash)
	if err != nil || truncated || !dashboardText(old) {
		return out, unsupported
	}
	next, truncated, err := blobTextLimited(e.Blobs, after.Hash)
	if err != nil || truncated || !dashboardText(next) {
		return out, unsupported
	}
	if old == next { // creation or deletion of an empty file
		return out, nil
	}
	// Use the CLI patch for coordinates, never for display. Even the hunk
	// headers can contain private context from outside the changed lines.
	raw, err := revertPatch(ctx, e.Blobs, plan)
	if err != nil {
		return out, err
	}
	header, _, _, err := review.SectionPatchHeader(raw)
	if err != nil {
		return out, err
	}
	parts, err := review.SplitReviewPatch(raw[len(header):], "", old, next, e.Redactor.LineText(old), e.Redactor.LineText(next))
	if err != nil {
		return out, err
	}
	var patch strings.Builder
	for _, part := range parts {
		if part.Patch == "" || patch.Len()+len(part.Patch) > review.MaxReviewSectionBytes {
			out.Partial = true
			break
		}
		patch.WriteString(part.Patch)
	}
	out.Patch = textutil.Printable(patch.String())
	return out, nil
}
