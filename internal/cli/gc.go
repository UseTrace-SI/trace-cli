package cli

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/UseTrace-SI/trace-cli/internal/engine"
	"github.com/UseTrace-SI/trace-cli/internal/oplog"
	"github.com/spf13/cobra"
)

func gcCommand(repoPath *string, jsonOutput *bool) *cobra.Command {
	var days int
	var dryRun bool
	var minBlobAge time.Duration
	cmd := &cobra.Command{Use: "gc", Short: "Remove expired local history", RunE: func(c *cobra.Command, _ []string) error {
		root, err := initializedRoot(*repoPath)
		if err != nil {
			return err
		}
		if minBlobAge < 0 {
			return fmt.Errorf("min-blob-age must be nonnegative")
		}
		e, err := engine.Open(root)
		if err != nil {
			return err
		}
		defer e.Close()
		result, err := e.GCWith(engine.GCOptions{KeepDays: days, DryRun: dryRun, MinBlobAge: minBlobAge})
		if err != nil {
			return err
		}
		if !dryRun {
			if err := oplog.Trim(c.Context(), e.DB.DB, oplog.DefaultRetention); err != nil {
				return err
			}
		}
		if *jsonOutput {
			return json.NewEncoder(c.OutOrStdout()).Encode(result)
		}
		if _, err := fmt.Fprintf(c.OutOrStdout(), "Removed %d keyframes and %d blobs\n", result.RemovedKeyframes, result.RemovedBlobs); err != nil {
			return err
		}
		if result.BusyBlobs > 0 {
			_, err = fmt.Fprintf(c.OutOrStdout(), "Kept %d unused blobs another process has open; the next gc removes them\n", result.BusyBlobs)
		}
		return err
	}}
	cmd.Flags().IntVar(&days, "keep-days", 30, "retain history for this many days")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "show planned deletion")
	cmd.Flags().DurationVar(&minBlobAge, "min-blob-age", 10*time.Minute, "protect recently written blobs from concurrent capture")
	return cmd
}
