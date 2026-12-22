package cli

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"

	"github.com/UseTrace-SI/trace-cli/internal/attribution"
	"github.com/UseTrace-SI/trace-cli/internal/engine"
	"github.com/spf13/cobra"
)

// turnAnchor is the stable join key between a recorded turn and its
// checkpoint, in the same `<trace-anchor v="1" session="…" turn="…"/>` shape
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

// stepArg reads a step number, or a turn as an ID or a trace://turn/ reference.
func stepArg(ctx context.Context, e *engine.Engine, arg string) (int64, error) {
	turnID, isRef := attribution.ParseTurnURL(arg)
	if !isRef {
		step, err := strconv.ParseInt(arg, 10, 64)
		if err == nil {
			return step, nil
		}
		if len(arg) != ulidLength {
			return 0, fmt.Errorf("invalid step: %q is not a step number or a turn", arg)
		}
		turnID = arg
	}
	var step int64
	err := e.DB.QueryRowContext(ctx, "SELECT seq FROM keyframes WHERE turn_id=? ORDER BY seq DESC LIMIT 1", turnID).Scan(&step)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, fmt.Errorf("turn %s is not in this checkout's history; it may have been recorded on another machine", turnID)
	}
	if err != nil {
		return 0, fmt.Errorf("finding turn %s: %w", turnID, err)
	}
	return step, nil
}

const ulidLength = 26

// anchorCommand prints the anchor for a step.
func anchorCommand(repoPath *string, jsonOutput *bool) *cobra.Command {
	return &cobra.Command{
		Use:   "anchor <step|turn>",
		Args:  cobra.ExactArgs(1),
		Short: "Print the stable anchor joining a step to its recorded turn",
		RunE: func(c *cobra.Command, args []string) error {
			root, err := initializedRoot(*repoPath)
			if err != nil {
				return err
			}
			e, err := engine.Open(root)
			if err != nil {
				return err
			}
			defer e.Close()
			seq, err := stepArg(c.Context(), e, args[0])
			if err != nil {
				return err
			}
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
