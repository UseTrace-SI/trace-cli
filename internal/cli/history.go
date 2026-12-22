package cli

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/UseTrace-SI/trace-cli/internal/blob"
	"github.com/UseTrace-SI/trace-cli/internal/daemon"
	"github.com/UseTrace-SI/trace-cli/internal/engine"
	"github.com/UseTrace-SI/trace-cli/internal/oplog"
	"github.com/UseTrace-SI/trace-cli/internal/redact"
	"github.com/UseTrace-SI/trace-cli/internal/textutil"
	"github.com/spf13/cobra"
)

type logRow struct {
	Step         int64  `json:"step"`
	Time         int64  `json:"time"`
	Agent        string `json:"agent"`
	Prompt       string `json:"prompt"`
	Intent       string `json:"intent"`
	FilesChanged int    `json:"files_changed"`
	Tag          string `json:"tag"`
}

func logCommand(repoPath *string, jsonOutput *bool) *cobra.Command {
	return &cobra.Command{Use: "log", Short: "List saved steps, oldest first", RunE: func(c *cobra.Command, _ []string) error {
		root, err := initializedRoot(*repoPath)
		if err != nil {
			return err
		}
		e, err := engine.Open(root)
		if err != nil {
			return err
		}
		defer e.Close()
		rows, err := e.DB.Query(`WITH changed AS (
			SELECT turn_id,COUNT(DISTINCT path) AS files_changed FROM ops
			WHERE path!='' AND (before_hash IS NOT NULL OR after_hash IS NOT NULL) GROUP BY turn_id)
			SELECT k.seq,k.created_at,COALESCE(s.agent,''),COALESCE(t.prompt,''),COALESCE(k.tag,''),COALESCE(changed.files_changed,0)
			FROM keyframes k LEFT JOIN turns t ON t.id=k.turn_id LEFT JOIN sessions s ON s.id=t.session_id
			LEFT JOIN changed ON changed.turn_id=t.id ORDER BY k.seq`)
		if err != nil {
			return fmt.Errorf("querying history: %w", err)
		}
		defer rows.Close()
		var out []logRow
		for rows.Next() {
			var r logRow
			if err := rows.Scan(&r.Step, &r.Time, &r.Agent, &r.Prompt, &r.Tag, &r.FilesChanged); err != nil {
				return fmt.Errorf("reading history: %w", err)
			}
			r.Intent = textutil.Intent(r.Prompt)
			r.Prompt = textutil.Truncate(r.Prompt, 60)
			out = append(out, r)
		}
		if err := rows.Err(); err != nil {
			return fmt.Errorf("reading history: %w", err)
		}
		if err := rows.Close(); err != nil {
			return fmt.Errorf("closing history query: %w", err)
		}
		if *jsonOutput {
			return json.NewEncoder(c.OutOrStdout()).Encode(out)
		}
		for _, r := range out {
			if r.Intent == "" && r.Agent != "" {
				r.Intent = noPrompt
			}
			if r.Tag == engine.TagInterrupted {
				r.Intent += " (interrupted)"
			}
			if accessible() {
				if _, err := fmt.Fprintf(c.OutOrStdout(), "Step %d at %s by %s, %d files changed. Intent: %s\n", r.Step, time.UnixMilli(r.Time).Format(time.RFC3339), r.Agent, r.FilesChanged, r.Intent); err != nil {
					return err
				}
				continue
			}
			if _, err := fmt.Fprintf(c.OutOrStdout(), "%d\t%s\t%s\t%d files\t%s\n", r.Step, time.UnixMilli(r.Time).Format(time.RFC3339), r.Agent, r.FilesChanged, r.Intent); err != nil {
				return err
			}
		}
		return nil
	}}
}

const maxBlobTextBytes = 1 << 20

// blobTextLimited returns at most maxBlobTextBytes of a blob and reports
// whether content was omitted.
func blobTextLimited(bs *blob.Store, h blob.Hash) (string, bool, error) {
	if h == "" {
		return "", false, nil
	}
	r, err := bs.Get(h)
	if err != nil {
		return "", false, err
	}
	defer r.Close()
	b, err := io.ReadAll(io.LimitReader(r, maxBlobTextBytes+1))
	if err != nil {
		return "", false, err
	}
	if len(b) > maxBlobTextBytes {
		return textutil.TruncateBytes(string(b), maxBlobTextBytes), true, nil
	}
	return string(b), false, nil
}

