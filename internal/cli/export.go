package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/UseTrace-SI/trace-cli/internal/engine"
	traceexport "github.com/UseTrace-SI/trace-cli/internal/export"
	traceotel "github.com/UseTrace-SI/trace-cli/internal/otel"
	"github.com/UseTrace-SI/trace-cli/internal/textutil"
	"github.com/spf13/cobra"
)

func exportCommand(repoPath *string, jsonOutput *bool) *cobra.Command {
	return exportCommandWithVersion(repoPath, jsonOutput, cliVersion)
}

func exportCommandWithVersion(repoPath *string, jsonOutput *bool, version string) *cobra.Command {
	var format, out, rev, session, githubPR, githubPRURL, endpoint string
	var publish, includeExcluded, includeContent bool
	cmd := &cobra.Command{Use: "export", Short: "Export code attribution", RunE: func(c *cobra.Command, _ []string) error {
		hasPRFile, hasPRURL := c.Flags().Changed("github-pr"), c.Flags().Changed("github-pr-url")
		if hasPRFile && hasPRURL {
			return fmt.Errorf("choose one of --github-pr or --github-pr-url")
		}
		if (hasPRFile || hasPRURL) && (format != "pr-markdown" || c.Flags().Changed("rev") || c.Flags().Changed("session")) {
			return fmt.Errorf("--github-pr and --github-pr-url require --format pr-markdown and replace --rev or --session")
		}
		if format == "bundle" {
			root, err := initializedRoot(*repoPath)
			if err != nil {
				return err
			}
			if out == "" {
				return fmt.Errorf("--out is required")
			}
			excluded, err := exportBundle(root, out, bundleOptions{IncludeExcludedHistory: includeExcluded})
			if err != nil {
				return err
			}
			if *jsonOutput {
				if err := reportExcludedHistory(nil, c.ErrOrStderr(), excluded, includeExcluded); err != nil {
					return err
				}
				return json.NewEncoder(c.OutOrStdout()).Encode(map[string]any{"path": out, "format": "bundle", "historical_paths_now_excluded": nonNil(excluded), "excluded_history_included": includeExcluded})
			}
			if _, err := fmt.Fprintf(c.OutOrStdout(), "Exported bundle to %s\n", out); err != nil {
				return err
			}
			return reportExcludedHistory(c.OutOrStdout(), c.ErrOrStderr(), excluded, includeExcluded)
		}
		if format == "markdown" {
			return exportMarkdown(c, *repoPath, out, session, *jsonOutput)
		}
		if format == "pr-markdown" {
			if hasPRFile {
				return exportPRRevision(c, *repoPath, out, githubPR, *jsonOutput, githubPRReviewTarget)
			}
			if hasPRURL {
				return exportPRRevision(c, *repoPath, out, githubPRURL, *jsonOutput, githubPRURLReviewTarget)
			}
			if c.Flags().Changed("rev") {
				if c.Flags().Changed("session") {
					return fmt.Errorf("use either --session or --rev for pr-markdown")
				}
				return exportPRRevision(c, *repoPath, out, rev, *jsonOutput, committedReviewTarget)
			}
			return exportPRMarkdown(c, *repoPath, out, session, *jsonOutput)
		}
		if format == "otlp" {
			return exportOTLP(c, *repoPath, out, session, endpoint, version, includeContent, *jsonOutput)
		}
		if format != "agent-trace" {
			return fmt.Errorf("unsupported export format %q (want agent-trace, markdown, pr-markdown, otlp or bundle)", format)
		}
		root, err := initializedRoot(*repoPath)
		if err != nil {
			return err
		}
		if publish && out == "" {
			out = filepath.Join(root, "trace-history", time.Now().UTC().Format("20060102T150405Z")+".jsonl")
		}
		e, err := engine.Open(root)
		if err != nil {
			return err
		}
		defer e.Close()
		var records []traceexport.Record
		if rev == "" {
			r, err := traceexport.WorkingTreeRecord(e.DB, e.Blobs, root, time.Now())
			if err != nil {
				return err
			}
			records = append(records, r)
		} else {
			shas, err := traceexport.Commits(root, rev)
			if err != nil {
				return err
			}
			for _, sha := range shas {
				r, err := traceexport.CommitRecord(e.DB, e.Blobs, root, sha)
				if err != nil {
					return err
				}
				records = append(records, r)
			}
		}
		if out == "" || out == "-" {
			return traceexport.WriteJSONL(c.OutOrStdout(), records)
		}
		if err := writePrivateFile(out, func(w io.Writer) error { return traceexport.WriteJSONL(w, records) }); err != nil {
			return err
		}
		if *jsonOutput {
			return json.NewEncoder(c.OutOrStdout()).Encode(map[string]any{"path": out, "format": "agent-trace", "records": len(records), "publish": publish})
		}
		if _, err := fmt.Fprintf(c.OutOrStdout(), "Exported %d records to %s\n", len(records), out); err != nil {
			return err
		}
		if publish {
			_, err = fmt.Fprintf(c.OutOrStdout(), "Publish with: git add %s && git commit -m \"trace: session history\"\n", out)
		}
		return err
	}}
	cmd.Flags().StringVar(&format, "format", "agent-trace", "export format: agent-trace, markdown, pr-markdown, otlp or bundle")
	cmd.Flags().StringVar(&out, "out", "", "output path (agent-trace/pr-markdown/otlp: stdout when omitted or -)")
	cmd.Flags().StringVar(&session, "session", "", "markdown/pr-markdown/otlp: export only this session ID (pr-markdown defaults to latest)")
	cmd.Flags().StringVar(&endpoint, "endpoint", "", "otlp: OTLP/HTTP collector URL (overrides OTEL_EXPORTER_OTLP_ENDPOINT and .trace/otlp-endpoint)")
	cmd.Flags().BoolVar(&includeContent, "include-content", false, "otlp: include redacted prompt text (metadata-only by default)")
	cmd.Flags().StringVar(&rev, "rev", "", "agent-trace: commit or A..B; pr-markdown: A..B or PR diff A...B")
	cmd.Flags().StringVar(&githubPR, "github-pr", "", "pr-markdown: use a local GitHub pull request response or event JSON file")
	cmd.Flags().StringVar(&githubPRURL, "github-pr-url", "", "pr-markdown: look up a github.com pull request with gh")
	cmd.Flags().BoolVar(&publish, "publish", false, "write a commit-ready (redacted) session log under trace-history/")
	cmd.Flags().BoolVar(&includeExcluded, "include-excluded-history", false, "bundle: keep snapshots of since-excluded credential files instead of leaving them out")
	return cmd
}

