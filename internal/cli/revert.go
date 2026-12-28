package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/UseTrace-SI/trace-cli/internal/attribution"
	"github.com/UseTrace-SI/trace-cli/internal/blob"
	"github.com/UseTrace-SI/trace-cli/internal/engine"
	"github.com/UseTrace-SI/trace-cli/internal/gitx"
	"github.com/UseTrace-SI/trace-cli/internal/manifest"
	"github.com/UseTrace-SI/trace-cli/internal/oplog"
	"github.com/UseTrace-SI/trace-cli/internal/restore"
	"github.com/spf13/cobra"
)

type revertOptions struct {
	turn, rev, branch, expectPlan string
	files                         []string
	preview, worktree, apply      bool
}

type revertReport struct {
	*engine.RevertPlan
	Turn string `json:"turn"`
	// Status is clean, conflict or nothing.
	Status string `json:"status"`
	// Target says which files were used: "working tree" or a commit.
	Target     string `json:"target"`
	Applied    bool   `json:"applied"`
	Worktree   string `json:"worktree,omitempty"`
	Branch     string `json:"branch,omitempty"`
	Commit     string `json:"commit,omitempty"`
	SafetyStep int64  `json:"safety_step,omitempty"`
	Patch      string `json:"patch"`
	// Affected is the code that changes, with who uses it and the tests that
	// can reach it, as Trace Graph sees them. It is not there after --apply,
	// which changes the files the graph was asked about.
	Affected        []usedCode `json:"affected,omitempty"`
	AffectedProblem string     `json:"affected_problem,omitempty"`
	NotAnalyzed     []string   `json:"not_analyzed,omitempty"`
}

// revertExit makes a refused reversal exit 2 without a second message.
type revertExit struct{}

func (revertExit) Error() string { return "the turn was not taken back" }