func unifiedDiff(path, before, after string) string {
	if before == after {
		return ""
	}
	a := strings.Split(strings.TrimSuffix(before, "\n"), "\n")
	b := strings.Split(strings.TrimSuffix(after, "\n"), "\n")
	if before == "" {
		a = nil
	}
	if after == "" {
		b = nil
	}
	var s strings.Builder
	fmt.Fprintf(&s, "--- a/%s\n+++ b/%s\n@@ -1,%d +1,%d @@\n", path, path, len(a), len(b))
	if len(a) > 2000 || len(b) > 2000 {
		for _, line := range a {
			fmt.Fprintf(&s, "-%s\n", line)
		}
		for _, line := range b {
			fmt.Fprintf(&s, "+%s\n", line)
		}
		return s.String()
	}
	dp := make([][]int, len(a)+1)
	for i := range dp {
		dp[i] = make([]int, len(b)+1)
	}
	for i := len(a) - 1; i >= 0; i-- {
		for j := len(b) - 1; j >= 0; j-- {
			if a[i] == b[j] {
				dp[i][j] = dp[i+1][j+1] + 1
			} else if dp[i+1][j] >= dp[i][j+1] {
				dp[i][j] = dp[i+1][j]
			} else {
				dp[i][j] = dp[i][j+1]
			}
		}
	}
	for i, j := 0, 0; i < len(a) || j < len(b); {
		if i < len(a) && j < len(b) && a[i] == b[j] {
			fmt.Fprintf(&s, " %s\n", a[i])
			i++
			j++
		} else if i < len(a) && (j == len(b) || dp[i+1][j] >= dp[i][j+1]) {
			fmt.Fprintf(&s, "-%s\n", a[i])
			i++
		} else {
			fmt.Fprintf(&s, "+%s\n", b[j])
			j++
		}
	}
	return s.String()
}

