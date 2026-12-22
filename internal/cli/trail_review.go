package cli

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/UseTrace-SI/trace-cli/internal/engine"
	"github.com/UseTrace-SI/trace-cli/internal/oplog"
	"github.com/UseTrace-SI/trace-cli/internal/review"
	"github.com/spf13/cobra"
)

// trailFindingStatuses is the lifecycle of a review finding attached to a
// trail. A finding keeps its status when a later review reports it again,
// except that a re-reported addressed finding returns to open. "addressed"
// means a confirming follow-up review no longer reports it; it is evidence
// for an explicit resolution, never an automatic one.
var trailFindingStatuses = []string{"open", "addressed", "resolved", "dismissed"}

func validTrailFindingStatus(status string) bool {
	for _, s := range trailFindingStatuses {
		if s == status {
			return true
		}
	}
	return false
}

type trailFinding struct {
	FindingID string `json:"finding_id"`
	Severity  string `json:"severity"`
	Summary   string `json:"summary"`
	File      string `json:"file,omitempty"`
	Line      int    `json:"line,omitempty"`
	Status    string `json:"status"`
	// ReviewHead and ReviewPullRequest identify the review that recorded the
	// finding. AddressedHead is the follow-up review head that confirmed it.
	ReviewHead       string `json:"review_head,omitempty"`
	ReviewRepository string `json:"review_repository,omitempty"`
	ReviewPullNumber int64  `json:"review_pull_number,omitempty"`
	AddressedHead    string `json:"addressed_head,omitempty"`
	AddressedAt      int64  `json:"addressed_at,omitempty"`
	// Rule is the most specific scoped review rule that covered the finding's
	// path, and Agent names the reviewer(s) that reported it. They are the
	// grouping keys of `trail stats`.
	Rule  string `json:"rule,omitempty"`
	Agent string `json:"agent,omitempty"`
}

// trailFindingID is the stable identity of a line-anchored finding: its path,
// start line and normalized title. Severity, reviewer wording and the end of
// the range are left out, so re-reviewing a finding updates its record (and
// keeps a resolved or dismissed status) instead of creating a new one.
func trailFindingID(f review.Finding) string {
	h := sha256.New()
	io.WriteString(h, "trail-finding-v1\x00")
	io.WriteString(h, f.File)
	fmt.Fprintf(h, "\x00%d\x00", f.StartLine)
	io.WriteString(h, strings.ToLower(strings.Join(strings.Fields(f.Title), " ")))
	return hex.EncodeToString(h.Sum(nil))[:16]
}

// loadTrail reads one trail, telling a mistyped ID apart from an empty result.
func loadTrail(e *engine.Engine, trailID string) (trailRecord, error) {
	t := trailRecord{ID: trailID}
	err := e.DB.QueryRow("SELECT title,kind,goal,status,base_step,head_step,created_at,updated_at FROM trails WHERE id=?",
		trailID).Scan(&t.Title, &t.Kind, &t.Goal, &t.Status, &t.BaseStep, &t.HeadStep, &t.CreatedAt, &t.UpdatedAt)
	if err == sql.ErrNoRows {
		return t, fmt.Errorf("trail not found: %s", trailID)
	}
	if err != nil {
		return t, fmt.Errorf("reading trail: %w", err)
	}
	return t, nil
}

// trailReviewMetadata is what a review knows about its findings beyond the
// findings themselves: the reviewed revision, the scoped rules that applied,
// and the reviewers that ran.
type trailReviewMetadata struct {
	revision *reviewRevision
	rules    []reviewRuleSource
	agents   []string
}

// trailFindingRule names the most specific scoped rule that covered file. The
// merged rules are in source order, broadest first, so the last match wins.
// "default" means no scoped rule applied and "no-file" means the finding has
// no location to attribute.
func trailFindingRule(rules []reviewRuleSource, file string) string {
	if file == "" {
		return "no-file"
	}
	rule := "default"
	for _, r := range rules {
		if review.MatchRulePath(r.Scope, file) {
			rule = r.Scope
		}
	}
	return rule
}

// trailFindingAgent names who reported a finding: its reviewers, else the one
// reviewer that ran, else "merged" for several reviewers or "unattributed"
// when the report names nobody.
func trailFindingAgent(f review.Finding, agents []string) string {
	reviewers := append([]string(nil), f.Reviewers...)
	sort.Strings(reviewers)
	unique := reviewers[:0]
	for _, name := range reviewers {
		if name != "" && (len(unique) == 0 || unique[len(unique)-1] != name) {
			unique = append(unique, name)
		}
	}
	if len(unique) > 0 {
		return strings.Join(unique, ",")
	}
	ran := make([]string, 0, len(agents))
	for _, name := range agents {
		if name != "" && !slices.Contains(ran, name) {
			ran = append(ran, name)
		}
	}
	switch len(ran) {
	case 0:
		return "unattributed"
	case 1:
		return ran[0]
	default:
		return "merged"
	}
}

