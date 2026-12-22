package cli

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/UseTrace-SI/trace-cli/internal/adapters/transcriptio"
	"github.com/UseTrace-SI/trace-cli/internal/engine"
	"github.com/UseTrace-SI/trace-cli/internal/interop"
	"github.com/UseTrace-SI/trace-cli/internal/oplog"
	"github.com/UseTrace-SI/trace-cli/internal/textutil"
	"github.com/spf13/cobra"
)

// agentSessionEnv lists the variables agents set for the commands they run,
// naming their own session.
var agentSessionEnv = []struct{ agent, name string }{
	{"claude-code", "CLAUDE_CODE_SESSION_ID"},
	{"codex", "CODEX_THREAD_ID"},
}

// sessionDetail is everything `trace session info` reports about a session.
type sessionDetail struct {
	ID               string  `json:"id"`
	Agent            string  `json:"agent"`
	AgentSessionID   string  `json:"agent_session_id,omitempty"`
	ParentSessionID  string  `json:"parent_session_id,omitempty"`
	Active           bool    `json:"active"`
	StartedAt        int64   `json:"started_at"`
	EndedAt          int64   `json:"ended_at,omitempty"`
	LastActivityAt   int64   `json:"last_activity_at"`
	Turns            int     `json:"turns"`
	Steps            int     `json:"steps"`
	FirstStep        int64   `json:"first_step,omitempty"`
	LastStep         int64   `json:"last_step,omitempty"`
	FilesChanged     int     `json:"files_changed"`
	Models           string  `json:"models,omitempty"`
	Intent           string  `json:"intent,omitempty"`
	TokensIn         int64   `json:"tokens_in"`
	TokensOut        int64   `json:"tokens_out"`
	CacheReadTokens  int64   `json:"cache_read_tokens"`
	CacheWriteTokens int64   `json:"cache_write_tokens"`
	CostUSD          float64 `json:"cost_usd"`
	// Resolution says how `session current` chose the session: "caller" is
	// the session running the command, "latest" only the most recent one.
	Resolution string `json:"resolution,omitempty"`
}

// openHistory opens the initialized repository's history.
func openHistory(repoPath string) (*engine.Engine, error) {
	root, err := initializedRoot(repoPath)
	if err != nil {
		return nil, err
	}
	return engine.Open(root)
}

func loadSessionDetail(ctx context.Context, e *engine.Engine, id string) (sessionDetail, error) {
	d := sessionDetail{ID: id}
	err := e.DB.QueryRowContext(ctx, `SELECT agent,COALESCE(agent_sid,''),COALESCE(parent_session_id,''),started_at,COALESCE(ended_at,0),ended_at IS NULL
		FROM sessions WHERE id=?`, id).Scan(&d.Agent, &d.AgentSessionID, &d.ParentSessionID, &d.StartedAt, &d.EndedAt, &d.Active)
	if err != nil {
		return d, fmt.Errorf("reading session: %w", err)
	}
	if err := e.DB.QueryRowContext(ctx, `SELECT COUNT(*),COALESCE(SUM(tokens_in),0),COALESCE(SUM(tokens_out),0),
		COALESCE(SUM(cache_read_tokens),0),COALESCE(SUM(cache_write_tokens),0),COALESCE(SUM(cost_usd),0),
		COALESCE(GROUP_CONCAT(DISTINCT NULLIF(model,'')),''),COALESCE(MAX(COALESCE(ended_at,started_at)),0)
		FROM turns WHERE session_id=?`, id).Scan(&d.Turns, &d.TokensIn, &d.TokensOut, &d.CacheReadTokens, &d.CacheWriteTokens,
		&d.CostUSD, &d.Models, &d.LastActivityAt); err != nil {
		return d, fmt.Errorf("reading session turns: %w", err)
	}
	d.LastActivityAt = max(d.LastActivityAt, d.StartedAt)
	if err := e.DB.QueryRowContext(ctx, `SELECT COUNT(*),COALESCE(MIN(k.seq),0),COALESCE(MAX(k.seq),0)
		FROM keyframes k JOIN turns t ON t.id=k.turn_id WHERE t.session_id=?`, id).Scan(&d.Steps, &d.FirstStep, &d.LastStep); err != nil {
		return d, fmt.Errorf("reading session steps: %w", err)
	}
	if err := e.DB.QueryRowContext(ctx, `SELECT COUNT(DISTINCT o.path) FROM ops o JOIN turns t ON t.id=o.turn_id
		WHERE t.session_id=? AND o.path!='' AND (o.before_hash IS NOT NULL OR o.after_hash IS NOT NULL)`, id).Scan(&d.FilesChanged); err != nil {
		return d, fmt.Errorf("counting session files: %w", err)
	}
	var prompt string
	err = e.DB.QueryRowContext(ctx, `SELECT prompt FROM turns WHERE session_id=? AND COALESCE(prompt,'')!='' ORDER BY seq DESC LIMIT 1`, id).Scan(&prompt)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return d, fmt.Errorf("reading session prompt: %w", err)
	}
	d.Intent = textutil.Intent(e.Redactor.Text(prompt))
	return d, nil
}

