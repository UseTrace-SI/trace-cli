package cli

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/UseTrace-SI/trace-cli/internal/engine"
	"github.com/UseTrace-SI/trace-cli/internal/gitx"
	"github.com/UseTrace-SI/trace-cli/internal/oplog"
	traceotel "github.com/UseTrace-SI/trace-cli/internal/otel"
	"github.com/spf13/cobra"
)

func opCommand(repoPath *string, jsonOutput *bool) *cobra.Command {
	cmd := &cobra.Command{Use: "op", Short: "Inspect and restore the local operation log"}
	var limit int
	logCmd := &cobra.Command{Use: "log", Short: "List recent mutating local operations", Args: cobra.NoArgs, RunE: func(c *cobra.Command, _ []string) error {
		root, err := initializedRoot(*repoPath)
		if err != nil {
			return err
		}
		e, err := engine.Open(root)
		if err != nil {
			return err
		}
		defer e.Close()
		entries, err := oplog.List(c.Context(), e.DB.DB, limit)
		if err != nil {
			return err
		}
		if *jsonOutput {
			return json.NewEncoder(c.OutOrStdout()).Encode(entries)
		}
		if len(entries) == 0 {
			_, err = fmt.Fprintln(c.OutOrStdout(), "No logged operations.")
			return err
		}
		for _, entry := range entries {
			if _, err := fmt.Fprintf(c.OutOrStdout(), "%s  %s  %-18s  %s%s\n", entry.ID,
				time.UnixMilli(entry.At).Format(time.RFC3339), entry.Command, entry.Summary, operationState(entry)); err != nil {
				return err
			}
		}
		return nil
	}}
	logCmd.Flags().IntVar(&limit, "limit", 20, "maximum entries to show (newest first)")

	showCmd := &cobra.Command{Use: "show <id>", Short: "Show one logged operation", Args: cobra.ExactArgs(1), RunE: func(c *cobra.Command, args []string) error {
		root, err := initializedRoot(*repoPath)
		if err != nil {
			return err
		}
		e, err := engine.Open(root)
		if err != nil {
			return err
		}
		defer e.Close()
		entry, err := oplog.Get(c.Context(), e.DB.DB, args[0])
		if err != nil {
			return err
		}
		if *jsonOutput {
			return json.NewEncoder(c.OutOrStdout()).Encode(entry)
		}
		if _, err := fmt.Fprintf(c.OutOrStdout(), "ID %s\nAt %s\nCommand %s\nSummary %s\nReversible %t%s\n",
			entry.ID, time.UnixMilli(entry.At).Format(time.RFC3339), entry.Command, entry.Summary, entry.Reversible, operationState(entry)); err != nil {
			return err
		}
		return nil
	}}

	restoreCmd := &cobra.Command{Use: "restore <id>", Short: "Restore the state before one logged operation", Args: cobra.ExactArgs(1), RunE: func(c *cobra.Command, args []string) error {
		root, err := initializedRoot(*repoPath)
		if err != nil {
			return err
		}
		e, err := engine.Open(root)
		if err != nil {
			return err
		}
		defer e.Close()
		entry, err := oplog.Get(c.Context(), e.DB.DB, args[0])
		if err != nil {
			return err
		}
		if entry.Kind == "undo" || !entry.Reversible {
			return fmt.Errorf("operation %s is not reversible", entry.ID)
		}
		if entry.UndoneBy != "" {
			return fmt.Errorf("operation %s was already undone by %s", entry.ID, entry.UndoneBy)
		}
		summary, undoID, err := restoreAndRecordUndo(c.Context(), e, "trace op restore", entry)
		if err != nil {
			return err
		}
		if *jsonOutput {
			return json.NewEncoder(c.OutOrStdout()).Encode(map[string]any{"id": entry.ID, "restored": true, "summary": summary, "undo_id": undoID})
		}
		_, err = fmt.Fprintf(c.OutOrStdout(), "Restored %s: %s\n", entry.ID, summary)
		return err
	}}
	cmd.AddCommand(logCmd, showCmd, restoreCmd)
	return cmd
}