// attachTrailFindings records structured review findings under a trail. An
// existing finding keeps its status, except that an addressed finding returns
// to open when the new review reports it again; its text, severity, rule,
// agent and review evidence are refreshed.
func attachTrailFindings(e *engine.Engine, trailID string, findings []review.Finding, metadata trailReviewMetadata) ([]trailFinding, error) {
	now := time.Now().UnixMilli()
	reviewHead, repository, pullNumber := "", "", int64(0)
	if metadata.revision != nil {
		reviewHead = metadata.revision.Head
		if metadata.revision.PullRequest != nil {
			repository, pullNumber = metadata.revision.PullRequest.Repository, metadata.revision.PullRequest.Number
		}
	}
	tx, err := e.DB.Begin()
	if err != nil {
		return nil, fmt.Errorf("recording trail findings: %w", err)
	}
	defer tx.Rollback()
	attached := make([]trailFinding, 0, len(findings))
	seen := map[string]bool{}
	for _, f := range findings {
		findingID := trailFindingID(f)
		if seen[findingID] {
			continue
		}
		seen[findingID] = true
		summary := e.Redactor.Text(f.Title)
		rule := trailFindingRule(metadata.rules, f.File)
		agent := trailFindingAgent(f, metadata.agents)
		if _, err := tx.Exec(`INSERT INTO trail_findings(trail_id,finding_id,severity,summary,file,line,status,review_head,review_repository,review_pull_number,rule,agent)
VALUES(?,?,?,?,?,?,'open',?,?,?,?,?)
ON CONFLICT(trail_id,finding_id) DO UPDATE SET
  severity=excluded.severity, summary=excluded.summary, file=excluded.file, line=excluded.line,
  review_head=excluded.review_head, review_repository=excluded.review_repository, review_pull_number=excluded.review_pull_number,
  rule=excluded.rule, agent=excluded.agent,
  status=CASE WHEN trail_findings.status='addressed' THEN 'open' ELSE trail_findings.status END,
  addressed_head=CASE WHEN trail_findings.status='addressed' THEN '' ELSE trail_findings.addressed_head END,
  addressed_at=CASE WHEN trail_findings.status='addressed' THEN 0 ELSE trail_findings.addressed_at END`,
			trailID, findingID, f.Severity, summary, f.File, f.StartLine, reviewHead, repository, pullNumber, rule, agent); err != nil {
			return nil, fmt.Errorf("recording finding %s: %w", findingID, err)
		}
		stored, err := loadTrailFinding(tx, trailID, findingID)
		if err != nil {
			return nil, err
		}
		attached = append(attached, stored)
	}
	// Reading a trail puts it in review unless it was already finished.
	if _, err := tx.Exec("UPDATE trails SET updated_at=?, status=CASE WHEN status='open' THEN 'review' ELSE status END WHERE id=?", now, trailID); err != nil {
		return nil, fmt.Errorf("updating trail: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("recording trail findings: %w", err)
	}
	return attached, nil
}

// rowQuerier is satisfied by *sql.DB and *sql.Tx. Findings are read back
// inside the transaction that wrote them, and by the commands that report
// lifecycle changes.
type rowQuerier interface {
	QueryRow(query string, args ...any) *sql.Row
}

const trailFindingColumns = `finding_id,severity,summary,COALESCE(file,''),COALESCE(line,0),status,
review_head,review_repository,review_pull_number,addressed_head,addressed_at,rule,agent`

// loadTrailFinding reads one stored finding, telling a mistyped ID apart from
// an empty result.
func loadTrailFinding(q rowQuerier, trailID, findingID string) (trailFinding, error) {
	f := trailFinding{FindingID: findingID}
	err := q.QueryRow(`SELECT `+trailFindingColumns+` FROM trail_findings WHERE trail_id=? AND finding_id=?`,
		trailID, findingID).Scan(&f.FindingID, &f.Severity, &f.Summary, &f.File, &f.Line, &f.Status,
		&f.ReviewHead, &f.ReviewRepository, &f.ReviewPullNumber, &f.AddressedHead, &f.AddressedAt, &f.Rule, &f.Agent)
	if err == sql.ErrNoRows {
		return f, fmt.Errorf("finding %s not found in trail %s", findingID, trailID)
	}
	if err != nil {
		return f, fmt.Errorf("reading trail finding: %w", err)
	}
	return f, nil
}

// queryTrailFindings lists a trail's findings by severity, then location.
func queryTrailFindings(db *sql.DB, trailID, status string) ([]trailFinding, error) {
	query := `SELECT ` + trailFindingColumns + `
FROM trail_findings WHERE trail_id=?`
	args := []any{trailID}
	if status != "" {
		query += " AND status=?"
		args = append(args, status)
	}
	query += ` ORDER BY CASE severity WHEN 'critical' THEN 0 WHEN 'high' THEN 1 WHEN 'medium' THEN 2 WHEN 'low' THEN 3 ELSE 4 END,
COALESCE(file,''),COALESCE(line,0),finding_id`
	rows, err := db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	findings := []trailFinding{}
	for rows.Next() {
		var f trailFinding
		if err := rows.Scan(&f.FindingID, &f.Severity, &f.Summary, &f.File, &f.Line, &f.Status,
			&f.ReviewHead, &f.ReviewRepository, &f.ReviewPullNumber, &f.AddressedHead, &f.AddressedAt, &f.Rule, &f.Agent); err != nil {
			return nil, err
		}
		findings = append(findings, f)
	}
	return findings, rows.Err()
}

// loadTrailDetail reads one trail and its findings.
func loadTrailDetail(e *engine.Engine, trailID string) (trailDetail, error) {
	t, err := loadTrail(e, trailID)
	if err != nil {
		return trailDetail{}, err
	}
	findings, err := queryTrailFindings(e.DB.DB, trailID, "")
	if err != nil {
		return trailDetail{}, fmt.Errorf("reading trail findings: %w", err)
	}
	return trailDetail{trailRecord: t, Findings: findings}, nil
}

func trailFindingLocation(f trailFinding) string {
	switch {
	case f.File == "":
		return ""
	case f.Line == 0:
		return f.File
	default:
		return fmt.Sprintf("%s:%d", f.File, f.Line)
	}
}

func printTrailFindings(out io.Writer, findings []trailFinding) error {
	if len(findings) == 0 {
		_, err := fmt.Fprintln(out, "No findings.")
		return err
	}
	for _, f := range findings {
		line := "[" + f.Severity + "]"
		if location := trailFindingLocation(f); location != "" {
			line += " " + location
		}
		line += " " + f.Summary + " (" + f.Status + ") " + f.FindingID
		if _, err := fmt.Fprintln(out, line); err != nil {
			return err
		}
	}
	return nil
}

type trailReviewReport struct {
	TrailID        string         `json:"trail_id"`
	Title          string         `json:"title"`
	Goal           string         `json:"goal"`
	Status         string         `json:"status"`
	BaseStep       int64          `json:"base_step"`
	HeadStep       int64          `json:"head_step"`
	FindingsSource string         `json:"findings_source,omitempty"`
	Findings       []trailFinding `json:"findings"`
}

// trailReviewCommand reuses `trace review` (its flags, target selection and
// sandboxed agent runner) and stores the consolidated structured findings on a
// trail. Review output is captured as JSON; the trail's step range is never
// changed.
func trailReviewCommand(repoPath *string, jsonOutput *bool) *cobra.Command {
	reviewJSON := true
	reviewCmd := reviewCommand(repoPath, &reviewJSON)
	cmd := &cobra.Command{
		Use:   "review <trail> [review flags]",
		Args:  cobra.ExactArgs(1),
		Short: "Review changes and attach structured findings to a trail",
		Long: "Run the same review as `trace review` (whose flags this command accepts) and attach " +
			"the consolidated structured findings to a trail. Re-reviewing updates a finding's text " +
			"and keeps its status. The trail's step range is not changed.",
		RunE: func(c *cobra.Command, args []string) error {
			trailID := args[0]
			root, err := initializedRoot(*repoPath)
			if err != nil {
				return err
			}
			e, err := engine.Open(root)
			if err != nil {
				return err
			}
			defer e.Close()
			if _, err := loadTrail(e, trailID); err != nil {
				return err
			}
			format, _ := reviewCmd.Flags().GetString("format")
			switch format {
			case "text", "markdown", "sarif":
			default:
				return fmt.Errorf("trail review records structured findings; --format %s is not supported", format)
			}
			if *jsonOutput && format != "text" {
				return fmt.Errorf("--json cannot be combined with --format %s", format)
			}
			if noLaunch, _ := reviewCmd.Flags().GetBool("no-launch"); noLaunch {
				return fmt.Errorf("trail review needs a review run; --no-launch is not supported")
			}
			for _, name := range []string{"list-files", "list-sections"} {
				if on, _ := reviewCmd.Flags().GetBool(name); on {
					return fmt.Errorf("trail review needs a review run; --%s is not supported", name)
				}
			}
			// The review always runs in JSON mode so its findings can be
			// stored; a requested Markdown or SARIF rendering is produced
			// from that report after they are attached.
			if err := reviewCmd.Flags().Set("format", "text"); err != nil {
				return err
			}
			var captured bytes.Buffer
			reviewCmd.SetContext(c.Context())
			reviewCmd.SetOut(&captured)
			reviewCmd.SetErr(c.ErrOrStderr())
			reviewCmd.SetArgs([]string{"--structured"})
			reviewErr := reviewCmd.Execute()
			if captured.Len() == 0 {
				if reviewErr != nil {
					return reviewErr
				}
				return fmt.Errorf("review produced no report")
			}
			var report reviewReport
			if err := json.Unmarshal(captured.Bytes(), &report); err != nil {
				return fmt.Errorf("reading review report: %w", err)
			}
			findings := []review.Finding{}
			if report.Findings != nil {
				findings = *report.Findings
			}
			agents := make([]string, 0, len(report.Results))
			for _, result := range report.Results {
				agents = append(agents, result.Agent)
			}
			var rules []reviewRuleSource
			if report.Criteria != nil {
				rules = report.Criteria.Rules
			}
			attached, err := attachTrailFindings(e, trailID, findings, trailReviewMetadata{
				revision: report.Revision, rules: rules, agents: agents,
			})
			if err != nil {
				return err
			}
			trail, err := loadTrail(e, trailID)
			if err != nil {
				return err
			}
			switch {
			case *jsonOutput:
				if err := json.NewEncoder(c.OutOrStdout()).Encode(trailReviewReport{
					TrailID: trailID, Title: trail.Title, Goal: trail.Goal, Status: trail.Status,
					BaseStep: trail.BaseStep, HeadStep: trail.HeadStep,
					FindingsSource: report.FindingsSource, Findings: attached,
				}); err != nil {
					return err
				}
			case format == "markdown":
				rendered := trailRenderReport(report, trail, attached, reviewCmd)
				if _, err := io.WriteString(c.OutOrStdout(), review.Markdown(rendered)); err != nil {
					return err
				}
			case format == "sarif":
				rendered := trailRenderReport(report, trail, attached, reviewCmd)
				data, err := review.SARIF(rendered)
				if err != nil {
					return err
				}
				if _, err := c.OutOrStdout().Write(data); err != nil {
					return err
				}
			default:
				if err := printTrail(c.OutOrStdout(), trail); err != nil {
					return err
				}
				if _, err := fmt.Fprintln(c.OutOrStdout()); err != nil {
					return err
				}
				if err := printTrailFindings(c.OutOrStdout(), attached); err != nil {
					return err
				}
			}
			if reviewErr != nil {
				return fmt.Errorf("reviewing trail %s: %w", trailID, reviewErr)
			}
			return nil
		},
	}
	cmd.Flags().AddFlagSet(reviewCmd.Flags())
	return cmd
}

// trailRenderReport turns a captured review report and the trail it ran for
// into what the Markdown and SARIF renderers show, tying each result to its
// stored trail finding.
func trailRenderReport(report reviewReport, trail trailRecord, findings []trailFinding, reviewCmd *cobra.Command) review.Report {
	agents, _ := reviewCmd.Flags().GetStringSlice("agents")
	if len(agents) == 0 {
		agent, _ := reviewCmd.Flags().GetString("agent")
		agents = []string{agent}
	}
	judge, _ := reviewCmd.Flags().GetString("judge")
	out := renderableReport(report, agents, judge, nil)
	stored := &review.Trail{
		ID: trail.ID, Title: trail.Title, Goal: trail.Goal, Status: trail.Status,
		BaseStep: trail.BaseStep, HeadStep: trail.HeadStep,
		Findings: make([]review.TrailFinding, len(findings)),
	}
	status := make(map[string]string, len(findings))
	for i, f := range findings {
		stored.Findings[i] = review.TrailFinding{ID: f.FindingID, Severity: f.Severity, Summary: f.Summary, File: f.File, Line: f.Line, Status: f.Status}
		status[f.FindingID] = f.Status
	}
	out.Trail = stored
	for i := range out.Findings {
		id := trailFindingID(out.Findings[i])
		if s, ok := status[id]; ok {
			out.Findings[i].TrailFindingID, out.Findings[i].TrailFindingStatus = id, s
		}
	}
	return out
}

// trailFindingsCommand lists the findings attached to a trail.
func trailFindingsCommand(repoPath *string, jsonOutput *bool) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "findings <trail>",
		Args:  cobra.ExactArgs(1),
		Short: "List a trail's review findings",
		RunE: func(c *cobra.Command, args []string) error {
			status, _ := c.Flags().GetString("status")
			if status != "" && !validTrailFindingStatus(status) {
				return fmt.Errorf("invalid finding status %q (want one of %v)", status, trailFindingStatuses)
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
			if _, err := loadTrail(e, args[0]); err != nil {
				return err
			}
			findings, err := queryTrailFindings(e.DB.DB, args[0], status)
			if err != nil {
				return err
			}
			if *jsonOutput {
				return json.NewEncoder(c.OutOrStdout()).Encode(findings)
			}
			return printTrailFindings(c.OutOrStdout(), findings)
		},
	}
	cmd.Flags().String("status", "", "only findings in this status (open, addressed, resolved, dismissed)")
	cmd.AddCommand(trailFindingsGitHubCommand(repoPath, jsonOutput))
	return cmd
}

