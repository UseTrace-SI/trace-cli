package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/UseTrace-SI/trace-cli/internal/brief"
	"github.com/UseTrace-SI/trace-cli/internal/engine"
	"github.com/UseTrace-SI/trace-cli/internal/gitx"
	"github.com/UseTrace-SI/trace-cli/internal/notes"
	"github.com/UseTrace-SI/trace-cli/internal/oplog"
	traceotel "github.com/UseTrace-SI/trace-cli/internal/otel"
	"github.com/spf13/cobra"
)

func configCommand(repoPath *string, jsonOutput *bool) *cobra.Command {
	cmd := &cobra.Command{Use: "config", Short: "Read or change repository settings", RunE: func(c *cobra.Command, _ []string) error {
		root, err := initializedRoot(*repoPath)
		if err != nil {
			return err
		}
		if *jsonOutput {
			m := map[string]any{}
			for _, s := range switches {
				m[strings.ReplaceAll(s.key, "-", "_")] = s.get(root)
			}
			if ep := traceotel.Endpoint(root); ep != "" {
				m["otlp_endpoint"] = ep
			}
			return json.NewEncoder(c.OutOrStdout()).Encode(m)
		}
		for _, s := range switches {
			if _, err := fmt.Fprintf(c.OutOrStdout(), "%s %s\n", s.key, onOff(s.get(root))); err != nil {
				return err
			}
		}
		if ep := traceotel.Endpoint(root); ep != "" {
			if _, err := fmt.Fprintf(c.OutOrStdout(), "otlp-endpoint %s\n", ep); err != nil {
				return err
			}
		}
		return nil
	}}
	report := func(c *cobra.Command, key string, on bool) error {
		if *jsonOutput {
			return json.NewEncoder(c.OutOrStdout()).Encode(map[string]any{"key": key, "value": onOff(on)})
		}
		_, err := fmt.Fprintf(c.OutOrStdout(), "%s %s\n", key, onOff(on))
		return err
	}
	cmd.AddCommand(&cobra.Command{Use: "get " + configNames("|"), Short: "Show a setting", Args: cobra.ExactArgs(1), RunE: func(c *cobra.Command, args []string) error {
		root, err := initializedRoot(*repoPath)
		if err != nil {
			return err
		}
		if args[0] == "otlp-endpoint" {
			ep := traceotel.Endpoint(root)
			if *jsonOutput {
				return json.NewEncoder(c.OutOrStdout()).Encode(map[string]any{"key": "otlp-endpoint", "value": ep})
			}
			if ep == "" {
				ep = "off"
			}
			_, err := fmt.Fprintf(c.OutOrStdout(), "otlp-endpoint %s\n", ep)
			return err
		}
		s, err := findSwitch(args[0])
		if err != nil {
			return err
		}
		return report(c, args[0], s.get(root))
	}})
	cmd.AddCommand(&cobra.Command{Use: "set " + configNames("|") + " VALUE", Short: "Change a setting (on|off, or URL|off for otlp-endpoint)", Args: cobra.ExactArgs(2), RunE: func(c *cobra.Command, args []string) error {
		root, err := initializedRoot(*repoPath)
		if err != nil {
			return err
		}
		if args[0] == "otlp-endpoint" {
			previous := traceotel.Endpoint(root)
			if err := traceotel.SetEndpoint(root, args[1]); err != nil {
				return err
			}
			ep := traceotel.Endpoint(root)
			if previous != ep {
				e, err := engine.Open(root)
				if err != nil {
					return err
				}
				defer e.Close()
				prevVal, nextVal := previous, ep
				if prevVal == "" {
					prevVal = "off"
				}
				if nextVal == "" {
					nextVal = "off"
				}
				if _, err := oplog.Record(c.Context(), e.DB.DB, oplog.Input{
					Command:    "config set otlp-endpoint",
					Kind:       "config",
					Summary:    "otlp-endpoint " + prevVal + " -> " + nextVal,
					Reversible: true,
					Recipe:     oplog.Recipe{Type: oplog.RecipeConfig, Key: "otlp-endpoint", Before: prevVal},
				}); err != nil {
					return err
				}
			}
			if *jsonOutput {
				return json.NewEncoder(c.OutOrStdout()).Encode(map[string]any{"key": "otlp-endpoint", "value": ep})
			}
			if ep == "" {
				ep = "off"
			}
			_, err := fmt.Fprintf(c.OutOrStdout(), "otlp-endpoint %s\n", ep)
			return err
		}
		s, err := findSwitch(args[0])
		if err != nil {
			return err
		}
		var on bool
		switch strings.ToLower(args[1]) {
		case "on", "true", "1":
			on = true
		case "off", "false", "0":
		default:
			return fmt.Errorf("value must be on or off")
		}
		previous := s.get(root)
		err = s.set(root, on)
		var manual *gitx.ManualHookError
		if errors.As(err, &manual) {
			if *jsonOutput {
				return json.NewEncoder(c.OutOrStdout()).Encode(map[string]any{"key": args[0], "value": onOff(on), "manual_hooks": manual.Hooks})
			}
			for _, h := range manual.Hooks {
				if _, werr := fmt.Fprintf(c.ErrOrStderr(), "Manual step pending: Git runs hooks from inside the repository, so Trace left them unchanged. Trailers are not added until you add this block to %s:\n%s", h.Path, h.Block); werr != nil {
					return werr
				}
			}
		} else if err != nil {
			return err
		}
		if previous != on {
			e, err := engine.Open(root)
			if err != nil {
				return err
			}
			defer e.Close()
			if _, err := oplog.Record(c.Context(), e.DB.DB, oplog.Input{Command: "config set " + args[0], Kind: "config",
				Summary:    args[0] + " " + onOff(previous) + " -> " + onOff(on),
				Reversible: true,
				Recipe:     oplog.Recipe{Type: oplog.RecipeConfig, Key: args[0], Before: onOff(previous)}}); err != nil {
				return err
			}
		}
		return report(c, args[0], on)
	}})
	return cmd
}