func undoCommand(repoPath *string, jsonOutput *bool) *cobra.Command {
	var dryRun bool
	cmd := &cobra.Command{Use: "undo", Short: "Undo the last reversible local operation", Args: cobra.NoArgs, RunE: func(c *cobra.Command, _ []string) error {
		root, err := initializedRoot(*repoPath)
		if err != nil {
			return err
		}
		e, err := engine.Open(root)
		if err != nil {
			return err
		}
		defer e.Close()
		entry, err := oplog.LatestReversible(c.Context(), e.DB.DB)
		if err != nil {
			return err
		}
		if dryRun {
			if *jsonOutput {
				return json.NewEncoder(c.OutOrStdout()).Encode(map[string]any{"id": entry.ID, "command": entry.Command, "summary": entry.Summary, "dry_run": true})
			}
			_, err = fmt.Fprintf(c.OutOrStdout(), "Would undo %s: %s\n", entry.ID, entry.Summary)
			return err
		}
		summary, undoID, err := restoreAndRecordUndo(c.Context(), e, "trace undo", entry)
		if err != nil {
			return err
		}
		if *jsonOutput {
			return json.NewEncoder(c.OutOrStdout()).Encode(map[string]any{"id": entry.ID, "undone": true, "summary": summary, "undo_id": undoID})
		}
		_, err = fmt.Fprintf(c.OutOrStdout(), "Undid %s: %s\n", entry.ID, summary)
		return err
	}}
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "show the operation that would be undone")
	return cmd
}

func operationState(entry oplog.Entry) string {
	switch {
	case entry.UndoneBy != "":
		return " [undone]"
	case entry.Kind == "undo":
		return " [undo]"
	case entry.Reversible:
		return " [undoable]"
	default:
		return " [not reversible]"
	}
}

// recordChanges appends the inverse of row mutations recorded in the same
// transaction.
func recordChanges(ctx context.Context, tx *sql.Tx, command, summary string, changes []oplog.RowChange) error {
	_, err := oplog.Record(ctx, tx, oplog.Input{Command: command, Kind: "rows", Summary: summary, Reversible: true,
		Recipe: oplog.Recipe{Type: oplog.RecipeRows, Changes: changes}})
	return err
}

func recordUndo(ctx context.Context, q oplog.Execer, command string, entry oplog.Entry) (string, error) {
	return oplog.Record(ctx, q, oplog.Input{Command: command, Kind: "undo",
		Summary: "undo of " + entry.Command + ": " + entry.Summary, TargetID: entry.ID})
}

// restoreAndRecordUndo applies entry's recipe and records its undo entry.
// Database recipes execute both steps inside one transaction so a crash cannot
// leave an operation restored without marking it undone.
func restoreAndRecordUndo(ctx context.Context, e *engine.Engine, command string, entry oplog.Entry) (string, string, error) {
	recipe, err := oplog.DecodeRecipe(entry.Recipe)
	if err != nil {
		return "", "", err
	}
	switch recipe.Type {
	case oplog.RecipeRows:
		tx, err := e.DB.Begin()
		if err != nil {
			return "", "", err
		}
		defer tx.Rollback()
		if _, err := tx.Exec("PRAGMA defer_foreign_keys=ON"); err != nil {
			return "", "", err
		}
		if err := oplog.RestoreRows(ctx, tx, recipe.Changes); err != nil {
			return "", "", err
		}
		undoID, err := recordUndo(ctx, tx, command, entry)
		if err != nil {
			return "", "", err
		}
		if err := tx.Commit(); err != nil {
			return "", "", err
		}
		return fmt.Sprintf("restored %d row change(s)", len(recipe.Changes)), undoID, nil
	case oplog.RecipeDeleteRows:
		tx, err := e.DB.Begin()
		if err != nil {
			return "", "", err
		}
		defer tx.Rollback()
		if err := oplog.DeleteRows(ctx, tx, recipe.Tables); err != nil {
			return "", "", err
		}
		undoID, err := recordUndo(ctx, tx, command, entry)
		if err != nil {
			return "", "", err
		}
		if err := tx.Commit(); err != nil {
			return "", "", err
		}
		return "removed the imported rows", undoID, nil
	default:
		summary, err := restoreOperation(ctx, e, entry)
		if err != nil {
			return "", "", err
		}
		undoID, err := recordUndo(ctx, e.DB.DB, command, entry)
		if err != nil {
			return "", "", err
		}
		return summary, undoID, nil
	}
}

