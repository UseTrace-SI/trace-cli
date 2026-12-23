package cli

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/UseTrace-SI/trace-cli/internal/adapters"
	"github.com/UseTrace-SI/trace-cli/internal/daemon"
	"github.com/UseTrace-SI/trace-cli/internal/engine"
	"github.com/UseTrace-SI/trace-cli/internal/event"
	"github.com/UseTrace-SI/trace-cli/internal/id"
	"github.com/UseTrace-SI/trace-cli/internal/repo"
	"github.com/UseTrace-SI/trace-cli/internal/textutil"
	"github.com/UseTrace-SI/trace-cli/internal/userstate"
	"github.com/spf13/cobra"
)

// agentExit preserves the wrapped program's exit status without adding text to
// its output streams.
type agentExit struct{ code int }

func (e agentExit) Error() string { return fmt.Sprintf("agent exited with status %d", e.code) }

// launchInteractiveAgent launches an interactive agent session in root. Tests
// override it to inspect dispatch without spawning an interactive editor/CLI.
var launchInteractiveAgent = launchAgent

// inputIsTTY reports whether r is an interactive terminal. Tests override it
// to exercise the interactive agent picker deterministically.
var inputIsTTY = func(r io.Reader) bool {
	f, ok := r.(*os.File)
	if !ok {
		return false
	}
	info, err := f.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}

type boundedOutput struct {
	data      bytes.Buffer
	truncated bool
	limit     int
}

type synchronizedWriter struct {
	mu *sync.Mutex
	w  io.Writer
}

func characterDevice(w io.Writer) bool {
	f, ok := w.(*os.File)
	if !ok {
		return false
	}
	info, err := f.Stat()
	return err != nil || info.Mode()&os.ModeCharDevice != 0
}

func (w synchronizedWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.w.Write(p)
}

func (w *boundedOutput) Write(p []byte) (int, error) {
	limit := w.limit
	if limit == 0 {
		limit = 64 << 10
	}
	remaining := limit - w.data.Len()
	if remaining < len(p) {
		w.truncated = true
	}
	if remaining > 0 {
		if remaining > len(p) {
			remaining = len(p)
		}
		_, _ = w.data.Write(p[:remaining])
	}
	return len(p), nil
}

func (w *boundedOutput) text() string {
	data := w.data.String()
	if w.truncated {
		// Avoid saving a partial last line, including a potentially truncated secret.
		if n := strings.LastIndexByte(data, '\n'); n >= 0 {
			data = data[:n+1]
		} else {
			return ""
		}
	}
	return textutil.TruncateBytes(data, 64<<10)
}

type launchableAgentInfo struct {
	Name            string `json:"name"`
	DisplayName     string `json:"display_name"`
	Binary          string `json:"binary"`
	InstalledInRepo bool   `json:"installed_in_repo"`
	Configured      bool   `json:"configured"`
	OnPath          bool   `json:"on_path"`
	Enabled         bool   `json:"enabled"`
}

func agentInstalledInRepo(a adapters.Adapter, root string) bool {
	if root == "" {
		return false
	}
	if m, ok := a.(adapters.MarkerEnabled); ok {
		if _, err := os.Stat(filepath.Join(repo.TraceDir(root), m.EnableMarker().File)); err == nil {
			return true
		}
	}
	if evidencer, ok := a.(adapters.ProjectEvidencer); ok {
		for _, ev := range evidencer.InstallEvidence() {
			b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(ev.Path)))
			if err == nil && strings.Contains(string(b), ev.Contains) {
				return true
			}
		}
	}
	return false
}

func discoverLaunchableAgents(root string) []launchableAgentInfo {
	configuredSet := map[string]bool{}
	if configured, err := userstate.ConfiguredAgents(); err == nil {
		for _, name := range configured {
			configuredSet[name] = true
		}
	}
	var all []launchableAgentInfo
	for _, a := range adapters.All() {
		launcher, ok := a.(adapters.Launcher)
		if !ok {
			continue
		}
		binary, _ := launcher.LaunchCommand("")
		_, lookErr := exec.LookPath(binary)
		installed := agentInstalledInRepo(a, root)
		configured := configuredSet[a.Name()] && !userstate.AgentDisabled(a.Name())
		onPath := lookErr == nil
		all = append(all, launchableAgentInfo{
			Name:            a.Name(),
			DisplayName:     a.Capabilities().DisplayName,
			Binary:          binary,
			InstalledInRepo: installed,
			Configured:      configured,
			OnPath:          onPath,
			Enabled:         installed || (configured && onPath),
		})
	}
	return all
}