func nonNil(paths []string) []string {
	if paths == nil {
		return []string{}
	}
	return paths
}

// reportExcludedHistory lists the since-excluded paths a bundle left out on
// stdout (skipped when stdout is nil, for JSON output) or, when asked to keep
// them, always warns on stderr that the bundle contains them.
func reportExcludedHistory(stdout, stderr io.Writer, paths []string, included bool) error {
	if len(paths) == 0 {
		return nil
	}
	if included {
		_, err := fmt.Fprintf(stderr, "warning: the bundle includes earlier snapshots of %d excluded path(s), which may hold credentials: %s\n", len(paths), strings.Join(paths, ", "))
		return err
	}
	if stdout == nil {
		return nil
	}
	_, err := fmt.Fprintf(stdout, "Left out earlier snapshots of %d excluded path(s): %s (keep them with --include-excluded-history)\n", len(paths), strings.Join(paths, ", "))
	return err
}

// writePrivateFile writes a mode-0600 file atomically.
func writePrivateFile(out string, write func(io.Writer) error) error {
	dir := filepath.Dir(out)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".trace-export-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Chmod(0600); err != nil {
		tmp.Close()
		return err
	}
	if err := write(tmp); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), out)
}

var safeSessionID = textutil.LazyMatcher(`^[A-Za-z0-9_-]{1,128}$`)

// exportMarkdown writes one redacted Markdown file per session into dir.
func exportMarkdown(c *cobra.Command, repoPath, dir, session string, jsonOutput bool) error {
	root, err := initializedRoot(repoPath)
	if err != nil {
		return err
	}
	if dir == "" {
		return fmt.Errorf("--out DIR is required for markdown")
	}
	e, err := engine.Open(root)
	if err != nil {
		return err
	}
	defer e.Close()
	sessions := []string{session}
	if session == "" {
		if sessions, err = traceexport.Sessions(e.DB); err != nil {
			return err
		}
	}
	files := []string{}
	if len(sessions) == 0 {
		if err := os.MkdirAll(dir, 0700); err != nil {
			return err
		}
		if !jsonOutput {
			_, err := fmt.Fprintf(c.OutOrStdout(), "No sessions recorded; nothing written to %s\n", dir)
			return err
		}
	}
	for _, id := range sessions {
		if !safeSessionID(id) {
			return fmt.Errorf("invalid session ID %q", id)
		}
		text, err := traceexport.SessionMarkdown(e.DB, root, id)
		if err != nil {
			return err
		}
		path := filepath.Join(dir, id+".md")
		if err := writePrivateFile(path, func(w io.Writer) error { _, err := io.WriteString(w, text); return err }); err != nil {
			return err
		}
		files = append(files, path)
	}
	if jsonOutput {
		return json.NewEncoder(c.OutOrStdout()).Encode(map[string]any{"dir": dir, "format": "markdown", "files": files})
	}
	_, err = fmt.Fprintf(c.OutOrStdout(), "Exported %d session(s) to %s\n", len(files), dir)
	return err
}