func showCommand(repoPath *string, jsonOutput *bool) *cobra.Command {
	return &cobra.Command{Use: "show <step|turn>", Short: "Show a step's prompt, reasoning, tools and file changes", Args: cobra.ExactArgs(1), RunE: func(c *cobra.Command, args []string) error {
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
		var prompt, reasoning, tools, agent, model, pricingSource, sessionID, turnID string
		var tokensIn, tokensOut, cacheRead, cacheWrite, reasoningTokens int64
		var costUSD float64
		var tag string
		err = e.DB.QueryRow(`SELECT COALESCE(t.prompt,''),COALESCE(t.reasoning,''),COALESCE(t.tool_calls,''),COALESCE(s.agent,''),
			COALESCE(t.tokens_in,0),COALESCE(t.tokens_out,0),COALESCE(t.cache_read_tokens,0),COALESCE(t.cache_write_tokens,0),
			COALESCE(t.reasoning_tokens,0),COALESCE(t.cost_usd,0),COALESCE(t.pricing_source,''),COALESCE(k.tag,''),COALESCE(t.model,''),
			COALESCE(t.session_id,''),COALESCE(t.id,'')
			FROM keyframes k LEFT JOIN turns t ON t.id=k.turn_id LEFT JOIN sessions s ON s.id=t.session_id WHERE k.seq=?`, seq).
			Scan(&prompt, &reasoning, &tools, &agent, &tokensIn, &tokensOut, &cacheRead, &cacheWrite, &reasoningTokens, &costUSD, &pricingSource, &tag, &model, &sessionID, &turnID)
		if err != nil {
			return fmt.Errorf("finding step: %w", err)
		}
		symbolRows, err := e.DB.Query(`SELECT DISTINCT detail FROM ops WHERE turn_id=(SELECT turn_id FROM keyframes WHERE seq=?)
			AND detail IS NOT NULL AND detail!='' ORDER BY detail`, seq)
		if err != nil {
			return fmt.Errorf("finding changed symbols: %w", err)
		}
		var symbols []string
		for symbolRows.Next() {
			var symbol string
			if err := symbolRows.Scan(&symbol); err != nil {
				symbolRows.Close()
				return err
			}
			symbols = append(symbols, symbol)
		}
		if err := symbolRows.Err(); err != nil {
			symbolRows.Close()
			return err
		}
		if err := symbolRows.Close(); err != nil {
			return err
		}
		changes, err := e.StepChanges(seq)
		if err != nil {
			return err
		}
		files := changes.Paths()
		notCredited, err := e.NotCredited(seq, files)
		if err != nil {
			return err
		}
		var diff strings.Builder
		truncated := false
		for _, p := range files {
			oldText, oldTruncated, err := blobTextLimited(e.Blobs, changes.Before[p].Hash)
			if err != nil {
				return err
			}
			newText, newTruncated, err := blobTextLimited(e.Blobs, changes.After[p].Hash)
			if err != nil {
				return err
			}
			truncated = truncated || oldTruncated || newTruncated
			diff.WriteString(unifiedDiff(p, oldText, newText))
		}
		diffText := (redact.Redactor{}).Text(diff.String())
		if truncated {
			diffText += "\n... file content truncated at 1 MiB; the diff may be incomplete\n"
		}
		result := map[string]any{"step": seq, "tag": tag, "agent": agent, "prompt": prompt, "reasoning": reasoning, "tool_calls": tools, "tokens_in": tokensIn, "tokens_out": tokensOut, "files": files, "symbols": symbols, "diff": diffText, "truncated": truncated}
		if len(changes.Unstored) > 0 {
			result["files_not_stored"] = changes.Unstored
		}
		if len(notCredited) > 0 {
			result["files_not_credited"] = notCredited
		}
		if anchor := turnAnchor(sessionID, turnID, seq); anchor != "" {
			result["anchor"], result["turn_id"] = anchor, turnID
		}
		if model != "" {
			result["model"] = model
		}
		if cacheRead > 0 {
			result["cache_read_tokens"] = cacheRead
		}
		if cacheWrite > 0 {
			result["cache_write_tokens"] = cacheWrite
		}
		if reasoningTokens > 0 {
			result["reasoning_tokens"] = reasoningTokens
		}
		if costUSD > 0 {
			result["cost_usd"] = costUSD
		}
		if pricingSource != "" {
			result["pricing_source"] = pricingSource
		}
		if *jsonOutput {
			return json.NewEncoder(c.OutOrStdout()).Encode(result)
		}
		who := agent
		if model != "" {
			who += ", " + model
		}
		if prompt == "" && agent != "" {
			prompt = noPrompt
		}
		_, err = fmt.Fprintf(c.OutOrStdout(), "Step %d (%s, %s)\nPrompt: %s\nReasoning: %s\nTools: %s\n", seq, tag, who, prompt, reasoning, tools)
		if anchor := turnAnchor(sessionID, turnID, seq); anchor != "" {
			if _, err := fmt.Fprintf(c.OutOrStdout(), "Anchor: %s\n", anchor); err != nil {
				return err
			}
		}
		if err != nil {
			return err
		}
		if costUSD > 0 {
			if _, err := fmt.Fprintf(c.OutOrStdout(), "Cost: $%.4f (%d in / %d out / %d cache-read / %d cache-write)\n", costUSD, tokensIn, tokensOut, cacheRead, cacheWrite); err != nil {
				return err
			}
		}
		if len(symbols) > 0 {
			if _, err := fmt.Fprintf(c.OutOrStdout(), "Symbols: %s\n", strings.Join(symbols, ", ")); err != nil {
				return err
			}
		}
		for _, file := range changes.Unstored {
			if _, err := fmt.Fprintf(c.OutOrStdout(), "Changed, but not recorded: %s\n", file); err != nil {
				return err
			}
		}
		if len(notCredited) > 0 {
			if _, err := fmt.Fprintf(c.OutOrStdout(), "Changed since the step before, but not known to be by this turn: %s\n", strings.Join(notCredited, ", ")); err != nil {
				return err
			}
		}
		_, err = fmt.Fprint(c.OutOrStdout(), diffText)
		return err
	}}
}

