package cli

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/UseTrace-SI/trace-cli/internal/gitx"
	"github.com/spf13/cobra"
)

// configureCommand is a wizard-style view of all repository settings. It
// mirrors Entire's `entire configure`: list current values, optionally prompt
// to change them interactively when stdin is a terminal.
func configureCommand(repoPath *string, jsonOutput *bool) *cobra.Command {
	return &cobra.Command{Use: "configure", Short: "View or change all repository settings", RunE: func(c *cobra.Command, _ []string) error {
		root, err := initializedRoot(*repoPath)
		if err != nil {
			return err
		}
		settings := []struct {
			Key   string
			Value string
			Apply func(string) error
		}{
			{"commit-trailer", onOff(gitx.TrailerEnabled(root)), func(v string) error {
				switch strings.ToLower(v) {
				case "on", "true", "1":
					return gitx.EnableTrailer(root)
				case "off", "false", "0":
					return gitx.DisableTrailer(root)
				default:
					return fmt.Errorf("value must be on or off")
				}
			}},
			{"notes", onOff(gitx.NotesEnabled(root)), func(v string) error {
				switch strings.ToLower(v) {
				case "on", "true", "1":
					return setNotes(root, true)
				case "off", "false", "0":
					return setNotes(root, false)
				default:
					return fmt.Errorf("value must be on or off")
				}
			}},
		}
		if *jsonOutput {
			m := map[string]string{}
			for _, s := range settings {
				m[s.Key] = s.Value
			}
			return json.NewEncoder(c.OutOrStdout()).Encode(m)
		}
		for _, s := range settings {
			if _, err := fmt.Fprintf(c.OutOrStdout(), "%s = %s\n", s.Key, s.Value); err != nil {
				return err
			}
		}
		// Interactive prompt only when stdin is not a pipe (best-effort).
		if info, err := os.Stdin.Stat(); err == nil && info.Mode()&os.ModeCharDevice != 0 {
			reader := bufio.NewReader(os.Stdin)
			for _, s := range settings {
				if _, err := fmt.Fprintf(c.OutOrStdout(), "Change %s? (leave blank to keep %s): ", s.Key, s.Value); err != nil {
					return err
				}
				line, _ := reader.ReadString('\n')
				v := strings.TrimSpace(line)
				if v == "" {
					continue
				}
				if err := s.Apply(v); err != nil {
					return err
				}
			}
		}
		return nil
	}}
}
