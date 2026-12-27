package cli

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/UseTrace-SI/trace-cli/internal/companions"
	"github.com/UseTrace-SI/trace-cli/internal/platform"
	"github.com/UseTrace-SI/trace-cli/internal/textutil"
	"github.com/spf13/cobra"
)

// pathPluginName is the subcommand names that may map to a trace-<name>
// executable: no path separators, dots or leading dash.
var validPathPluginName = textutil.LazyMatcher(`^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$`)

// pathPluginDenylist names trace-<name> programs that are unrelated system
// tools rather than Trace plugins, such as trace-cmd, the Linux ftrace front
// end.
var pathPluginDenylist = map[string]bool{"cmd": true}

// cobraBuiltins are commands Cobra adds while executing, after
// addPathPlugin runs.
var cobraBuiltins = map[string]bool{"help": true, "completion": true, cobra.ShellCompRequestCmd: true, cobra.ShellCompNoDescRequestCmd: true}

// unsafePluginError reports a plugin that PATH resolves to a relative
// location.
type unsafePluginError struct{ program, path string }

func (e unsafePluginError) Error() string {
	return fmt.Sprintf("refusing to run %s from a relative PATH entry (%s); put its directory in PATH as an absolute path", e.program, e.path)
}

// addPathPlugin lets `trace NAME` run a trace-NAME executable from PATH,
// such as the trace-brain and trace-graph companions. It looks up only the
// one subcommand being invoked, only when NAME is not a built-in command, and
// never runs a match from the current directory or another relative PATH
// entry. Nothing is scanned at startup and help lists no PATH executables.
func addPathPlugin(root *cobra.Command, args []string) {
	name, ok := pathPluginCandidate(root, args)
	if !ok {
		return
	}
	bin, err := resolvePathPlugin(name)
	var unsafe unsafePluginError
	if err != nil && !errors.As(err, &unsafe) {
		// Cobra reports the unknown command.
		return
	}
	root.AddCommand(pathPluginCommand(root, name, bin, err))
}

// pathPluginCandidate returns the subcommand name in args when it is not a
// built-in command. Only Trace's persistent flags may precede it.
func pathPluginCandidate(root *cobra.Command, args []string) (string, bool) {
	name := ""
	for i := 0; i < len(args) && name == ""; i++ {
		switch arg := args[i]; {
		case arg == "--repo":
			i++
		case arg == "--json" || strings.HasPrefix(arg, "--json=") || strings.HasPrefix(arg, "--repo="):
		case strings.HasPrefix(arg, "-"):
			// Help, "--" and unknown flags are Cobra's to handle.
			return "", false
		default:
			name = arg
		}
	}
	if name == "" || cobraBuiltins[name] || pathPluginDenylist[name] || !validPathPluginName(name) {
		return "", false
	}
	for _, command := range root.Commands() {
		if command.Name() == name || command.HasAlias(name) {
			return "", false
		}
	}
	return name, true
}

// resolvePathPlugin finds trace-NAME on PATH (and honors TRACE_BRAIN_BIN /
// TRACE_GRAPH_BIN or sibling binaries for official companions). A match from
// "." or another relative PATH entry is refused with unsafePluginError,
// because it depends on the current directory, which may be an untrusted
// checkout.
func resolvePathPlugin(name string) (string, error) {
	program := "trace-" + name
	if override := companions.Override(program); override != "" {
		bin, err := exec.LookPath(override)
		if errors.Is(err, exec.ErrDot) {
			return "", unsafePluginError{program, bin}
		}
		if err != nil {
			return "", err
		}
		if !filepath.IsAbs(bin) {
			return "", unsafePluginError{program, bin}
		}
		return bin, nil
	}
	bin, err := exec.LookPath(program)
	if errors.Is(err, exec.ErrDot) {
		return "", unsafePluginError{program, bin}
	}
	if err != nil {
		if (name == "brain" || name == "graph") && errors.Is(err, exec.ErrNotFound) {
			if self, selfErr := os.Executable(); selfErr == nil {
				candidate := filepath.Join(filepath.Dir(self), platform.ProgramFile(program))
				if info, stErr := os.Stat(candidate); stErr == nil && !info.IsDir() && platform.IsProgram(info) {
					return candidate, nil
				}
			}
		}
		return "", err
	}
	if !filepath.IsAbs(bin) {
		return "", unsafePluginError{program, bin}
	}
	return bin, nil
}

// pathPluginCommand runs bin with the arguments and environment of the
// parent command; refused, when set, is returned instead of running it.
func pathPluginCommand(root *cobra.Command, name, bin string, refused error) *cobra.Command {
	return &cobra.Command{
		Use:                name,
		Short:              "plugin: " + name,
		Hidden:             true,
		DisableFlagParsing: true,
		RunE: func(c *cobra.Command, args []string) error {
			if refused != nil {
				return refused
			}
			target, _ := root.PersistentFlags().GetString("repo")
			args, target, err := pluginRepoArgs(args, target)
			if err != nil {
				return err
			}
			var dir string
			if name == "graph" && target != "" {
				absTarget, absErr := filepath.Abs(target)
				if absErr != nil {
					return absErr
				}
				info, stErr := os.Stat(absTarget)
				if stErr != nil {
					return stErr
				}
				if !info.IsDir() {
					return fmt.Errorf("--repo must be a directory: %s", target)
				}
				dir = absTarget
				args = append([]string{"--repo", absTarget}, args...)
			} else if target != "" || name == "brain" || name == "graph" {
				d, rootErr := rootFromFlag(target)
				if rootErr != nil && target != "" {
					return rootErr
				}
				if rootErr == nil {
					dir = d
				}
			}
			cmd := exec.Command(bin, args...)
			if dir != "" {
				cmd.Dir = dir
			}
			cmd.Stdin = c.InOrStdin()
			cmd.Stdout = childOutput(c.OutOrStdout())
			cmd.Stderr = c.ErrOrStderr()
			if err := cmd.Run(); err != nil {
				return fmt.Errorf("plugin %s: %w", name, err)
			}
			return nil
		},
	}
}

// Cobra leaves inherited flags in the argument list when a plugin disables
// flag parsing. Consume Trace's repository selector, preserving all plugin
// arguments and the literal argument boundary.
func pluginRepoArgs(args []string, target string) ([]string, string, error) {
	out := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			out = append(out, args[i:]...)
			break
		}
		if arg == "--repo" {
			if i+1 == len(args) || strings.HasPrefix(args[i+1], "--") {
				return nil, "", fmt.Errorf("--repo requires a directory")
			}
			i++
			target = args[i]
		} else if strings.HasPrefix(arg, "--repo=") {
			target = strings.TrimPrefix(arg, "--repo=")
		} else {
			out = append(out, arg)
		}
	}
	return out, target, nil
}