// setNotes turns automatic commit notes on or off.
// onOffSwitch is a setting `trace config` turns on or off.
type onOffSwitch struct {
	key string
	get func(root string) bool
	set func(root string, on bool) error
}

var switches = []onOffSwitch{
	{"commit-trailer", gitx.TrailerEnabled, func(root string, on bool) error {
		if on {
			return gitx.EnableTrailer(root)
		}
		return gitx.DisableTrailer(root)
	}},
	{"notes", gitx.NotesEnabled, setNotes},
	{"notes-intent", notes.IntentEnabled, notes.SetIntent},
	{"session-brief", brief.Enabled, setSessionBrief},
}

func configNames(sep string) string {
	names := make([]string, 0, len(switches)+1)
	for _, s := range switches {
		names = append(names, s.key)
	}
	names = append(names, "otlp-endpoint")
	return strings.Join(names, sep)
}

func findSwitch(key string) (onOffSwitch, error) {
	for _, s := range switches {
		if s.key == key {
			return s, nil
		}
	}
	return onOffSwitch{}, fmt.Errorf("unknown setting %q (known: %s)", key, configNames(", "))
}

// setSessionBrief turns the brief on and writes it at once, so the next
// session gets it without waiting for a turn to end.
func setSessionBrief(root string, on bool) error {
	if err := brief.SetEnabled(root, on); err != nil || !on {
		return err
	}
	e, err := engine.Open(root)
	if err != nil {
		return err
	}
	defer e.Close()
	return writeBrief(context.Background(), e, root)
}

func setNotes(root string, on bool) error {
	if on {
		return gitx.EnableNotes(root)
	}
	return gitx.DisableNotes(root)
}

func onOff(on bool) string {
	if on {
		return "on"
	}
	return "off"
}

