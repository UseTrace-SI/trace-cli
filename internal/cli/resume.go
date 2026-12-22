package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/UseTrace-SI/trace-cli/internal/engine"
	"github.com/UseTrace-SI/trace-cli/internal/manifest"
	"github.com/spf13/cobra"
)

// contextPlaceholder stands for the handoff text in printed commands.
const contextPlaceholder = "<handoff context>"

type resumeOptions struct {
	agent    string
	noLaunch bool
	noRewind bool
	rewind   bool
	preview  bool
	fork     bool
	name     string
	maxBytes int
	step     bool
	session  bool
}

func resumeCommand(repoPath *string, jsonOutput *bool) *cobra.Command {
	var o resumeOptions
	cmd := &cobra.Command{
		Use:   "resume <step|session>",
		Short: "Continue a recorded session, in the same or another agent",
		Long: `Resume starts an agent with a redacted, size-capped handoff: the original
goal, the turns, the files changed with line counts, recorded checks, the last
response and its open items. The handoff is also written to .trace/context.md.

Naming a step rewinds the working tree to it, which can be undone. Naming a
session continues from its latest step; if files changed after that step they
are kept, and the agent is told which. --rewind goes back to the step anyway,
--no-rewind always keeps the tree, and --fork uses a new worktree.

--preview shows the plan and the handoff and changes nothing. --no-launch
prepares the tree but does not start the agent. A number is a step; when it
also starts a session ID, pass --step or --session.`,
		Args: cobra.ExactArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			return runResume(c, *repoPath, *jsonOutput, args[0], o)
		},
	}
	cmd.Flags().StringVar(&o.agent, "agent", "", "agent to launch (default: the session's agent when it can be launched, else claude-code)")
	cmd.Flags().BoolVar(&o.noLaunch, "no-launch", false, "prepare the tree and print the handoff without starting the agent")
	cmd.Flags().BoolVar(&o.preview, "preview", false, "show the plan and the handoff and change nothing")
	cmd.Flags().BoolVar(&o.rewind, "rewind", false, "go back to the step even if files changed after it")
	cmd.Flags().BoolVar(&o.step, "step", false, "read the argument as a step number")
	cmd.Flags().BoolVar(&o.session, "session", false, "read the argument as a session ID, prefix or agent session ID")
	cmd.Flags().BoolVar(&o.noRewind, "no-rewind", false, "keep the working tree as it is")
	cmd.Flags().BoolVar(&o.fork, "fork", false, "restore the step into a new worktree instead of rewinding")
	cmd.Flags().StringVar(&o.name, "name", "", "fork suffix (with --fork)")
	cmd.Flags().IntVar(&o.maxBytes, "max-context-bytes", engine.DefaultHandoffBytes, fmt.Sprintf("cap on the handoff context size (%d to %d)", engine.MinHandoffBytes, engine.MaxHandoffBytes))
	return cmd
}

func runResume(c *cobra.Command, repoPath string, jsonOutput bool, target string, o resumeOptions) error {
	if o.fork && o.noRewind {
		return fmt.Errorf("--fork and --no-rewind cannot be combined")
	}
	if o.rewind && (o.fork || o.noRewind) {
		return fmt.Errorf("--rewind cannot be combined with --fork or --no-rewind")
	}
	if o.preview {
		o.noLaunch = true
	}
	if o.name != "" && (!o.fork || !safeName.MatchString(o.name)) {
		return fmt.Errorf("invalid fork name (--name needs --fork and letters, digits, - or _)")
	}
	if o.maxBytes < engine.MinHandoffBytes || o.maxBytes > engine.MaxHandoffBytes {
		return fmt.Errorf("--max-context-bytes must be between %d and %d", engine.MinHandoffBytes, engine.MaxHandoffBytes)
	}
	if o.step && o.session {
		return fmt.Errorf("--step and --session cannot be combined")
	}
	kind := engine.ResumeAuto
	if o.step {
		kind = engine.ResumeStep
	} else if o.session {
		kind = engine.ResumeSession
	}
	root, err := initializedRoot(repoPath)
	if err != nil {
		return err
	}
	e, err := engine.Open(root)
	if err != nil {
		return err
	}
	defer e.Close()
	step, err := e.ResolveResumeTarget(target, kind)
	if err != nil {
		return err
	}
	mode, current, err := resumeMode(e, step, o, kind == engine.ResumeStep || kind == engine.ResumeAuto && isNumber(target))
	if err != nil {
		return err
	}
	if mode != "in-place" {
		current = nil
	}
	handoff, err := e.HandoffFor(step, o.maxBytes, current)
	if err != nil {
		return err
	}
	agent := o.agent
	if agent == "" {
		agent = "claude-code"
		if _, _, err := agentLaunchCommand(handoff.Agent, ""); err == nil {
			agent = handoff.Agent
		}
	}
	// Check the agent before touching the working tree.
	program, argv, err := agentLaunchCommand(agent, handoff.Text)
	if err != nil {
		return err
	}
	_, shown, _ := agentLaunchCommand(agent, contextPlaceholder)
	if !o.noLaunch {
		if _, err := exec.LookPath(program); err != nil {
			return fmt.Errorf("%s is not installed or not on PATH (%s); install it or use --no-launch: %w", program, agent, err)
		}
	}

	workRoot := root
	var safety int64
	result := map[string]any{"step": step, "agent": agent}
	switch {
	case o.preview:
	case mode == "fork":
		forkRoot, keep, err := createFork(e, root, fmt.Sprint(step), step, agent, o.name)
		if err != nil {
			return err
		}
		if err := engine.WriteContext(forkRoot, handoff.Text); err != nil {
			keep(false)
			return err
		}
		keep(true)
		workRoot = forkRoot
	case mode == "in-place":
		if err := engine.WriteContext(root, handoff.Text); err != nil {
			return err
		}
	default:
		safety, _, err = e.Rewind(step, "", false)
		if err == nil {
			err = engine.WriteContext(root, handoff.Text)
		}
		if err != nil {
			result["safety_step"] = safety
			return rewindFailure(c, jsonOutput, result, safety, err)
		}
		result["safety_step"] = safety
	}
	contextFile := filepath.Join(workRoot, ".trace", "context.md")
	if o.preview {
		contextFile = ""
	}
	result["preview"] = o.preview
	result["changed_since"] = nonNil(handoff.ChangedSince)
	result["interrupted"] = handoff.Interrupted
	result["mode"] = mode
	result["path"] = workRoot
	result["session_id"] = handoff.SessionID
	result["source_agent"] = handoff.Agent
	result["context_file"] = contextFile
	result["context_bytes"] = len(handoff.Text)
	result["truncated"] = handoff.Truncated
	result["files"] = handoff.Files
	result["todos"] = handoff.Todos
	result["command"] = append([]string{program}, shown...)
	result["launched"] = !o.noLaunch
	if jsonOutput {
		if o.noLaunch {
			result["context"] = handoff.Text
		}
		if err := json.NewEncoder(c.OutOrStdout()).Encode(result); err != nil {
			return err
		}
	} else if err := printResumePlan(c.OutOrStdout(), mode, step, safety, workRoot, agent, program, shown, contextFile, handoff, o); err != nil {
		return err
	}
	if o.noLaunch {
		return nil
	}
	return runAgent(agent, workRoot, program, argv)
}

