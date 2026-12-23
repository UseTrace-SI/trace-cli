package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"time"

	"github.com/UseTrace-SI/trace-cli/internal/engine"
	"github.com/UseTrace-SI/trace-cli/internal/id"
	"github.com/UseTrace-SI/trace-cli/internal/oplog"
	"github.com/UseTrace-SI/trace-cli/internal/store"
	"github.com/spf13/cobra"
)

// trailStatuses is the lifecycle a trail can be in. Open trails are being
// collected, review trails are being reviewed, done and closed trails are
// finished (closed means abandoned without review).
var trailStatuses = []string{"open", "review", "done", "closed"}

func validTrailStatus(status string) bool {
	for _, s := range trailStatuses {
		if s == status {
			return true
		}
	}
	return false
}

type trailRecord struct {
	ID        string `json:"id"`
	Title     string `json:"title"`
	Kind      string `json:"kind"`
	Goal      string `json:"goal"`
	Status    string `json:"status"`
	BaseStep  int64  `json:"base_step"`
	HeadStep  int64  `json:"head_step"`
	CreatedAt int64  `json:"created_at"`
	UpdatedAt int64  `json:"updated_at"`
}

// trailDetail is a trail with its attached findings, as `trail show` reports
// it. The embedded record keeps the existing flat JSON fields.
type trailDetail struct {
	trailRecord
	Findings []trailFinding `json:"findings"`
}

func printTrail(w io.Writer, t trailRecord) error {
	_, err := fmt.Fprintf(w, "Trail %s: %s (%s)\nStatus %s\nGoal %s\nSteps %d..%d\n",
		t.ID, t.Title, t.Kind, t.Status, t.Goal, t.BaseStep, t.HeadStep)
	return err
}

func printTrailDetail(w io.Writer, t trailDetail) error {
	if err := printTrail(w, t.trailRecord); err != nil {
		return err
	}
	if _, err := fmt.Fprintln(w, "Findings:"); err != nil {
		return err
	}
	return printTrailFindings(w, t.Findings)
}