func printSessionDetail(c *cobra.Command, d sessionDetail) error {
	state := "active"
	if !d.Active {
		state = "ended " + formatUnixMillis(d.EndedAt)
	}
	lines := []string{
		fmt.Sprintf("Session  %s", d.ID),
		fmt.Sprintf("Agent    %s", d.Agent),
		fmt.Sprintf("State    %s", state),
		fmt.Sprintf("Started  %s", formatUnixMillis(d.StartedAt)),
	}
	if d.Models != "" {
		lines = append(lines, "Model    "+strings.ReplaceAll(d.Models, ",", ", "))
	}
	steps := "none"
	if d.Steps > 0 {
		steps = fmt.Sprintf("%d (%d..%d)", d.Steps, d.FirstStep, d.LastStep)
	}
	lines = append(lines,
		fmt.Sprintf("Turns    %d", d.Turns),
		"Steps    "+steps,
		fmt.Sprintf("Files    %d changed", d.FilesChanged),
		"Tokens   "+sessionTokens(d))
	if d.Intent != "" {
		lines = append(lines, "Latest   "+d.Intent)
	}
	switch d.Resolution {
	case "caller":
		lines = append(lines, "Resolved the agent session running this command")
	case "latest":
		lines = append(lines, "Resolved the most recently active session here, not necessarily yours")
	}
	_, err := fmt.Fprintln(c.OutOrStdout(), strings.Join(lines, "\n"))
	return err
}

func sessionTokens(d sessionDetail) string {
	text := fmt.Sprintf("%d in, %d out", d.TokensIn, d.TokensOut)
	if d.CacheReadTokens > 0 || d.CacheWriteTokens > 0 {
		text += fmt.Sprintf(" (cache %d read, %d write)", d.CacheReadTokens, d.CacheWriteTokens)
	}
	if d.CostUSD > 0 {
		text += fmt.Sprintf(", $%.4f", d.CostUSD)
	}
	return text
}

func sessionInfoCommand(repoPath *string, jsonOutput *bool) *cobra.Command {
	return &cobra.Command{Use: "info <session>", Short: "Show one session's state, steps, files and tokens", Args: cobra.ExactArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			e, err := openHistory(*repoPath)
			if err != nil {
				return err
			}
			defer e.Close()
			id, err := e.FindSession(args[0])
			if err != nil {
				return err
			}
			d, err := loadSessionDetail(c.Context(), e, id)
			if err != nil {
				return err
			}
			if *jsonOutput {
				return json.NewEncoder(c.OutOrStdout()).Encode(d)
			}
			return printSessionDetail(c, d)
		}}
}

// currentSession finds the agent session running this command, or else the
// most recently active one.
func currentSession(ctx context.Context, e *engine.Engine) (id, resolution string, err error) {
	for _, env := range agentSessionEnv {
		sid := os.Getenv(env.name)
		if sid == "" {
			continue
		}
		err := e.DB.QueryRowContext(ctx, `SELECT id FROM sessions WHERE agent=? AND agent_sid=? ORDER BY started_at DESC LIMIT 1`, env.agent, sid).Scan(&id)
		if err == nil {
			return id, "caller", nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return "", "", fmt.Errorf("finding the calling session: %w", err)
		}
	}
	err = e.DB.QueryRowContext(ctx, `SELECT s.id FROM sessions s LEFT JOIN turns t ON t.session_id=s.id GROUP BY s.id
		ORDER BY s.ended_at IS NULL DESC, MAX(COALESCE(t.ended_at,t.started_at,s.started_at)) DESC, s.id DESC LIMIT 1`).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", errors.New("no recorded sessions in this repository yet")
	}
	if err != nil {
		return "", "", fmt.Errorf("finding the latest session: %w", err)
	}
	return id, "latest", nil
}