// commitTrailerHookCommand runs from the prepare-commit-msg hook. It never
// fails: a commit must not depend on Trace.
func commitTrailerHookCommand(repoPath *string) *cobra.Command {
	return &cobra.Command{Use: "trailer-hook MSGFILE [SOURCE]", Hidden: true, Args: cobra.RangeArgs(1, 3),
		SilenceErrors: true, SilenceUsage: true, RunE: func(_ *cobra.Command, args []string) error {
			source := ""
			if len(args) > 1 {
				source = args[1]
			}
			_ = addCommitTrailers(*repoPath, args[0], source)
			return nil
		}}
}

func addCommitTrailers(repoPath, msgFile, source string) error {
	// Merges, squashes and messages reused from another commit (amend,
	// -c/-C) are left alone: their edits are not this commit's new work.
	if source == "merge" || source == "squash" || source == "commit" {
		return nil
	}
	root, err := initializedRoot(repoPath)
	if err != nil || !gitx.TrailerEnabled(root) || replaying(root) {
		return err
	}
	turns, err := stagedTurns(root)
	if err != nil || len(turns) == 0 {
		return err
	}
	return gitx.AddTrailers(root, msgFile, turns)
}

// replaying reports a cherry-pick, revert or rebase in progress: the commit
// being made replays an existing one.
func replaying(root string) bool {
	head, err := gitx.GitPath(root, "CHERRY_PICK_HEAD")
	if err != nil {
		return true
	}
	// These per-worktree state files share the directory of CHERRY_PICK_HEAD.
	dir := filepath.Dir(head)
	for _, name := range []string{"CHERRY_PICK_HEAD", "REVERT_HEAD", "REBASE_HEAD", "rebase-merge", "rebase-apply", "sequencer"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err == nil {
			return true
		}
	}
	return false
}

// stagedTurns lists, oldest first, recorded turns that edited a staged path
// after the current HEAD commit was made (all recorded turns on an unborn
// branch).
func stagedTurns(root string) ([]string, error) {
	out, err := exec.Command("git", "-C", root, "diff", "--cached", "--name-only", "-z", "--no-renames").Output()
	if err != nil {
		return nil, fmt.Errorf("listing staged paths: %w", err)
	}
	paths := strings.Split(strings.TrimSuffix(string(out), "\x00"), "\x00")
	if len(paths) == 0 || paths[0] == "" {
		return nil, nil
	}
	e, err := engine.Open(root)
	if err != nil {
		return nil, err
	}
	defer e.Close()
	since := int64(-1)
	if head, err := gitx.Head(root); err == nil {
		// The post-commit hook records when HEAD was committed, to the
		// millisecond; otherwise fall back to the start of Git's one-second
		// commit time.
		if e.DB.QueryRow("SELECT at FROM commits WHERE sha=?", head).Scan(&since) != nil {
			if ct, err := exec.Command("git", "-C", root, "log", "-1", "--format=%ct", head).Output(); err == nil {
				if sec, err := strconv.ParseInt(strings.TrimSpace(string(ct)), 10, 64); err == nil {
					since = sec*1000 - 1
				}
			}
		}
	}
	var turns []string
	seen := map[string]bool{}
	for start := 0; start < len(paths); start += 500 {
		chunk := paths[start:min(start+500, len(paths))]
		args := []any{since}
		marks := make([]string, len(chunk))
		for i, p := range chunk {
			marks[i] = "?"
			args = append(args, p)
		}
		rows, err := e.DB.Query(`SELECT o.turn_id,MIN(o.at) FROM ops o WHERE o.turn_id IS NOT NULL AND o.turn_id!='' AND o.at>?
			AND o.path IN (`+strings.Join(marks, ",")+`) GROUP BY o.turn_id ORDER BY MIN(o.at),o.turn_id`, args...)
		if err != nil {
			return nil, fmt.Errorf("finding turns: %w", err)
		}
		for rows.Next() {
			var id string
			var at int64
			if err := rows.Scan(&id, &at); err != nil {
				rows.Close()
				return nil, err
			}
			if !seen[id] {
				seen[id] = true
				turns = append(turns, id)
			}
		}
		if err := errors.Join(rows.Err(), rows.Close()); err != nil {
			return nil, err
		}
	}
	return turns, nil
}