func rewindCommand(repoPath *string, jsonOutput *bool) *cobra.Command {
	var glob string
	var dryRun bool
	var codeOnly bool
	var undo bool
	var expectedPlan string
	cmd := &cobra.Command{Use: "rewind [step]", Short: "Restore a keyframe or undo a rewind", Args: func(c *cobra.Command, args []string) error {
		if undo {
			return cobra.MaximumNArgs(1)(c, args)
		}
		return cobra.ExactArgs(1)(c, args)
	}, RunE: func(c *cobra.Command, args []string) error {
		if c.Flags().Changed("expect-plan") {
			_, err := hex.DecodeString(expectedPlan)
			if dryRun || err != nil || len(expectedPlan) != 64 || strings.ToLower(expectedPlan) != expectedPlan {
				return fmt.Errorf("--expect-plan needs a 64-character lowercase preview ID and applies only when writing")
			}
		}
		if undo && glob != "" {
			return fmt.Errorf("--undo already uses the original rewind paths and cannot be combined with --files")
		}
		var seq int64
		if len(args) == 1 {
			var err error
			seq, err = strconv.ParseInt(args[0], 10, 64)
			if err != nil {
				return fmt.Errorf("invalid step: %w", err)
			}
			if undo && seq <= 0 {
				return fmt.Errorf("--undo requires a positive safety step when specified")
			}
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
		var safety int64
		var changed []string
		var original engine.RewindUndo
		result := map[string]any{"dry_run": dryRun, "code_only": codeOnly}
		var approval *engine.RewindApproval
		if dryRun || expectedPlan != "" {
			approval = &engine.RewindApproval{Expected: expectedPlan}
		}
		if undo {
			original, safety, changed, err = e.UndoRewindApproved(seq, dryRun, approval)
			seq = original.Step
			result["undo"] = true
			result["interrupted"] = original.Pending
		} else {
			safety, changed, err = e.RewindApproved(seq, glob, dryRun, approval)
		}
		result["step"], result["safety_step"], result["changed"] = seq, safety, changed
		if err != nil {
			return rewindFailure(c, *jsonOutput, result, safety, err)
		}
		var unstored []engine.Unstored
		if !undo {
			if unstored, err = e.UnstoredAt(seq); err != nil {
				return err
			}
			if glob != "" {
				unstored = slices.DeleteFunc(unstored, func(file engine.Unstored) bool {
					match, _ := path.Match(glob, file.Path)
					return !match
				})
			}
			if len(unstored) > 0 {
				result["files_not_stored"] = unstored
			}
		}
		if !dryRun && safety > 0 {
			command, summary := "rewind", fmt.Sprintf("rewound to step %d (safety step %d)", seq, safety)
			if undo {
				command, summary = "rewind --undo", fmt.Sprintf("undid rewind at step %d (safety step %d)", seq, safety)
			}
			if _, err := oplog.Record(c.Context(), e.DB.DB, oplog.Input{Command: command, Kind: "rewind",
				Summary: summary, Reversible: true, Recipe: oplog.Recipe{Type: oplog.RecipeRewind, SafetyStep: safety}}); err != nil {
				return err
			}
		}
		if *jsonOutput {
			if approval != nil {
				result["plan_id"], result["repo"] = approval.ID, root
			}
			return json.NewEncoder(c.OutOrStdout()).Encode(result)
		}
		if undo {
			verb := "Undid"
			if dryRun {
				verb = "Preview undo of"
			}
			operation := "rewind"
			if original.Pending {
				operation = "interrupted rewind"
			}
			if _, err := fmt.Fprintf(c.OutOrStdout(), "%s %s at safety step %d\n", verb, operation, seq); err != nil {
				return err
			}
		}
		for _, p := range changed {
			if _, err := fmt.Fprintln(c.OutOrStdout(), p); err != nil {
				return err
			}
		}
		if err := warnNotRestored(c.ErrOrStderr(), seq, unstored); err != nil {
			return err
		}
		if codeOnly {
			if _, err := fmt.Fprintln(c.OutOrStdout(), "Conversation context preserved (--code-only)."); err != nil {
				return err
			}
		}
		if safety > 0 {
			_, err = fmt.Fprintf(c.OutOrStdout(), "Undo with: trace rewind --undo %d\n", safety)
		}
		return err
	}}
	cmd.Flags().StringVar(&glob, "files", "", "restore only paths matching glob")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "show changes without writing")
	cmd.Flags().BoolVar(&codeOnly, "code-only", false, "restore working tree files only and explicitly preserve conversation context")
	cmd.Flags().BoolVar(&undo, "undo", false, "undo the last rewind or the given safety step, preserving unrelated edits")
	cmd.Flags().StringVar(&expectedPlan, "expect-plan", "", "apply only if this ID still matches the JSON preview")
	return cmd
}

// rewindFailure reports err from a rewind. Once a safety keyframe is saved
// the tree may be partly restored, so the error and the --json result name
// the step that undoes the rewind.
func rewindFailure(c *cobra.Command, jsonOutput bool, result map[string]any, safety int64, err error) error {
	if safety == 0 {
		return err
	}
	err = fmt.Errorf("%w (the tree may be partly restored; undo with trace rewind --undo %d, or preview the full safety keyframe with trace rewind %d --dry-run)", err, safety, safety)
	if jsonOutput {
		result["error"] = err.Error()
		if encodeErr := json.NewEncoder(c.OutOrStdout()).Encode(result); encodeErr != nil {
			return errors.Join(err, encodeErr)
		}
	}
	return err
}

