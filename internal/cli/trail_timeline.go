package cli

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"github.com/UseTrace-SI/trace-cli/internal/engine"
	"github.com/UseTrace-SI/trace-cli/internal/textutil"
	"github.com/spf13/cobra"
)

// trailTimelineEvent is one entry in a trail's timeline: a recorded turn in
// the trail's step range, or an operation-log entry that touched the trail.
// Entire's `trail timeline` shows the same shape: what happened, in order.
type trailTimelineEvent struct {
	At      int64  `json:"at"`
	Kind    string `json:"kind"` // "turn" or "event"
	Summary string `json:"summary"`
	Detail  string `json:"detail,omitempty"`
	Step    int64  `json:"step,omitempty"`
}

func trailTimelineCommand(repoPath *string, jsonOutput *bool) *cobra.Command {
	return &cobra.Command{
		Use:   "timeline <id>",
		Args:  cobra.ExactArgs(1),
		Short: "Show a trail's events in chronological order",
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
			t, err := loadTrail(e, args[0])
			if err != nil {
				return err
			}
			events, err := queryTrailTimeline(e.DB.DB, t)
			if err != nil {
				return fmt.Errorf("reading trail timeline: %w", err)
			}
			if *jsonOutput {
				return json.NewEncoder(c.OutOrStdout()).Encode(events)
			}
			if len(events) == 0 {
				_, err = fmt.Fprintln(c.OutOrStdout(), "No timeline events.")
				return err
			}
			for _, ev := range events {
				detail := ""
				if ev.Detail != "" {
					detail = " — " + ev.Detail
				}
				if _, err := fmt.Fprintf(c.OutOrStdout(), "%s\t%s\t%s%s\n",
					time.UnixMilli(ev.At).Format(time.RFC3339), ev.Kind, ev.Summary, detail); err != nil {
					return err
				}
			}
			return nil
		},
	}
}

func queryTrailTimeline(db *sql.DB, t trailRecord) ([]trailTimelineEvent, error) {
	events := []trailTimelineEvent{}
	// Turns in the trail's step range: the intent is the headline.
	rows, err := db.Query(`SELECT COALESCE(t.seq,0), t.started_at, COALESCE(t.prompt,'')
		FROM turns t
		WHERE EXISTS (SELECT 1 FROM keyframes k WHERE k.turn_id = t.id AND k.seq BETWEEN ? AND ?)
		ORDER BY t.seq`, t.BaseStep, t.HeadStep)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var step, at int64
		var prompt string
		if err := rows.Scan(&step, &at, &prompt); err != nil {
			rows.Close()
			return nil, err
		}
		if intent := textutil.Intent(prompt); intent != "" {
			events = append(events, trailTimelineEvent{At: at, Kind: "turn", Summary: intent, Step: step})
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// Operation-log entries recorded for the trail itself.
	rows, err = db.Query(`SELECT at, command, summary FROM oplog
		WHERE command LIKE 'trail %' AND summary LIKE ?
		ORDER BY at`, "%"+t.ID+"%")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var at int64
		var command, summary string
		if err := rows.Scan(&at, &command, &summary); err != nil {
			return nil, err
		}
		events = append(events, trailTimelineEvent{At: at, Kind: "event", Summary: summary, Detail: command})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// Chronological merge; stable on ties so turns and events interleave
	// by their recorded times.
	for i := 1; i < len(events); i++ {
		for j := i; j > 0 && events[j].At < events[j-1].At; j-- {
			events[j], events[j-1] = events[j-1], events[j]
		}
	}
	return events, nil
}