func revertCommand(repoPath *string, jsonOutput *bool) *cobra.Command {
	var o revertOptions
	cmd := &cobra.Command{
		Use:   "revert <step|turn>",
		Short: "Take back what one turn changed and keep all later work",
		Long: `Revert removes the change one agent turn made, and nothing else. Later edits
by you or another agent stay. It refuses when later edits changed the same
lines, when identical lines make the place unclear, and when the turn was not
fully recorded.

Without a mode it only shows what would change. --worktree makes the change in
a new worktree, where you can run your tests. --apply makes it in this working
tree and needs the plan ID of a preview; it fails if anything the preview used
has changed since. Neither touches the Git index or a branch.

--rev uses the files of a commit instead of the working tree. --branch commits
the result on a new branch in a new worktree, for a pull request. Nothing is
pushed.

With Trace Graph installed, the preview also names the code that changes, who
uses it and the tests that can reach it.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			if len(args) == 1 {
				if o.turn != "" {
					return errors.New("name the turn once, as an argument or with --turn")
				}
				o.turn = args[0]
			}
			return runRevert(c, *repoPath, *jsonOutput, o)
		},
	}
	cmd.Flags().StringVar(&o.turn, "turn", "", "the turn, as a step number, an ID or a trace://turn/ reference")
	cmd.Flags().StringArrayVar(&o.files, "file", nil, "take back only this file of the turn (repeatable)")
	cmd.Flags().BoolVar(&o.preview, "preview", false, "show what would change (the default)")
	cmd.Flags().BoolVar(&o.worktree, "worktree", false, "make the change in a new worktree beside this one")
	cmd.Flags().BoolVar(&o.apply, "apply", false, "make the change in this working tree; needs --expect-plan")
	cmd.Flags().StringVar(&o.expectPlan, "expect-plan", "", "plan ID printed by the preview")
	cmd.Flags().StringVar(&o.rev, "rev", "", "use the files of this commit instead of the working tree")
	cmd.Flags().StringVar(&o.branch, "branch", "", "commit the change on this new branch in a new worktree (uses HEAD unless --rev is set)")
	cmd.MarkFlagsMutuallyExclusive("preview", "worktree", "apply", "branch")
	cmd.MarkFlagsMutuallyExclusive("apply", "rev")
	return cmd
}

func runRevert(c *cobra.Command, repoPath string, jsonOutput bool, o revertOptions) error {
	if o.turn == "" {
		return errors.New("name the turn to take back; trace why FILE:LINE and trace log show them")
	}
	if o.apply && o.expectPlan == "" {
		return errors.New("--apply needs --expect-plan ID; run trace revert without --apply to see the change and its ID")
	}
	if o.expectPlan != "" && !o.apply {
		return errors.New("--expect-plan is for --apply")
	}
	root, err := initializedRoot(repoPath)
	if err != nil {
		return err
	}
	preview := !o.apply && !o.worktree && o.branch == ""
	open := engine.Open
	if preview {
		open = engine.OpenReadOnly
	}
	e, err := open(root)
	if err != nil {
		return err
	}
	defer e.Close()
	ctx := c.Context()
	step, err := stepArg(ctx, e, o.turn)
	if err != nil {
		return err
	}
	var turnID string
	if err := e.DB.QueryRowContext(ctx, "SELECT COALESCE(turn_id,'') FROM keyframes WHERE seq=?", step).Scan(&turnID); err != nil {
		return engine.StepError(step, err)
	}
	if turnID == "" {
		return fmt.Errorf("step %d was not recorded by an agent turn", step)
	}
	for i, file := range o.files {
		if o.files[i], err = attribution.ResolvePath(root, file); err != nil {
			return err
		}
	}
	r := revertReport{Turn: attribution.TurnURL(turnID), Target: "working tree"}
	if o.branch != "" && o.rev == "" {
		o.rev = "HEAD"
	}
	if o.rev != "" {
		if o.rev, err = gitx.RevParse(root, o.rev+"^{commit}"); err != nil {
			return err
		}
		r.Target = o.rev
	}
	if preview {
		// Computing the merge and its patch requires both draft and proposed
		// contents. Only an explicit restore may save them in this history.
		scratch, err := e.Blobs.Scratch()
		if err != nil {
			return err
		}
		defer os.RemoveAll(scratch.Dir())
		e.Blobs = scratch
	}
	switch {
	case o.apply:
		r.RevertPlan, r.SafetyStep, err = e.ApplyRevert(turnID, o.files, o.expectPlan)
		if err != nil && !errors.Is(err, engine.ErrRevertConflict) {
			return err
		}
		r.Applied = r.SafetyStep > 0
		if r.Applied {
			if _, err := oplog.Record(ctx, e.DB.DB, oplog.Input{Command: "revert", Kind: "rewind", Summary: fmt.Sprintf("took back turn %s (safety step %d)", turnID, r.SafetyStep),
				Reversible: true, Recipe: oplog.Recipe{Type: oplog.RecipeRewind, SafetyStep: r.SafetyStep}}); err != nil {
				return err
			}
		}
	case o.worktree || o.branch != "":
		if err := revertInWorktree(ctx, e, root, turnID, step, o, &r); err != nil {
			return err
		}
	case o.rev != "":
		dir, err := os.MkdirTemp("", "trace-revert-")
		if err != nil {
			return fmt.Errorf("creating a temporary directory: %w", err)
		}
		defer os.RemoveAll(dir)
		checkout := filepath.Join(dir, "checkout")
		if err := gitx.CloneAt(ctx, root, o.rev, checkout); err != nil {
			return err
		}
		if r.RevertPlan, err = planRevertIn(e, checkout, turnID, o.files); err != nil {
			return err
		}
	default:
		if r.RevertPlan, err = e.PreviewRevert(turnID, o.files); err != nil {
			return err
		}
	}
	r.Status = "clean"
	if len(r.Conflicts) > 0 {
		r.Status = "conflict"
	} else if len(r.Changed) == 0 {
		r.Status = "nothing"
	}
	if r.Patch, err = revertPatch(ctx, e.Blobs, r.RevertPlan); err != nil {
		return err
	}
	if r.Status == "clean" && !o.apply {
		if err := r.addAffected(ctx, root, o.rev); err != nil {
			return err
		}
	}
	if jsonOutput {
		enc := json.NewEncoder(c.OutOrStdout())
		enc.SetEscapeHTML(false)
		err = enc.Encode(r)
	} else {
		_, err = io.WriteString(c.OutOrStdout(), renderRevert(r, o))
	}
	if err == nil && r.Status == "conflict" {
		return revertExit{}
	}
	return err
}

func planRevertIn(e *engine.Engine, dir, turnID string, files []string) (*engine.RevertPlan, error) {
	current, err := manifest.Scan(dir, nil, e.Blobs)
	if err != nil {
		return nil, err
	}
	return e.PlanRevert(turnID, files, current)
}

// revertInWorktree makes the change in a new worktree beside root. It holds
// the same files as root, unsaved work included, or those of o.rev.
func revertInWorktree(ctx context.Context, e *engine.Engine, root, turnID string, step int64, o revertOptions, r *revertReport) error {
	rev := o.rev
	if rev == "" {
		// Refuse before creating anything.
		plan, err := e.PreviewRevert(turnID, o.files)
		if r.RevertPlan = plan; err != nil || len(plan.Conflicts) > 0 || len(plan.Changed) == 0 {
			return err
		}
		rev = "HEAD"
	}
	path := filepath.Join(filepath.Dir(root), fmt.Sprintf("%s-revert-%d", filepath.Base(root), step))
	if _, err := os.Lstat(path); err == nil {
		return fmt.Errorf("%s already exists; remove it with git worktree remove, or use what is there", path)
	} else if !os.IsNotExist(err) {
		return err
	}
	if o.branch != "" {
		if out, err := gitIn(ctx, root, "check-ref-format", "--branch", o.branch); err != nil {
			return fmt.Errorf("%q is not a valid branch name: %s", o.branch, out)
		}
		if _, err := gitx.RevParse(root, "refs/heads/"+o.branch); err == nil {
			return fmt.Errorf("branch %s already exists", o.branch)
		}
	}
	if out, err := gitIn(ctx, root, "-c", "core.hooksPath="+os.DevNull, "worktree", "add", "--detach", path, rev); err != nil {
		return fmt.Errorf("creating a worktree: %s: %w", out, err)
	}
	keep := false
	defer func() {
		if !keep {
			if out, err := gitIn(context.WithoutCancel(ctx), root, "worktree", "remove", "--force", path); err != nil {
				fmt.Fprintf(os.Stderr, "trace: removing the unfinished worktree %s: %s\n", path, out)
			}
		}
	}()
	if o.rev == "" {
		if _, err := restore.Apply(r.Current, path, nil, e.Blobs); err != nil {
			return fmt.Errorf("copying the working tree: %w", err)
		}
	}
	id := ""
	if r.RevertPlan != nil {
		id = r.ID
	}
	plan, err := planRevertIn(e, path, turnID, o.files)
	if err != nil {
		return err
	}
	plan.ID = id
	if r.RevertPlan = plan; len(plan.Conflicts) > 0 || len(plan.Changed) == 0 {
		return nil
	}
	if _, err := restore.ApplyPlanned(plan.Next, path, plan.Changed, e.Blobs); err != nil {
		return fmt.Errorf("writing the change: %w", err)
	}
	if o.branch != "" {
		message := fmt.Sprintf("Take back part of an earlier change\n\nRemoves what turn %s changed. Later work is kept.", r.Turn)
		for _, args := range [][]string{
			{"switch", "--quiet", "-c", o.branch},
			append([]string{"add", "--all", "--"}, plan.Changed...),
			{"commit", "--quiet", "-m", message},
		} {
			if out, err := gitIn(ctx, path, args...); err != nil {
				if args[0] != "switch" {
					_, _ = gitIn(ctx, path, "switch", "--quiet", "--detach")
					_, _ = gitIn(ctx, root, "branch", "--quiet", "-D", o.branch)
				}
				return fmt.Errorf("git %s: %s: %w", args[0], out, err)
			}
		}
		if r.Commit, err = gitx.Head(path); err != nil {
			return err
		}
		r.Branch = o.branch
	}
	keep, r.Applied, r.Worktree = true, true, path
	return nil
}

func gitIn(ctx context.Context, dir string, args ...string) (string, error) {
	out, err := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...).CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

// revertPatch is the exact change as a patch that git apply accepts.
func revertPatch(ctx context.Context, blobs *blob.Store, plan *engine.RevertPlan) (string, error) {
	if len(plan.Changed) == 0 {
		return "", nil
	}
	dir, err := os.MkdirTemp("", "trace-patch-")
	if err != nil {
		return "", fmt.Errorf("creating a temporary directory: %w", err)
	}
	defer os.RemoveAll(dir)
	for name, tree := range map[string]manifest.Manifest{"a": plan.Current, "b": plan.Next} {
		if err := os.Mkdir(filepath.Join(dir, name), 0700); err != nil {
			return "", err
		}
		files := manifest.Manifest{}
		for _, path := range plan.Changed {
			if entry, ok := tree[path]; ok {
				files[path] = entry
			}
		}
		if _, err := restore.ApplyPlanned(files, filepath.Join(dir, name), restore.Plan(nil, files), blobs); err != nil {
			return "", fmt.Errorf("writing the patch: %w", err)
		}
		// Restore tracks directories it created in .trace/created-dirs.json.
		// Git compares these two private temporary trees in their entirety.
		// Keep the bookkeeping out of both sides, including when a nested
		// file exists on only one side of the patch.
		if err := os.RemoveAll(filepath.Join(dir, name, ".trace")); err != nil {
			return "", fmt.Errorf("clearing temporary patch metadata: %w", err)
		}
	}
	cmd := exec.CommandContext(ctx, "git", "diff", "--no-index", "--no-color", "--no-ext-diff", "--no-textconv", "--no-renames", "--binary", "--no-prefix", "a", "b")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1", "GIT_CEILING_DIRECTORIES="+filepath.Dir(dir))
	out, err := cmd.Output()
	var exit *exec.ExitError
	if err != nil && (!errors.As(err, &exit) || exit.ExitCode() != 1) {
		return "", fmt.Errorf("writing the patch: %w", err)
	}
	return string(out), nil
}

func renderRevert(r revertReport, o revertOptions) string {
	var s strings.Builder
	who := r.Agent
	if r.Model != "" {
		who += " (" + r.Model + ")"
	}
	fmt.Fprintf(&s, "Step %d by %s, %s\nTurn: %s\n", r.Step, who, time.UnixMilli(r.EndedAt).Format("2006-01-02 15:04"), r.Turn)
	target := r.Target
	if o.rev != "" {
		target = "commit " + shortSHA(target)
	}
	if r.Status == "conflict" {
		fmt.Fprintf(&s, "\nNot taken back. Nothing was changed in the %s.\n", target)
		for _, c := range r.Conflicts {
			where := c.Path
			switch {
			case c.End > c.Start:
				where = fmt.Sprintf("%s, lines %d-%d", c.Path, c.Start, c.End)
			case c.Start > 0:
				where = fmt.Sprintf("%s, line %d", c.Path, c.Start)
			}
			fmt.Fprintf(&s, "  %s: %s\n", where, c.Reason)
			for _, editor := range c.Later {
				if editor.TurnID == "" {
					fmt.Fprintf(&s, "    edited later, outside a recorded agent turn\n")
				} else {
					fmt.Fprintf(&s, "    edited later by %s, %s\n", editor.Agent, attribution.TurnURL(editor.TurnID))
				}
			}
		}
		if slices.ContainsFunc(r.Conflicts, func(c engine.RevertConflict) bool { return c.Start > 0 }) {
			s.WriteString("Line numbers are those of the file as the turn left it.\n")
		}
		if len(r.Files) > 0 {
			s.WriteString("These files can be taken back on their own with --file:\n")
			for _, f := range r.Files {
				fmt.Fprintf(&s, "  %s\n", f.Path)
			}
		}
		return s.String()
	}
	if r.Status == "nothing" {
		fmt.Fprintf(&s, "\nNothing to take back: the %s no longer holds this turn's change.\n", target)
		return s.String()
	}
	s.WriteString("\n")
	guessed, adjacent := false, false
	for _, f := range r.Files {
		detail := map[string]string{
			engine.RevertDelete:  "delete, the turn created it",
			engine.RevertRestore: "restore, the turn deleted it",
			engine.RevertRename:  "move back from " + f.From,
			engine.RevertNothing: "no longer holds the change",
			engine.RevertEdit:    "edit",
		}[f.Action]
		path := f.Path
		if f.Action == engine.RevertEdit && f.From != "" {
			path = f.From + " (was " + f.Path + ")"
		}
		fmt.Fprintf(&s, "  %s: %s (-%d +%d lines)", path, detail, f.LinesRemoved, f.LinesRestored)
		if !f.Reported {
			guessed = true
			s.WriteString(" [1]")
		}
		if f.Adjacent {
			adjacent = true
			s.WriteString(" [2]")
		}
		s.WriteString("\n")
	}
	if guessed {
		s.WriteString("[1] No tool call named this file. It changed while the turn ran, for example through a command.\n")
	}
	if adjacent {
		s.WriteString("[2] A later edit is right next to this change. Read the result there.\n")
	}
	if len(r.NotReported) > 0 {
		s.WriteString("Left alone, because no tool call of the agent accounts for the change:\n")
		for _, path := range r.NotReported {
			fmt.Fprintf(&s, "  %s\n", path)
		}
	}
	fmt.Fprintf(&s, "\n%s", r.Patch)
	r.renderAffected(&s)
	switch {
	case r.Branch != "":
		fmt.Fprintf(&s, "\nCommitted %s on %s in %s\nTest it there. To propose it:\n  git push -u origin %s\n  gh pr create --head %s\n", shortSHA(r.Commit), r.Branch, r.Worktree, r.Branch, r.Branch)
	case r.Worktree != "":
		fmt.Fprintf(&s, "\nMade the change in %s\nTest it there. Your working tree is unchanged.\n", r.Worktree)
		if r.ID != "" {
			fmt.Fprintf(&s, "To make it here too: trace revert %d%s --apply --expect-plan %s\n", r.Step, fileFlags(o.files), r.ID)
		}
	case r.Applied:
		fmt.Fprintf(&s, "\nTaken back. Staged changes were left as they are.\nUndo with: trace rewind --undo %d\n", r.SafetyStep)
	case r.ID != "":
		fmt.Fprintf(&s, "\nPreview only, nothing was changed.\nTest it in a new worktree: trace revert %d%s --worktree\nMake it here:              trace revert %d%s --apply --expect-plan %s\n",
			r.Step, fileFlags(o.files), r.Step, fileFlags(o.files), r.ID)
	default:
		fmt.Fprintf(&s, "\nPreview of %s only, nothing was changed.\n", target)
	}
	return s.String()
}

func fileFlags(files []string) string {
	var s strings.Builder
	for _, file := range files {
		s.WriteString(" --file " + shellQuote(file))
	}
	return s.String()
}