func trailCommand(repoPath *string, jsonOutput *bool) *cobra.Command {
	cmd := &cobra.Command{Use: "trail", Short: "Manage named trails over recorded history"}
	create := &cobra.Command{Use: "create", Short: "Create a trail from the current latest step", RunE: func(c *cobra.Command, _ []string) error {
		title, _ := c.Flags().GetString("title")
		kind, _ := c.Flags().GetString("type")
		goal, _ := c.Flags().GetString("goal")
		if title == "" {
			return fmt.Errorf("title is required")
		}
		if kind == "" {
			kind = "feature"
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
		var base, head int64
		if err := e.DB.QueryRow("SELECT COALESCE(MIN(seq),0),COALESCE(MAX(seq),0) FROM keyframes").Scan(&base, &head); err != nil {
			return err
		}
		var count int64
		if err := e.DB.QueryRow("SELECT COUNT(*) FROM keyframes").Scan(&count); err != nil {
			return err
		}
		if count == 0 {
			return fmt.Errorf("no recorded history to trail")
		}
		title = e.Redactor.Text(title)
		goal = e.Redactor.Text(goal)
		trailID, err := id.New()
		if err != nil {
			return err
		}
		now := time.Now().UnixMilli()
		tx, err := e.DB.Begin()
		if err != nil {
			return err
		}
		defer tx.Rollback()
		before, err := oplog.SnapshotRow(c.Context(), tx, "trails", map[string]any{"id": trailID})
		if err != nil {
			return err
		}
		if _, err := tx.Exec("INSERT INTO trails(id,title,kind,base_step,head_step,created_at,goal,status,updated_at) VALUES(?,?,?,?,?,?,?,?,?)",
			trailID, title, kind, base, head, now, goal, "open", now); err != nil {
			return fmt.Errorf("creating trail: %w", err)
		}
		after, err := oplog.SnapshotRow(c.Context(), tx, "trails", map[string]any{"id": trailID})
		if err != nil {
			return err
		}
		if err := recordChanges(c.Context(), tx, "trail create", "created trail "+trailID,
			[]oplog.RowChange{oplog.Change("trails", []string{"id"}, before, after)}); err != nil {
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
		t := trailRecord{ID: trailID, Title: title, Kind: kind, Goal: goal, Status: "open", BaseStep: base, HeadStep: head, CreatedAt: now, UpdatedAt: now}
		if *jsonOutput {
			return json.NewEncoder(c.OutOrStdout()).Encode(t)
		}
		_, err = fmt.Fprintf(c.OutOrStdout(), "Created trail %s: %s (%s) steps %d..%d\n", trailID, title, kind, base, head)
		return err
	}}
	create.Flags().String("title", "", "trail title")
	create.Flags().String("type", "feature", "trail type")
	create.Flags().String("goal", "", "what the work is trying to do")

	list := &cobra.Command{Use: "list", Short: "List trails", RunE: func(c *cobra.Command, _ []string) error {
		status, _ := c.Flags().GetString("status")
		if status != "" && !validTrailStatus(status) {
			return fmt.Errorf("invalid status %q (want one of %v)", status, trailStatuses)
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
		query := "SELECT id,title,kind,goal,status,base_step,head_step,created_at,updated_at FROM trails"
		var args []any
		if status != "" {
			query += " WHERE status=?"
			args = append(args, status)
		}
		query += " ORDER BY created_at DESC"
		rows, err := e.DB.Query(query, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		trails := []trailRecord{}
		for rows.Next() {
			var t trailRecord
			if err := rows.Scan(&t.ID, &t.Title, &t.Kind, &t.Goal, &t.Status, &t.BaseStep, &t.HeadStep, &t.CreatedAt, &t.UpdatedAt); err != nil {
				return err
			}
			trails = append(trails, t)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		if *jsonOutput {
			return json.NewEncoder(c.OutOrStdout()).Encode(trails)
		}
		if len(trails) == 0 {
			_, err = fmt.Fprintln(c.OutOrStdout(), "No trails.")
			return err
		}
		for _, t := range trails {
			if _, err := fmt.Fprintf(c.OutOrStdout(), "%s  %-24s  %-8s  %-6s  steps %d..%d\n", t.ID, t.Title, t.Kind, t.Status, t.BaseStep, t.HeadStep); err != nil {
				return err
			}
		}
		return nil
	}}
	list.Flags().String("status", "", "only trails in this status")

	show := &cobra.Command{Use: "show <id>", Args: cobra.ExactArgs(1), Short: "Show one trail", RunE: func(c *cobra.Command, args []string) error {
		root, err := initializedRoot(*repoPath)
		if err != nil {
			return err
		}
		e, err := engine.Open(root)
		if err != nil {
			return err
		}
		defer e.Close()
		t, err := loadTrailDetail(e, args[0])
		if err != nil {
			return err
		}
		if *jsonOutput {
			return json.NewEncoder(c.OutOrStdout()).Encode(t)
		}
		return printTrailDetail(c.OutOrStdout(), t)
	}}

	update := &cobra.Command{Use: "update <id>", Args: cobra.ExactArgs(1), Short: "Change a trail's title, goal or status", RunE: func(c *cobra.Command, args []string) error {
		title, _ := c.Flags().GetString("title")
		goal, _ := c.Flags().GetString("goal")
		status, _ := c.Flags().GetString("status")
		if status != "" && !validTrailStatus(status) {
			return fmt.Errorf("invalid status %q (want one of %v)", status, trailStatuses)
		}
		if !c.Flags().Changed("title") && !c.Flags().Changed("goal") && !c.Flags().Changed("status") {
			return fmt.Errorf("nothing to update: pass --title, --goal or --status")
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
		sets := "updated_at=?"
		values := []any{time.Now().UnixMilli()}
		if c.Flags().Changed("title") {
			sets += ",title=?"
			values = append(values, e.Redactor.Text(title))
		}
		if c.Flags().Changed("goal") {
			sets += ",goal=?"
			values = append(values, e.Redactor.Text(goal))
		}
		if status != "" {
			sets += ",status=?"
			values = append(values, status)
		}
		values = append(values, args[0])
		tx, err := e.DB.Begin()
		if err != nil {
			return err
		}
		defer tx.Rollback()
		before, err := oplog.SnapshotRow(c.Context(), tx, "trails", map[string]any{"id": args[0]})
		if err != nil {
			return err
		}
		res, err := tx.Exec("UPDATE trails SET "+sets+" WHERE id=?", values...)
		if err != nil {
			return fmt.Errorf("updating trail: %w", err)
		}
		if n, err := res.RowsAffected(); err != nil {
			return err
		} else if n == 0 {
			return fmt.Errorf("trail not found: %s", args[0])
		}
		if err := store.RecordUpdate(tx, "trails", args[0]); err != nil {
			return err
		}
		after, err := oplog.SnapshotRow(c.Context(), tx, "trails", map[string]any{"id": args[0]})
		if err != nil {
			return err
		}
		if err := recordChanges(c.Context(), tx, "trail update", "updated trail "+args[0],
			[]oplog.RowChange{oplog.Change("trails", []string{"id"}, before, after)}); err != nil {
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
		if *jsonOutput {
			return json.NewEncoder(c.OutOrStdout()).Encode(map[string]any{"id": args[0], "updated": true})
		}
		_, err = fmt.Fprintf(c.OutOrStdout(), "Updated trail %s\n", args[0])
		return err
	}}
	update.Flags().String("title", "", "new title")
	update.Flags().String("goal", "", "new goal")
	update.Flags().String("status", "", "new status (open, review, done, closed)")

	closeCmd := &cobra.Command{Use: "close <id>", Args: cobra.ExactArgs(1), Short: "Finish a trail", RunE: func(c *cobra.Command, args []string) error {
		status, _ := c.Flags().GetString("status")
		if status == "" {
			status = "done"
		}
		if status != "done" && status != "closed" {
			return fmt.Errorf("invalid close status %q (want done or closed)", status)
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
		tx, err := e.DB.Begin()
		if err != nil {
			return err
		}
		defer tx.Rollback()
		before, err := oplog.SnapshotRow(c.Context(), tx, "trails", map[string]any{"id": args[0]})
		if err != nil {
			return err
		}
		res, err := tx.Exec("UPDATE trails SET status=?, updated_at=? WHERE id=?", status, time.Now().UnixMilli(), args[0])
		if err != nil {
			return fmt.Errorf("closing trail: %w", err)
		}
		if n, err := res.RowsAffected(); err != nil {
			return err
		} else if n == 0 {
			return fmt.Errorf("trail not found: %s", args[0])
		}
		if err := store.RecordUpdate(tx, "trails", args[0]); err != nil {
			return err
		}
		after, err := oplog.SnapshotRow(c.Context(), tx, "trails", map[string]any{"id": args[0]})
		if err != nil {
			return err
		}
		if err := recordChanges(c.Context(), tx, "trail close", "closed trail "+args[0]+" as "+status,
			[]oplog.RowChange{oplog.Change("trails", []string{"id"}, before, after)}); err != nil {
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
		if *jsonOutput {
			return json.NewEncoder(c.OutOrStdout()).Encode(map[string]any{"id": args[0], "status": status})
		}
		_, err = fmt.Fprintf(c.OutOrStdout(), "Trail %s is now %s\n", args[0], status)
		return err
	}}
	closeCmd.Flags().String("status", "done", "final status (done or closed)")

	extend := &cobra.Command{Use: "extend <id>", Args: cobra.ExactArgs(1), Short: "Extend a trail to the latest recorded step", RunE: func(c *cobra.Command, args []string) error {
		root, err := initializedRoot(*repoPath)
		if err != nil {
			return err
		}
		e, err := engine.Open(root)
		if err != nil {
			return err
		}
		defer e.Close()
		var head int64
		if err := e.DB.QueryRow("SELECT COALESCE(MAX(seq),0) FROM keyframes").Scan(&head); err != nil {
			return err
		}
		tx, err := e.DB.Begin()
		if err != nil {
			return err
		}
		defer tx.Rollback()
		before, err := oplog.SnapshotRow(c.Context(), tx, "trails", map[string]any{"id": args[0]})
		if err != nil {
			return err
		}
		res, err := tx.Exec("UPDATE trails SET head_step=MAX(head_step,?), updated_at=? WHERE id=?", head, time.Now().UnixMilli(), args[0])
		if err != nil {
			return fmt.Errorf("extending trail: %w", err)
		}
		if n, err := res.RowsAffected(); err != nil {
			return err
		} else if n == 0 {
			return fmt.Errorf("trail not found: %s", args[0])
		}
		if err := tx.QueryRow("SELECT head_step FROM trails WHERE id=?", args[0]).Scan(&head); err != nil {
			return fmt.Errorf("reading updated trail head: %w", err)
		}
		if err := store.RecordUpdate(tx, "trails", args[0]); err != nil {
			return err
		}
		after, err := oplog.SnapshotRow(c.Context(), tx, "trails", map[string]any{"id": args[0]})
		if err != nil {
			return err
		}
		if err := recordChanges(c.Context(), tx, "trail extend", "extended trail "+args[0],
			[]oplog.RowChange{oplog.Change("trails", []string{"id"}, before, after)}); err != nil {
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
		if *jsonOutput {
			return json.NewEncoder(c.OutOrStdout()).Encode(map[string]any{"id": args[0], "head_step": head})
		}
		_, err = fmt.Fprintf(c.OutOrStdout(), "Trail %s extended to step %d\n", args[0], head)
		return err
	}}

	cmd.AddCommand(create, list, show, update, closeCmd, extend, trailTimelineCommand(repoPath, jsonOutput),
		trailReviewCommand(repoPath, jsonOutput), trailFindingsCommand(repoPath, jsonOutput), trailFindingCommand(repoPath, jsonOutput),
		trailEvalCommand(repoPath, jsonOutput), trailEvalsCommand(repoPath, jsonOutput), trailGateCommand(repoPath, jsonOutput),
		trailStatsCommand(repoPath, jsonOutput), trailStackCommand(repoPath, jsonOutput), trailWatchCommand(repoPath, jsonOutput), trailOpenCommand(repoPath, jsonOutput),
		trailStatusCommand("ready <id>", "Mark a trail ready for review", "review", update),
		trailStatusCommand("reopen <id>", "Reopen a finished trail", "open", update), trailResumeCommand(repoPath, jsonOutput))
	return cmd
}
