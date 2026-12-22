package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/UseTrace-SI/trace-cli/internal/adapters"
	"github.com/UseTrace-SI/trace-cli/internal/engine"
	"github.com/UseTrace-SI/trace-cli/internal/manifest"
	"github.com/UseTrace-SI/trace-cli/internal/restore"
	"github.com/spf13/cobra"
)

var safeName = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

func launchAgent(agent, root, context string) error {
	command, args, err := agentLaunchCommand(agent, context)
	if err != nil {
		return err
	}
	return runAgent(agent, root, command, args)
}

// runAgent runs an agent's launch command interactively in root.
func runAgent(agent, root, command string, args []string) error {
	cmd := exec.Command(command, args...)
	cmd.Dir = root
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("launching %s: %w", agent, err)
	}
	return nil
}

func agentLaunchCommand(agent, context string) (string, []string, error) {
	if a, ok := adapters.Lookup(agent); ok {
		if launcher, ok := a.(adapters.Launcher); ok {
			name, args := launcher.LaunchCommand(context)
			return name, args, nil
		}
	}
	return "", nil, fmt.Errorf("agent %q cannot be launched; agents with a launch capability: %s", agent, strings.Join(adapters.LauncherNames(), ", "))
}

func forkCommand(repoPath *string, jsonOutput *bool) *cobra.Command {
	var agent, name string
	var noLaunch bool
	cmd := &cobra.Command{Use: "fork <step>", Short: "Open a saved step in a new Git worktree", Args: cobra.ExactArgs(1), RunE: func(c *cobra.Command, args []string) error {
		step, err := strconv.ParseInt(args[0], 10, 64)
		if err != nil {
			return fmt.Errorf("invalid step: %w", err)
		}
		if name != "" && !safeName.MatchString(name) {
			return fmt.Errorf("invalid fork name")
		}
		if !noLaunch {
			if _, known := adapters.Lookup(agent); known {
				if _, _, err := agentLaunchCommand(agent, ""); err != nil {
					return err
				}
			}
		}
		root, err := initializedRoot(*repoPath)
		if err != nil {
			return err
		}
		e, err := engine.Open(root)
		if err != nil {
			return err
		}
		defer e.Close()
		forkRoot, unstored, keep, err := createFork(e, root, args[0], step, nil, agent, name)
		if err != nil {
			return err
		}
		keepWorktree := false
		defer func() { keep(keepWorktree) }()
		context, err := e.Context(step)
		if err != nil {
			return err
		}
		if err := engine.WriteContext(forkRoot, context); err != nil {
			return err
		}
		if *jsonOutput {
			result := map[string]any{"path": forkRoot, "step": step, "agent": agent}
			if len(unstored) > 0 {
				result["files_not_stored"] = unstored
			}
			if err := json.NewEncoder(c.OutOrStdout()).Encode(result); err != nil {
				return err
			}
		} else {
			if _, err := fmt.Fprintln(c.OutOrStdout(), forkRoot); err != nil {
				return err
			}
			if err := warnNotRestored(c.ErrOrStderr(), step, unstored); err != nil {
				return err
			}
		}
		keepWorktree = true
		if noLaunch {
			return nil
		}
		return launchAgent(agent, forkRoot, context)
	}}
	cmd.Flags().StringVar(&agent, "agent", "claude-code", "agent to launch")
	cmd.Flags().StringVar(&name, "name", "", "fork suffix")
	cmd.Flags().BoolVar(&noLaunch, "no-launch", false, "create worktree without launching agent")
	return cmd
}

// warnNotRestored names files that existed at a step but whose content Trace
// could not record then.
func warnNotRestored(w io.Writer, step int64, files []engine.Unstored) error {
	if len(files) == 0 {
		return nil
	}
	_, err := fmt.Fprintf(w, "Not restored, because Trace has no copy from step %d: %s\n", step, unstoredText(files))
	return err
}

// createFork adds a detached worktree beside root, puts the files of step or,
// when it is given, those of tree into it and initializes Trace there for
// agent. It returns the files it has no content for. Call keep with true to
// keep the worktree; with false it is removed.
func createFork(e *engine.Engine, root, label string, step int64, tree *engine.Tree, agent, name string) (string, []engine.Unstored, func(bool), error) {
	forkRoot, unstored, remove, err := prepareFork(e, root, label, step, tree, agent, name)
	if err != nil {
		if remove != nil {
			remove()
		}
		return "", nil, nil, err
	}
	return forkRoot, unstored, func(keep bool) {
		if !keep {
			remove()
		}
	}, nil
}

func prepareFork(e *engine.Engine, root, label string, step int64, tree *engine.Tree, agent, name string) (string, []engine.Unstored, func(), error) {
	var head string
	var origin string
	if err := e.DB.QueryRow(`SELECT COALESCE(k.git_head,''),COALESCE(t.session_id,'')
			FROM keyframes k LEFT JOIN turns t ON t.id=k.turn_id WHERE k.seq=?`, step).Scan(&head, &origin); err != nil {
		return "", nil, nil, fmt.Errorf("finding fork step: %w", err)
	}
	if tree != nil {
		head = "HEAD"
	}
	if head == "" {
		return "", nil, nil, fmt.Errorf("step %d has no git HEAD to fork", step)
	}
	base := filepath.Base(root) + "-fork-" + label
	if name != "" {
		base += "-" + name
	}
	forkRoot := filepath.Join(filepath.Dir(root), base)
	if _, err := os.Stat(forkRoot); err == nil {
		return "", nil, nil, fmt.Errorf("fork path already exists: %s", forkRoot)
	} else if !os.IsNotExist(err) {
		return "", nil, nil, err
	}
	out, err := exec.Command("git", "-C", root, "worktree", "add", "--detach", forkRoot, head).CombinedOutput()
	if err != nil {
		return "", nil, nil, fmt.Errorf("creating worktree: %s: %w", out, err)
	}
	// Any failure after this point would otherwise leave an orphaned
	// worktree registered in the source repository. Keep it only once the
	// fork has been fully prepared.
	remove := func() {
		if out, err := exec.Command("git", "-C", root, "worktree", "remove", "--force", forkRoot).CombinedOutput(); err != nil {
			fmt.Fprintf(os.Stderr, "trace: removing failed fork worktree: %s: %v\n", strings.TrimSpace(string(out)), err)
		}
	}
	committed, err := manifest.Scan(forkRoot, nil, e.Blobs)
	if err != nil {
		return "", nil, remove, err
	}
	var files manifest.Manifest
	var unstored []engine.Unstored
	if tree != nil {
		files, unstored = tree.Over(committed), tree.Unstored
	} else if files, unstored, err = e.RestorableAt(step, committed); err != nil {
		return "", nil, remove, err
	}
	if _, err := restore.ApplyPlanned(files, forkRoot, restore.Plan(committed, files), e.Blobs); err != nil {
		return "", nil, remove, err
	}
	self, err := os.Executable()
	if err != nil {
		return "", nil, remove, fmt.Errorf("finding Trace executable: %w", err)
	}
	init := exec.Command(self, "--repo", forkRoot, "init", "--agent", agent)
	if out, err := init.CombinedOutput(); err != nil {
		return "", nil, remove, fmt.Errorf("initializing fork: %s: %w", out, err)
	}
	if err := os.WriteFile(filepath.Join(forkRoot, ".trace", "forked-from"), []byte(fmt.Sprintf("%s:%d\n", origin, step)), 0600); err != nil {
		return "", nil, remove, fmt.Errorf("recording fork origin: %w", err)
	}
	return forkRoot, unstored, remove, nil
}
