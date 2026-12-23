package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"strconv"

	"github.com/UseTrace-SI/trace-cli/internal/share"
	"github.com/spf13/cobra"
)

// trailStatusCommand is a named shortcut for `trail update --status`.
func trailStatusCommand(use, short, status string, update *cobra.Command) *cobra.Command {
	return &cobra.Command{Use: use, Short: short, Args: cobra.ExactArgs(1), RunE: func(c *cobra.Command, args []string) error {
		if err := update.Flags().Set("status", status); err != nil {
			return fmt.Errorf("setting trail status: %w", err)
		}
		update.SetContext(c.Context())
		update.SetOut(c.OutOrStdout())
		return update.RunE(update, args)
	}}
}

// trailResumeCommand continues a trail from its latest step.
func trailResumeCommand(repoPath *string, jsonOutput *bool) *cobra.Command {
	cmd := resumeCommand(repoPath, jsonOutput)
	resume := cmd.RunE
	cmd.Use, cmd.Short = "resume <id>", "Continue a trail from its latest step, in the same or another agent"
	cmd.Long = `Continue a trail from its latest step. This is trace resume for the step the
trail ends at: it rewinds the working tree (saving a safety step first) and
starts an agent with a redacted handoff. Use --fork to work in a new worktree,
--no-rewind to keep the files as they are, or --no-launch to only see the plan.`
	_ = cmd.Flags().MarkHidden("session")
	_ = cmd.Flags().MarkHidden("step")
	cmd.RunE = func(c *cobra.Command, args []string) error {
		e, err := openHistory(*repoPath)
		if err != nil {
			return err
		}
		trail, err := loadTrail(e, args[0])
		if closeErr := e.Close(); err == nil {
			err = closeErr
		}
		if err != nil {
			return err
		}
		if err := c.Flags().Set("step", "true"); err != nil {
			return fmt.Errorf("reading trail step: %w", err)
		}
		return resume(c, []string{strconv.FormatInt(trail.HeadStep, 10)})
	}
	return cmd
}

func trailFindingShowCommand(repoPath *string, jsonOutput *bool) *cobra.Command {
	return &cobra.Command{Use: "show <trail> <finding-id>", Short: "Show one finding", Args: cobra.ExactArgs(2), RunE: func(c *cobra.Command, args []string) error {
		e, err := openHistory(*repoPath)
		if err != nil {
			return err
		}
		defer e.Close()
		f, known, err := knownFinding(c.Context(), e, args[0], args[1])
		if err != nil {
			return err
		}
		if *jsonOutput {
			return json.NewEncoder(c.OutOrStdout()).Encode(struct {
				trailFinding
				Disputed bool            `json:"disputed,omitempty"`
				History  []share.Version `json:"history"`
			}{f, known.Disputed, known.History})
		}
		if err := printTrailFindings(c.OutOrStdout(), []trailFinding{f}); err != nil {
			return err
		}
		for _, line := range [][2]string{{"Rule", f.Rule}, {"Agent", f.Agent}, {"Reviewed at", f.ReviewHead}, {"Addressed at", f.AddressedHead}, {"Closed at", f.ClosedHead}, {"Reason", f.Reason}} {
			if line[1] == "" {
				continue
			}
			if _, err := fmt.Fprintf(c.OutOrStdout(), "  %-13s %s\n", line[0], line[1]); err != nil {
				return err
			}
		}
		_, err = io.WriteString(c.OutOrStdout(), known.HistoryText("  "))
		return err
	}}
}