func statusCommand(repoPath *string, jsonOutput *bool) *cobra.Command {
	return &cobra.Command{Use: "status", Short: "Show whether Trace is recording here, and the latest step", RunE: func(c *cobra.Command, _ []string) error {
		root, err := initializedRoot(*repoPath)
		if err != nil {
			return err
		}
		e, err := engine.Open(root)
		if err != nil {
			return err
		}
		defer e.Close()
		dir := filepath.Join(root, ".trace")
		conn, dialErr := net.DialTimeout("unix", filepath.Join(dir, "sock"), 5*time.Millisecond)
		up := dialErr == nil || daemon.SpoolReady(dir)
		if dialErr == nil {
			conn.Close()
		}
		var active int
		if err := e.DB.QueryRow("SELECT COUNT(*) FROM sessions WHERE ended_at IS NULL").Scan(&active); err != nil {
			return err
		}
		var latest int64
		if err := e.DB.QueryRow("SELECT COALESCE(MAX(seq),0) FROM keyframes").Scan(&latest); err != nil {
			return err
		}
		var size int64
		err = filepath.WalkDir(dir, func(p string, d os.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if !d.IsDir() {
				info, err := d.Info()
				if err != nil {
					return err
				}
				size += info.Size()
			}
			return nil
		})
		if err != nil {
			return err
		}
		// A turn stays open when its agent is killed without a word. Until it
		// is closed, edits seen in this worktree can look like that agent's.
		type openTurn struct {
			SessionID string `json:"session_id"`
			Agent     string `json:"agent"`
			StartedAt int64  `json:"started_at"`
		}
		open := []openTurn{}
		rows, err := e.DB.Query(`SELECT s.id,s.agent,t.started_at FROM turns t JOIN sessions s ON s.id=t.session_id
			WHERE t.ended_at IS NULL AND s.ended_at IS NULL AND s.worktree=? ORDER BY t.started_at`, root)
		if err != nil {
			return fmt.Errorf("reading open turns: %w", err)
		}
		defer rows.Close()
		for rows.Next() {
			var t openTurn
			if err := rows.Scan(&t.SessionID, &t.Agent, &t.StartedAt); err != nil {
				return fmt.Errorf("reading open turns: %w", err)
			}
			open = append(open, t)
		}
		if err := rows.Err(); err != nil {
			return fmt.Errorf("reading open turns: %w", err)
		}
		gaps, err := recentGaps(e)
		if err != nil {
			return err
		}
		pending, spool := spoolPending(dir), daemon.ReadSpoolHealth(dir)
		result := map[string]any{"repo": root, "repo_name": filepath.Base(root), "daemon_up": up, "active_sessions": active, "latest_step": latest, "size_bytes": size, "pending_events": pending, "open_turns": open, "gaps_7_days": gaps, "events_dropped": spool.Dropped, "events_failed": spool.Failed}
		if *jsonOutput {
			return json.NewEncoder(c.OutOrStdout()).Encode(result)
		}
		_, err = fmt.Fprintf(c.OutOrStdout(), "Repository: %s\nPath: %s\nDaemon: %t\nActive sessions: %d\nLatest step: %d\nPending events: %d\nTrace size: %d bytes\n", filepath.Base(root), root, up, active, latest, pending, size)
		for _, t := range open {
			if err == nil {
				_, err = fmt.Fprintf(c.OutOrStdout(), "Turn in progress: %s since %s. If it is no longer running: trace session stop %s\n", t.Agent, time.UnixMilli(t.StartedAt).Format("2006-01-02 15:04"), t.SessionID)
			}
		}
		if text := gapText(gaps); text != "" && err == nil {
			_, err = fmt.Fprintf(c.OutOrStdout(), "Not recorded in the last 7 days: %s\n", text)
		}
		if spool.Failed > 0 && time.Since(spool.LastFailure) < gapWindow && err == nil {
			_, err = fmt.Fprintf(c.OutOrStdout(), "Lost: %s\n", lostEvents(spool))
		}
		return err
	}}
}

// waitForSpool returns when no event waits in the spool, or after a while: a
// busy one never stays empty.
func waitForSpool(ctx context.Context, dir string) {
	limit := time.After(10 * time.Second)
	for spoolPending(dir) > 0 {
		select {
		case <-ctx.Done():
			return
		case <-limit:
			return
		case <-time.After(50 * time.Millisecond):
		}
	}
}

// spoolPending counts complete and partial event lines waiting in the spool.
// A non-zero value while the daemon is up points at a backlog.
func spoolPending(dir string) int64 {
	f, err := os.Open(filepath.Join(dir, "spool.jsonl"))
	if err != nil {
		return 0
	}
	defer f.Close()
	buf := make([]byte, 256<<10)
	var count int64
	var last byte
	for {
		n, readErr := f.Read(buf)
		if n > 0 {
			count += int64(bytes.Count(buf[:n], []byte{'\n'}))
			last = buf[n-1]
		}
		if readErr != nil {
			if readErr == io.EOF {
				break
			}
			return count
		}
	}
	if last != 0 && last != '\n' {
		count++
	}
	return count
}