func sessionCurrentCommand(repoPath *string, jsonOutput *bool) *cobra.Command {
	return &cobra.Command{Use: "current", Short: "Show the session running this command, or the most recent one here", Args: cobra.NoArgs,
		Long: `Show the session running this command, or the most recent one here.

Claude Code and Codex name their session in the environment of the commands
they run, so an agent that runs this sees its own session. Otherwise the most
recently active session is shown. The "Resolved" line, or "resolution" with
--json, says which: "caller" or "latest".`,
		RunE: func(c *cobra.Command, _ []string) error {
			e, err := openHistory(*repoPath)
			if err != nil {
				return err
			}
			defer e.Close()
			id, resolution, err := currentSession(c.Context(), e)
			if err != nil {
				return err
			}
			d, err := loadSessionDetail(c.Context(), e, id)
			if err != nil {
				return err
			}
			d.Resolution = resolution
			if *jsonOutput {
				return json.NewEncoder(c.OutOrStdout()).Encode(d)
			}
			return printSessionDetail(c, d)
		}}
}

func sessionTokensCommand(repoPath *string, jsonOutput *bool) *cobra.Command {
	return &cobra.Command{Use: "tokens [session]", Short: "Show the tokens and cost of one session (default: the current one)", Args: cobra.MaximumNArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			e, err := openHistory(*repoPath)
			if err != nil {
				return err
			}
			defer e.Close()
			var id string
			if len(args) == 1 {
				id, err = e.FindSession(args[0])
			} else {
				id, _, err = currentSession(c.Context(), e)
			}
			if err != nil {
				return err
			}
			d, err := loadSessionDetail(c.Context(), e, id)
			if err != nil {
				return err
			}
			if *jsonOutput {
				return json.NewEncoder(c.OutOrStdout()).Encode(map[string]any{"session_id": d.ID, "agent": d.Agent, "turns": d.Turns,
					"tokens_in": d.TokensIn, "tokens_out": d.TokensOut, "cache_read_tokens": d.CacheReadTokens,
					"cache_write_tokens": d.CacheWriteTokens, "cost_usd": d.CostUSD})
			}
			_, err = fmt.Fprintf(c.OutOrStdout(), "%s  %s  %d turns  %s\n", d.ID, d.Agent, d.Turns, sessionTokens(d))
			return err
		}}
}

func sessionStopCommand(repoPath *string, jsonOutput *bool) *cobra.Command {
	var all bool
	cmd := &cobra.Command{Use: "stop [session]", Short: "Mark a session that never ended as ended", Args: cobra.MaximumNArgs(1),
		Long: `Mark a session as ended, for one that still shows as active after its agent
crashed or was closed. This changes only Trace's record: it does not stop the
agent, and a session whose agent sends more events becomes active again.`,
		RunE: func(c *cobra.Command, args []string) error {
			if all == (len(args) == 1) {
				return errors.New("name one session, or pass --all for every active session")
			}
			e, err := openHistory(*repoPath)
			if err != nil {
				return err
			}
			defer e.Close()
			target := ""
			if !all {
				if target, err = e.FindSession(args[0]); err != nil {
					return err
				}
			}
			stopped, err := e.EndSessions(c.Context(), target, time.Now().UnixMilli())
			if err != nil {
				return err
			}
			if len(stopped) > 0 {
				if _, err := oplog.Record(c.Context(), e.DB.DB, oplog.Input{Command: "session stop", Kind: "session",
					Summary: fmt.Sprintf("marked %d sessions as ended", len(stopped))}); err != nil {
					return err
				}
			}
			if *jsonOutput {
				return json.NewEncoder(c.OutOrStdout()).Encode(map[string]any{"stopped": nonNil(stopped)})
			}
			if len(stopped) == 0 {
				_, err = fmt.Fprintln(c.OutOrStdout(), "Nothing to stop: no matching session is active.")
				return err
			}
			for _, id := range stopped {
				if _, err := fmt.Fprintf(c.OutOrStdout(), "Marked %s as ended.\n", id); err != nil {
					return err
				}
			}
			return nil
		}}
	cmd.Flags().BoolVar(&all, "all", false, "mark every active session as ended")
	return cmd
}

