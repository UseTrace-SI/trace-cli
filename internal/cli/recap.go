package cli

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/UseTrace-SI/trace-cli/internal/engine"
	"github.com/UseTrace-SI/trace-cli/internal/textutil"
	"github.com/spf13/cobra"
)

type recapWork struct {
	SessionID string `json:"session_id"`
	Agent     string `json:"agent"`
	Step      int64  `json:"step"`
	At        int64  `json:"at"`
	Intent    string `json:"intent"`
}

type recapReport struct {
	Period string `json:"period"`
	activityReport
	TokensIn  int64       `json:"tokens_in"`
	TokensOut int64       `json:"tokens_out"`
	CostUSD   float64     `json:"cost_usd"`
	Work      []recapWork `json:"work"`
}

// recapSince returns the start of a recap period in local time.
func recapSince(period string, now time.Time) time.Time {
	midnight := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	switch period {
	case "week":
		return midnight.AddDate(0, 0, -6)
	case "month":
		return time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, now.Location())
	case "90 days":
		return midnight.AddDate(0, 0, -89)
	}
	return midnight
}

func recapCommand(repoPath *string, jsonOutput *bool) *cobra.Command {
	var day, week, month, ninety bool
	cmd := &cobra.Command{Use: "recap", Short: "Recap what your agents did today, this week or this month", Args: cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			period := "today"
			switch {
			case week:
				period = "week"
			case month:
				period = "month"
			case ninety:
				period = "90 days"
			}
			e, err := openHistory(*repoPath)
			if err != nil {
				return err
			}
			defer e.Close()
			report, err := loadRecap(c, e, period, recapSince(period, time.Now()).UnixMilli())
			if err != nil {
				return err
			}
			if *jsonOutput {
				return json.NewEncoder(c.OutOrStdout()).Encode(report)
			}
			return printRecap(c, report)
		}}
	cmd.Flags().BoolVar(&day, "day", false, "today only (default)")
	cmd.Flags().BoolVar(&week, "week", false, "the last 7 days")
	cmd.Flags().BoolVar(&month, "month", false, "this calendar month")
	cmd.Flags().BoolVar(&ninety, "90", false, "the last 90 days")
	cmd.MarkFlagsMutuallyExclusive("day", "week", "month", "90")
	return cmd
}

func loadRecap(c *cobra.Command, e *engine.Engine, period string, since int64) (recapReport, error) {
	report := recapReport{Period: period, Work: []recapWork{}}
	var err error
	if report.activityReport, err = localActivity(e, since); err != nil {
		return report, err
	}
	if err := e.DB.QueryRowContext(c.Context(), `SELECT COALESCE(SUM(t.tokens_in),0),COALESCE(SUM(t.tokens_out),0),COALESCE(SUM(t.cost_usd),0)
		FROM keyframes k JOIN turns t ON t.id=k.turn_id WHERE k.tag IN ('turn','interrupted') AND k.created_at>=?`, since).
		Scan(&report.TokensIn, &report.TokensOut, &report.CostUSD); err != nil {
		return report, fmt.Errorf("adding up tokens: %w", err)
	}
	rows, err := e.DB.QueryContext(c.Context(), `SELECT s.id,s.agent,k.seq,k.created_at,COALESCE(t.prompt,'')
		FROM keyframes k JOIN turns t ON t.id=k.turn_id JOIN sessions s ON s.id=t.session_id
		WHERE k.tag IN ('turn','interrupted') AND k.created_at>=? ORDER BY k.seq DESC LIMIT 15`, since)
	if err != nil {
		return report, fmt.Errorf("listing recent work: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var work recapWork
		var prompt string
		if err := rows.Scan(&work.SessionID, &work.Agent, &work.Step, &work.At, &prompt); err != nil {
			return report, fmt.Errorf("reading recent work: %w", err)
		}
		work.Intent = textutil.Intent(e.Redactor.Text(prompt))
		report.Work = append(report.Work, work)
	}
	return report, rows.Err()
}

func printRecap(c *cobra.Command, r recapReport) error {
	out := c.OutOrStdout()
	title := map[string]string{"today": "Today", "week": "Last 7 days", "month": "This month", "90 days": "Last 90 days"}[r.Period]
	if r.Turns == 0 {
		_, err := fmt.Fprintf(out, "%s: no recorded agent work.\n", title)
		return err
	}
	tokens := fmt.Sprintf("%d tokens in, %d out", r.TokensIn, r.TokensOut)
	if r.CostUSD > 0 {
		tokens += fmt.Sprintf(", $%.2f", r.CostUSD)
	}
	if _, err := fmt.Fprintf(out, "%s: %d turns in %d sessions, %d files changed\n%s\n\n", title, r.Turns, r.Sessions, r.FilesChanged, tokens); err != nil {
		return err
	}
	for _, agent := range r.Agents {
		if _, err := fmt.Fprintf(out, "  %-14s %d turns\n", agent.Agent, agent.Turns); err != nil {
			return err
		}
	}
	if _, err := fmt.Fprintln(out, "\nLatest work:"); err != nil {
		return err
	}
	for _, work := range r.Work {
		intent := work.Intent
		if intent == "" {
			intent = "(no prompt recorded)"
		}
		if _, err := fmt.Fprintf(out, "  #%-5d %-14s %s\n", work.Step, work.Agent, intent); err != nil {
			return err
		}
	}
	if hidden := r.Turns - len(r.Work); hidden > 0 {
		_, err := fmt.Fprintf(out, "  and %d earlier turns; see trace log\n", hidden)
		return err
	}
	return nil
}