// exportPRMarkdown renders a concise, redacted PR summary for a session
// (defaulting to the latest session) to stdout or a private file.
func exportPRMarkdown(c *cobra.Command, repoPath, out, session string, jsonOutput bool) error {
	root, err := initializedRoot(repoPath)
	if err != nil {
		return err
	}
	e, err := engine.Open(root)
	if err != nil {
		return err
	}
	defer e.Close()
	if session == "" {
		session, err = traceexport.LatestSession(e.DB)
		if err != nil {
			return err
		}
		if session == "" {
			return fmt.Errorf("no sessions recorded")
		}
	}
	if !safeSessionID(session) {
		return fmt.Errorf("invalid session ID %q", session)
	}
	text, err := traceexport.SessionPRMarkdown(e.DB, root, session)
	if err != nil {
		return err
	}
	if out == "" || out == "-" {
		if jsonOutput {
			return json.NewEncoder(c.OutOrStdout()).Encode(map[string]any{
				"format":   "pr-markdown",
				"session":  session,
				"markdown": text,
			})
		}
		_, err = io.WriteString(c.OutOrStdout(), text)
		return err
	}
	if err := writePrivateFile(out, func(w io.Writer) error { _, err := io.WriteString(w, text); return err }); err != nil {
		return err
	}
	if jsonOutput {
		return json.NewEncoder(c.OutOrStdout()).Encode(map[string]any{
			"path":    out,
			"format":  "pr-markdown",
			"session": session,
		})
	}
	_, err = fmt.Fprintf(c.OutOrStdout(), "Exported PR markdown for session %s to %s\n", session, out)
	return err
}

func exportOTLP(c *cobra.Command, repoPath, out, session, endpoint, serviceVersion string, includeContent, jsonOutput bool) error {
	root, err := initializedRoot(repoPath)
	if err != nil {
		return err
	}
	e, err := engine.Open(root)
	if err != nil {
		return err
	}
	defer e.Close()
	payload, stats, err := traceotel.ExportTracesJSON(e.DB.DB, root, traceotel.ExportOptions{
		SessionID:      session,
		ServiceVersion: serviceVersion,
		IncludeContent: includeContent,
	})
	if err != nil {
		return err
	}
	if out != "" && out != "-" {
		if err := writePrivateFile(out, func(w io.Writer) error { _, err := w.Write(payload); return err }); err != nil {
			return err
		}
		if jsonOutput {
			return json.NewEncoder(c.OutOrStdout()).Encode(map[string]any{
				"format":   "otlp",
				"path":     out,
				"sessions": stats.Sessions,
				"spans":    stats.Spans,
			})
		}
		_, err = fmt.Fprintf(c.OutOrStdout(), "Exported %d OTLP spans (%d sessions) to %s\n", stats.Spans, stats.Sessions, out)
		return err
	}
	tracesURL := ""
	if out == "" {
		tracesURL, err = traceotel.ResolveTracesURL(root, endpoint)
		if err != nil {
			return err
		}
	}
	if tracesURL != "" {
		headers := traceotel.ParseHeaders(os.Getenv("OTEL_EXPORTER_OTLP_HEADERS"))
		if err := traceotel.SendTraces(c.Context(), nil, tracesURL, headers, payload); err != nil {
			return err
		}
		if jsonOutput {
			return json.NewEncoder(c.OutOrStdout()).Encode(map[string]any{
				"format":   "otlp",
				"endpoint": tracesURL,
				"sessions": stats.Sessions,
				"spans":    stats.Spans,
			})
		}
		_, err = fmt.Fprintf(c.OutOrStdout(), "Sent %d OTLP spans (%d sessions) to %s\n", stats.Spans, stats.Sessions, tracesURL)
		return err
	}
	_, err = c.OutOrStdout().Write(payload)
	return err
}