var claudeSessionID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]{7,63}$`)

// findClaudeTranscript looks for a session in Claude Code's own store.
func findClaudeTranscript(sessionID string) (string, error) {
	var stores []string
	if dir := os.Getenv("CLAUDE_CONFIG_DIR"); dir != "" {
		stores = append(stores, dir)
	}
	if home, err := os.UserHomeDir(); err == nil {
		stores = append(stores, filepath.Join(home, ".claude"))
	}
	for _, store := range stores {
		projects, err := os.ReadDir(filepath.Join(store, "projects"))
		if err != nil {
			continue
		}
		for _, project := range projects {
			path := filepath.Join(store, "projects", project.Name(), sessionID+".jsonl")
			if info, err := os.Lstat(path); err == nil && info.Mode().IsRegular() {
				return path, nil
			}
		}
	}
	return "", fmt.Errorf("no Claude Code transcript found for session %q; pass its file with --path", sessionID)
}

func sessionAttachCommand(repoPath *string, jsonOutput *bool) *cobra.Command {
	var path string
	cmd := &cobra.Command{Use: "attach <claude-session-id>", Short: "Add a Claude Code session that Trace did not record", Args: cobra.ExactArgs(1),
		Long: `Add the conversation of a Claude Code session that ran before Trace was
enabled, or while its hooks were missing. Prompts, replies, tool names and the
paths of files it read are added, with secrets redacted.

No steps are created: Trace has no snapshot of the files from that time, so an
attached session can be searched and read but not rewound to. Undo it with
trace undo.`,
		RunE: func(c *cobra.Command, args []string) error {
			sid := args[0]
			if !claudeSessionID.MatchString(sid) {
				return fmt.Errorf("invalid Claude Code session ID %q", sid)
			}
			e, err := openHistory(*repoPath)
			if err != nil {
				return err
			}
			defer e.Close()
			var recorded string
			err = e.DB.QueryRowContext(c.Context(), `SELECT id FROM sessions WHERE agent='claude-code' AND agent_sid IN (?,?) LIMIT 1`,
				sid, "import:claude-code:"+sid).Scan(&recorded)
			if err == nil {
				return fmt.Errorf("session %s is already in the history as %s", sid, recorded)
			}
			if !errors.Is(err, sql.ErrNoRows) {
				return fmt.Errorf("checking recorded sessions: %w", err)
			}
			if path == "" {
				if path, err = findClaudeTranscript(sid); err != nil {
					return err
				}
			}
			file, _, err := transcriptio.OpenRegularNoFollow(path)
			if err != nil {
				return fmt.Errorf("opening Claude Code transcript: %w", err)
			}
			defer file.Close()
			conversation, skipped, err := interop.ClaudeConversation(sid, file)
			if err != nil {
				return err
			}
			root := e.Root
			if real, err := filepath.EvalSymlinks(root); err == nil {
				root = real
			}
			if conversation.Worktree == "" || !insideDir(root, conversation.Worktree) {
				return fmt.Errorf("session %s ran in %q, not in this repository", sid, conversation.Worktree)
			}
			for i := range conversation.Turns {
				conversation.Turns[i].FilesRead = repoFiles(root, conversation.Turns[i].FilesRead)
			}
			report, err := interop.ImportConversations(c.Context(), e.DB.DB, e.Root, []interop.ImportedConversation{conversation})
			if err != nil {
				return err
			}
			if len(report.Inserted) == 0 {
				return fmt.Errorf("session %s is already in the history", sid)
			}
			if _, err := oplog.Record(c.Context(), e.DB.DB, oplog.Input{Command: "session attach", Kind: "import",
				Summary: fmt.Sprintf("attached Claude Code session %s with %d turns", sid, report.Turns), Reversible: true,
				Recipe: oplog.Recipe{Type: oplog.RecipeDeleteRows, Tables: report.Inserted}}); err != nil {
				return err
			}
			id := report.Inserted["sessions"][0]
			if *jsonOutput {
				return json.NewEncoder(c.OutOrStdout()).Encode(map[string]any{"session_id": id, "agent_session_id": sid,
					"turns": report.Turns, "messages": report.Messages, "skipped_lines": skipped})
			}
			if _, err := fmt.Fprintf(c.OutOrStdout(), "Attached %s: %d turns and %d messages.\n", id, report.Turns, report.Messages); err != nil {
				return err
			}
			if skipped > 0 {
				_, err = fmt.Fprintf(c.OutOrStdout(), "%d lines could not be read and were left out.\n", skipped)
			}
			return err
		}}
	cmd.Flags().StringVar(&path, "path", "", "transcript file (default: found by its ID in Claude Code's own folder)")
	return cmd
}