func isNumber(s string) bool {
	_, err := strconv.ParseInt(s, 10, 64)
	return err == nil
}

// resumeMode decides where the work continues. A session is continued with
// the files as they are when someone edited them after its last step, because
// going back would take that work away.
func resumeMode(e *engine.Engine, step int64, o resumeOptions, namedStep bool) (mode string, current manifest.Manifest, err error) {
	if o.fork {
		return "fork", nil, nil
	}
	if o.rewind {
		return "rewind", nil, nil
	}
	if namedStep && !o.noRewind {
		return "rewind", nil, nil
	}
	if current, err = manifest.Scan(e.Root, nil, e.Blobs); err != nil {
		return "", nil, err
	}
	if o.noRewind {
		return "in-place", current, nil
	}
	target, err := e.ManifestAt(step)
	if err != nil {
		return "", nil, err
	}
	added, modified, deleted := manifest.Diff(target.WithoutExcluded(), current.WithoutExcluded())
	if len(added)+len(modified)+len(deleted) > 0 {
		return "in-place", current, nil
	}
	return "rewind", nil, nil
}

func printResumePlan(w io.Writer, mode string, step, safety int64, workRoot, agent, program string, shown []string, contextFile string, h engine.Handoff, o resumeOptions) error {
	var s strings.Builder
	switch {
	case o.preview:
		plan := map[string]string{
			"fork":     fmt.Sprintf("restore step %d into a new worktree", step),
			"in-place": fmt.Sprintf("continue from step %d with the files as they are", step),
			"rewind":   fmt.Sprintf("rewind the working tree to step %d", step),
		}[mode]
		fmt.Fprintf(&s, "Preview only, nothing was changed. This would %s.\n", plan)
	case mode == "fork":
		fmt.Fprintf(&s, "Forked step %d into %s\n", step, workRoot)
	case mode == "in-place":
		fmt.Fprintf(&s, "Resuming from step %d without rewinding\n", step)
	default:
		if safety > 0 {
			fmt.Fprintf(&s, "Resumed at step %d, undo with trace rewind --undo %d\n", step, safety)
		} else {
			fmt.Fprintf(&s, "Resumed at step %d\n", step)
		}
	}
	if len(h.ChangedSince) > 0 {
		fmt.Fprintf(&s, "Kept %d files that changed after step %d. To go back to the step: --rewind\n", len(h.ChangedSince), step)
	}
	verb := "Launching"
	if o.noLaunch {
		verb = "Would launch"
	}
	fmt.Fprintf(&s, "%s %s: %s %s\n", verb, agent, program, strings.Join(shown, " "))
	fmt.Fprintf(&s, "Handoff context (%d bytes%s)", len(h.Text), map[bool]string{true: ", truncated", false: ""}[h.Truncated])
	if contextFile != "" {
		fmt.Fprintf(&s, ": %s", contextFile)
	}
	s.WriteString("\n")
	if o.noLaunch {
		fmt.Fprintf(&s, "\n%s", h.Text)
	}
	_, err := io.WriteString(w, s.String())
	return err
}