// selectLaunchCandidates picks the best available agents to launch:
// 1. Agents installed in the repo (preferring those on PATH if any are),
// 2. Globally configured agents on PATH,
// 3. Any launchable agent whose binary is on PATH.
func selectLaunchCandidates(all []launchableAgentInfo) []launchableAgentInfo {
	var installedOnPath, installedAny, configuredOnPath, onPath []launchableAgentInfo
	for _, item := range all {
		if item.InstalledInRepo {
			installedAny = append(installedAny, item)
			if item.OnPath {
				installedOnPath = append(installedOnPath, item)
			}
		}
		if item.Configured && item.OnPath {
			configuredOnPath = append(configuredOnPath, item)
		}
		if item.OnPath {
			onPath = append(onPath, item)
		}
	}
	switch {
	case len(installedOnPath) > 0:
		return installedOnPath
	case len(installedAny) > 0:
		return installedAny
	case len(configuredOnPath) > 0:
		return configuredOnPath
	default:
		return onPath
	}
}

func pickInteractiveAgent(in io.Reader, out io.Writer, candidates []launchableAgentInfo) (string, error) {
	if _, err := fmt.Fprintln(out, "Select an agent to launch:"); err != nil {
		return "", err
	}
	for i, item := range candidates {
		label := item.Name
		if item.DisplayName != "" && item.DisplayName != item.Name {
			label += " (" + item.DisplayName + ")"
		}
		if _, err := fmt.Fprintf(out, "  [%d] %s\n", i+1, label); err != nil {
			return "", err
		}
	}
	if _, err := fmt.Fprint(out, "Choice [1]: "); err != nil {
		return "", err
	}
	line, err := bufio.NewReader(in).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", fmt.Errorf("reading agent selection: %w", err)
	}
	choice := strings.TrimSpace(line)
	if choice == "" {
		return candidates[0].Name, nil
	}
	n, convErr := strconv.Atoi(choice)
	if convErr != nil || n < 1 || n > len(candidates) {
		return "", fmt.Errorf("invalid selection %q (choose 1-%d)", choice, len(candidates))
	}
	return candidates[n-1].Name, nil
}

func runCommand(repoPath *string) *cobra.Command {
	var jsonOutput bool
	return runCommandWithJSON(repoPath, &jsonOutput, true)
}