// trailFindingCommand changes the lifecycle of one finding.
func trailFindingCommand(repoPath *string, jsonOutput *bool) *cobra.Command {
	cmd := &cobra.Command{Use: "finding", Short: "List, show or close a trail's findings"}
	list := trailFindingsCommand(repoPath, jsonOutput)
	cmd.AddCommand(under(list, "list <trail>", ""), trailFindingShowCommand(repoPath, jsonOutput))
	for _, action := range []struct{ use, status, short string }{
		{"resolve", "resolved", "Mark a finding resolved"},
		{"dismiss", "dismissed", "Dismiss a finding"},
	} {
		action := action
		sub := &cobra.Command{
			Use:   action.use + " <trail> <finding-id>",
			Args:  cobra.ExactArgs(2),
			Short: action.short,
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
				f, err := loadTrailFinding(e.DB.DB, args[0], args[1])
				if err != nil {
					return err
				}
				if f.Status != action.status {
					tx, err := e.DB.Begin()
					if err != nil {
						return err
					}
					defer tx.Rollback()
					findingKey := map[string]any{"trail_id": args[0], "finding_id": args[1]}
					beforeFinding, err := oplog.SnapshotRow(c.Context(), tx, "trail_findings", findingKey)
					if err != nil {
						return err
					}
					beforeTrail, err := oplog.SnapshotRow(c.Context(), tx, "trails", map[string]any{"id": args[0]})
					if err != nil {
						return err
					}
					if _, err := tx.Exec("UPDATE trail_findings SET status=? WHERE trail_id=? AND finding_id=?", action.status, args[0], args[1]); err != nil {
						return fmt.Errorf("updating finding: %w", err)
					}
					if _, err := tx.Exec("UPDATE trails SET updated_at=? WHERE id=?", time.Now().UnixMilli(), args[0]); err != nil {
						return fmt.Errorf("updating trail: %w", err)
					}
					afterFinding, err := oplog.SnapshotRow(c.Context(), tx, "trail_findings", findingKey)
					if err != nil {
						return err
					}
					afterTrail, err := oplog.SnapshotRow(c.Context(), tx, "trails", map[string]any{"id": args[0]})
					if err != nil {
						return err
					}
					if err := recordChanges(c.Context(), tx, "trail finding "+action.use, "finding "+args[1]+" in "+args[0]+": "+f.Status+" -> "+action.status,
						[]oplog.RowChange{
							oplog.Change("trail_findings", []string{"trail_id", "finding_id"}, beforeFinding, afterFinding),
							oplog.Change("trails", []string{"id"}, beforeTrail, afterTrail),
						}); err != nil {
						return err
					}
					if err := tx.Commit(); err != nil {
						return err
					}
				}
				change := trailFindingLifecycle{TrailID: args[0], FindingID: args[1], PreviousStatus: f.Status,
					Status: action.status, Changed: f.Status != action.status, Unchanged: f.Status == action.status}
				if *jsonOutput {
					return json.NewEncoder(c.OutOrStdout()).Encode(change)
				}
				if !change.Changed {
					_, err = fmt.Fprintf(c.OutOrStdout(), "Finding %s in trail %s is already %s. Nothing changed.\n", args[1], args[0], action.status)
					return err
				}
				_, err = fmt.Fprintf(c.OutOrStdout(), "Finding %s in trail %s: %s -> %s\n", args[1], args[0], f.Status, action.status)
				return err
			},
		}
		cmd.AddCommand(sub)
	}
	cmd.AddCommand(trailFindingAddressCommand(repoPath, jsonOutput), trailFindingResolveGitHubCommand(repoPath, jsonOutput))
	return cmd
}
