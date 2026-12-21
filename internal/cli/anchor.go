package cli

import (
	"encoding/json"
	"fmt"
	"strconv"

	"github.com/UseTrace-SI/trace-cli/internal/engine"
	"github.com/spf13/cobra"
)

// turnAnchor is the stable join key between a recorded turn and its
// checkpoint, mirroring Entire's `<entire-anchor v="1" session="…" turn="…"/>`
// marker. It is derived, not stored: session and step identify the turn
// uniquely, so any consumer can rebuild it from `trace show`.
func turnAnchor(sessionID, turnID string, step int64) string {
	if sessionID == "" {
		return ""
	}
	turn := turnID
	if turn == "" {
		turn = strconv.FormatInt(step, 10)
	}
	return fmt.Sprintf(`<trace-anchor v="1" session=%q turn=%q step=%d>`, sessionID, turn, step)
}

// anchorCommand prints the anchor for a step.
func anchorCommand(repoPath *string, jsonOutput *bool) *cobra.Command {
	return &cobra.Command{
		Use:   "anchor <step>",
		Args:  cobra.ExactArgs(1),
		Short: "Print the stable anchor joining a step to its recorded turn",
		RunE: func(c *cobra.Command, args []string) error {
			seq, err := strconv.ParseInt(args[0], 10, 64)
			if err != nil {
				return fmt.Errorf("invalid step: %w", err)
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
			var sessionID, turnID string
			err = e.DB.QueryRow(`SELECT COALESCE(t.session_id,''),COALESCE(t.id,'')
				FROM keyframes k LEFT JOIN turns t ON t.id=k.turn_id WHERE k.seq=?`, seq).
				Scan(&sessionID, &turnID)
			if err != nil {
				return fmt.Errorf("finding step: %w", err)
			}
			anchor := turnAnchor(sessionID, turnID, seq)
			if anchor == "" {
				return fmt.Errorf("step %d has no recorded turn to anchor", seq)
			}
			if *jsonOutput {
				return json.NewEncoder(c.OutOrStdout()).Encode(map[string]any{"step": seq, "anchor": anchor})
			}
			_, err = fmt.Fprintln(c.OutOrStdout(), anchor)
			return err
		},
	}
}