func runCommandWithJSON(repoPath *string, jsonOutput *bool, registerJSON bool) *cobra.Command {
	var prompt string
	var listOnly bool
	var runnerNames []string
	for _, runner := range adapters.Runners() {
		runnerNames = append(runnerNames, runner.Name())
	}
	cmd := &cobra.Command{
		Use:   "run [agent]",
		Short: "Launch an enabled agent interactively, or run a headless prompt (" + strings.Join(runnerNames, "|") + ")",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			root, rootErr := rootFromFlag(*repoPath)
			if *repoPath != "" && rootErr != nil {
				return fmt.Errorf("finding repository: %w", rootErr)
			}
			repoDir := root
			if rootErr != nil {
				repoDir = ""
			}
			if listOnly {
				all := discoverLaunchableAgents(repoDir)
				if *jsonOutput {
					return json.NewEncoder(c.OutOrStdout()).Encode(map[string]any{
						"agents":     all,
						"candidates": selectLaunchCandidates(all),
					})
				}
				for _, item := range all {
					fmt.Fprintf(c.OutOrStdout(), "%-13s  binary=%-12s  repo=%t  path=%t\n",
						item.Name, item.Binary, item.InstalledInRepo, item.OnPath)
				}
				return nil
			}
			if prompt == "" {
				launchDir := repoDir
				if launchDir == "" {
					if wd, err := os.Getwd(); err == nil {
						launchDir = wd
					}
				}
				var agentName string
				if len(args) == 1 {
					agentName = args[0]
					if _, _, err := agentLaunchCommand(agentName, ""); err != nil {
						return err
					}
				} else {
					candidates := selectLaunchCandidates(discoverLaunchableAgents(repoDir))
					switch len(candidates) {
					case 0:
						return fmt.Errorf("no launchable agents detected in repository or on PATH; pass an agent name (%s) or run `trace run --list`", strings.Join(adapters.LauncherNames(), ", "))
					case 1:
						agentName = candidates[0].Name
					default:
						if !inputIsTTY(c.InOrStdin()) {
							names := make([]string, len(candidates))
							for i, item := range candidates {
								names[i] = item.Name
							}
							return fmt.Errorf("multiple launchable agents available (%s); pass an explicit agent name", strings.Join(names, ", "))
						}
						picked, err := pickInteractiveAgent(c.InOrStdin(), c.ErrOrStderr(), candidates)
						if err != nil {
							return err
						}
						agentName = picked
					}
				}
				if *jsonOutput {
					if err := json.NewEncoder(c.OutOrStdout()).Encode(map[string]any{
						"agent": agentName,
						"dir":   launchDir,
						"mode":  "interactive",
					}); err != nil {
						return err
					}
				}
				return launchInteractiveAgent(agentName, launchDir, "")
			}

			if len(args) == 0 {
				return fmt.Errorf("agent name is required with --prompt (supported: %s)", strings.Join(runnerNames, ", "))
			}
			runner, ok := headlessRunner(args[0])
			if !ok {
				return fmt.Errorf("unsupported headless agent %q", args[0])
			}
			binary, agentArgs := runner.RunCommand(prompt)
			path, err := exec.LookPath(binary)
			if err != nil {
				return fmt.Errorf("finding %s: %w", binary, err)
			}
			session, idErr := id.New()
			started := false
			if rootErr == nil && idErr == nil && !userstate.DisabledFor(args[0]) {
				// Trace failures must not prevent the requested agent from running.
				if addExclude(root) == nil {
					if e, err := engine.Open(root); err == nil {
						if e.Baseline() == nil {
							ev := event.Event{Kind: event.TurnStart, Agent: args[0], AgentSessionID: session, Worktree: root, Prompt: prompt, At: time.Now().UnixMilli()}
							started = e.Process(ev) == nil
						}
						_ = e.Close()
					}
				}
			}
			process := exec.Command(path, agentArgs...)
			process.Stdin, process.Stdout, process.Stderr = c.InOrStdin(), childOutput(c.OutOrStdout()), c.ErrOrStderr()
			var output boundedOutput
			if started && runner.RunCapturesOutput() && !characterDevice(childOutput(c.OutOrStdout())) && !characterDevice(c.ErrOrStderr()) {
				var outputMu sync.Mutex
				process.Stdout = synchronizedWriter{mu: &outputMu, w: io.MultiWriter(childOutput(c.OutOrStdout()), &output)}
				process.Stderr = synchronizedWriter{mu: &outputMu, w: c.ErrOrStderr()}
			}
			if *repoPath != "" && rootErr == nil {
				process.Dir = root
			}
			runErr := process.Run()
			if started {
				if e, err := engine.Open(root); err == nil {
					base := event.Event{Agent: args[0], AgentSessionID: session, Worktree: root, At: time.Now().UnixMilli()}
					if text := output.text(); text != "" {
						base.Kind, base.ContextType, base.Text = event.TurnContext, "output", text
						_ = e.Process(base)
						base.ContextType, base.Text = "", ""
					}
					base.Kind = event.ToolEdit
					_ = e.Process(base) // Unknown side effects require a fallback scan.
					base.Kind, base.Interrupted = event.TurnEnd, runErr != nil
					_ = e.Process(base)
					base.Kind = event.SessionEnd
					_ = e.Process(base)
					_ = e.Close()
					if daemon.IsRunning(filepath.Join(root, ".trace")) {
						_ = os.WriteFile(filepath.Join(root, ".trace", "force-scan"), []byte("1\n"), 0600)
					}
				}
			}
			var exit *exec.ExitError
			if errors.As(runErr, &exit) {
				code := exit.ExitCode()
				if code < 0 {
					if status, ok := exit.Sys().(syscall.WaitStatus); ok && status.Signaled() {
						code = 128 + int(status.Signal())
					} else {
						code = 1
					}
				}
				return agentExit{code: code}
			}
			if runErr != nil {
				return fmt.Errorf("running %s: %w", binary, runErr)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&prompt, "prompt", "", "prompt for one headless agent run")
	cmd.Flags().BoolVar(&listOnly, "list", false, "list launchable agents detected in this repository or on PATH")
	if registerJSON {
		cmd.Flags().BoolVar(jsonOutput, "json", false, "machine-readable output")
	}
	return cmd
}

func headlessRunner(name string) (adapters.Runner, bool) {
	a, ok := adapters.Lookup(name)
	if !ok {
		return nil, false
	}
	runner, ok := a.(adapters.Runner)
	return runner, ok
}
