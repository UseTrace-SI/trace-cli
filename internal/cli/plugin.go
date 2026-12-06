package cli

import (
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/spf13/cobra"
)

// pathPluginName is the subcommand names that may map to a trace-<name>
// executable: no path separators, dots or leading dash.
var pathPluginName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$`)

// pathPluginDenylist names trace-<name> programs that are unrelated system
// tools rather than Trace plugins, such as trace-cmd, the Linux ftrace front
// end.
var pathPluginDenylist = map[string]bool{"cmd": true}

// cobraBuiltins are commands Cobra adds while executing, after
// addPathPlugin runs.
var cobraBuiltins = map[string]bool{"help": true, "completion": true, cobra.ShellCompRequestCmd: true, cobra.ShellCompNoDescRequestCmd: true}

// errUnsafePlugin reports a plugin that PATH resolves to a relative location.
var errUnsafePlugin = errors.New("unsafe plugin location")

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
	if err != nil && !errors.Is(err, errUnsafePlugin) {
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
	if name == "" || cobraBuiltins[name] || pathPluginDenylist[name] || !pathPluginName.MatchString(name) {
		return "", false
	}
	for _, command := range root.Commands() {
		if command.Name() == name || command.HasAlias(name) {
			return "", false
		}
	}
	return name, true
}

// resolvePathPlugin finds trace-NAME on PATH. A match from "." or another
// relative PATH entry is refused with errUnsafePlugin, because it depends on
// the current directory, which may be an untrusted checkout.
func resolvePathPlugin(name string) (string, error) {
	program := "trace-" + name
	bin, err := exec.LookPath(program)
	if errors.Is(err, exec.ErrDot) {
		return "", fmt.Errorf("refusing to run %s from a relative PATH entry (%s); put its directory in PATH as an absolute path: %w", program, bin, errUnsafePlugin)
	}
	if err != nil {
		return "", err
	}
	if !filepath.IsAbs(bin) {
		return "", fmt.Errorf("refusing to run %s from a relative PATH entry (%s); put its directory in PATH as an absolute path: %w", program, bin, errUnsafePlugin)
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
			cmd := exec.Command(bin, args...)
			if target != "" || name == "brain" || name == "graph" {
				dir, err := rootFromFlag(target)
				if err != nil && target != "" {
					return err
				}
				if err == nil {
					cmd.Dir = dir
				}
			}
			cmd.Stdin = c.InOrStdin()
			cmd.Stdout = c.OutOrStdout()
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