// restoreOperation applies the recipe stored with a logged operation.
func restoreOperation(ctx context.Context, e *engine.Engine, entry oplog.Entry) (string, error) {
	recipe, err := oplog.DecodeRecipe(entry.Recipe)
	if err != nil {
		return "", err
	}
	switch recipe.Type {
	case oplog.RecipeRows:
		tx, err := e.DB.Begin()
		if err != nil {
			return "", err
		}
		defer tx.Rollback()
		if _, err := tx.Exec("PRAGMA defer_foreign_keys=ON"); err != nil {
			return "", err
		}
		if err := oplog.RestoreRows(ctx, tx, recipe.Changes); err != nil {
			return "", err
		}
		if err := tx.Commit(); err != nil {
			return "", err
		}
		return fmt.Sprintf("restored %d row change(s)", len(recipe.Changes)), nil
	case oplog.RecipeDeleteRows:
		tx, err := e.DB.Begin()
		if err != nil {
			return "", err
		}
		defer tx.Rollback()
		if err := oplog.DeleteRows(ctx, tx, recipe.Tables); err != nil {
			return "", err
		}
		if err := tx.Commit(); err != nil {
			return "", err
		}
		return "removed the imported rows", nil
	case oplog.RecipeConfig:
		if recipe.Key == "otlp-endpoint" {
			if err := traceotel.SetEndpoint(e.Root, recipe.Before); err != nil {
				return "", err
			}
			return "otlp-endpoint " + recipe.Before, nil
		}
		if recipe.Key != "commit-trailer" {
			s, err := findSwitch(recipe.Key)
			if err != nil {
				return "", fmt.Errorf("cannot restore setting %q", recipe.Key)
			}
			if err := s.set(e.Root, recipe.Before == "on"); err != nil {
				return "", err
			}
			return recipe.Key + " " + recipe.Before, nil
		}
		if recipe.Before == "on" {
			err = gitx.EnableTrailer(e.Root)
		} else {
			err = gitx.DisableTrailer(e.Root)
		}
		var manual *gitx.ManualHookError
		if errors.As(err, &manual) {
			return "commit-trailer " + recipe.Before + " (manual hook step pending)", nil
		}
		if err != nil {
			return "", err
		}
		return "commit-trailer " + recipe.Before, nil
	case oplog.RecipeSyncAuto:
		if recipe.AutoSync == nil {
			return "", errors.New("invalid sync recipe")
		}
		cfg, err := readSyncConfig(e.Root)
		if err != nil {
			return "", err
		}
		cfg.AutoSync = *recipe.AutoSync
		if err := writeSyncConfig(loginPath(e.Root), cfg); err != nil {
			return "", err
		}
		return fmt.Sprintf("automatic sync %t", cfg.AutoSync), nil
	case oplog.RecipeRewind:
		_, safety, changed, err := e.UndoRewindApproved(recipe.SafetyStep, false, nil)
		if err != nil {
			return "", err
		}
		summary := fmt.Sprintf("undid rewind at safety step %d (%d files)", recipe.SafetyStep, len(changed))
		if safety > 0 {
			summary += fmt.Sprintf("; new safety step %d", safety)
		}
		return summary, nil
	default:
		return "", fmt.Errorf("operation %s is not reversible", entry.ID)
	}
}
