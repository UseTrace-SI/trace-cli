package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/UseTrace-SI/trace-cli/internal/adapters"
	"github.com/UseTrace-SI/trace-cli/internal/daemon"
	"github.com/UseTrace-SI/trace-cli/internal/gitx"
	"github.com/spf13/cobra"
)

func uninstallCommand(repoPath *string, jsonOutput *bool) *cobra.Command {
	var purge bool
	cmd := &cobra.Command{Use: "uninstall", Short: "Remove Trace from this repository", RunE: func(c *cobra.Command, _ []string) error {
		root, err := rootFromFlag(*repoPath)
		if err != nil {
			return err
		}
		for _, agent := range adapters.ProjectRemovers() {
			if err := agent.RemoveProject(root); err != nil {
				return err
			}
		}
		if err := uninstallMCP(root); err != nil {
			return err
		}
		if err := gitx.UninstallHook(root); err != nil {
			return err
		}
		if _, err := gitx.RemoveNotesSetup(c.Context(), root); err != nil {
			return fmt.Errorf("removing Trace notes setup: %w", err)
		}
		for _, agent := range adapters.Markers() {
			if marker := agent.EnableMarker(); marker.RemovedByUninstall {
				_ = os.Remove(filepath.Join(root, ".trace", marker.File))
			}
		}
		pidBytes, err := os.ReadFile(filepath.Join(root, ".trace", "daemon.pid"))
		if err == nil {
			pid, err := strconv.Atoi(strings.TrimSpace(string(pidBytes)))
			identity := daemon.DaemonAbsent
			if err == nil {
				identity = daemon.CheckTraceDaemon(pid, root)
			}
			if identity == daemon.DaemonUnknown {
				return fmt.Errorf("cannot confirm that process %d is the Trace daemon; stop it manually and run uninstall again", pid)
			}
			if identity == daemon.DaemonConfirmed {
				if p, err := os.FindProcess(pid); err == nil {
					_ = daemon.RequestStop(root, p)
					// Wait for the daemon to release the SQLite database and
					// remove its PID file before deleting .trace.
					deadline := time.Now().Add(5 * time.Second)
					for daemon.ProcessRunning(pid) && time.Now().Before(deadline) {
						time.Sleep(25 * time.Millisecond)
					}
					if daemon.ProcessRunning(pid) {
						_ = p.Signal(syscall.SIGKILL)
						for i := 0; i < 100 && daemon.ProcessRunning(pid); i++ {
							time.Sleep(10 * time.Millisecond)
						}
					}
				}
			}
		}
		if purge {
			// Unregister any trail worktrees under .trace/worktrees before deleting
			// .trace so Git's worktree registry does not retain stale entries.
			wtPrefix := filepath.Join(root, ".trace", "worktrees")
			if resolved, err := filepath.EvalSymlinks(wtPrefix); err == nil {
				wtPrefix = resolved
			}
			if wts, err := gitx.WorktreeList(root); err == nil {
				for _, wt := range wts {
					cleanWT := filepath.Clean(wt)
					if resolved, err := filepath.EvalSymlinks(cleanWT); err == nil {
						cleanWT = resolved
					}
					if rel, err := filepath.Rel(wtPrefix, cleanWT); err == nil && rel != "." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && rel != ".." {
						_ = gitx.WorktreeRemove(root, wt, true)
					}
				}
			}
			if err := os.RemoveAll(filepath.Join(root, ".trace")); err != nil {
				return fmt.Errorf("purging Trace data: %w", err)
			}
		}
		if *jsonOutput {
			return json.NewEncoder(c.OutOrStdout()).Encode(map[string]bool{"uninstalled": true, "purged": purge})
		}
		_, err = fmt.Fprintln(c.OutOrStdout(), "Trace hooks removed")
		return err
	}}
	cmd.Flags().BoolVar(&purge, "purge", false, "delete local Trace history")
	return cmd
}
