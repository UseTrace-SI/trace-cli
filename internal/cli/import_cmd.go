package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/UseTrace-SI/trace-cli/internal/companions"
	"github.com/UseTrace-SI/trace-cli/internal/engine"
	"github.com/UseTrace-SI/trace-cli/internal/interop"
	"github.com/UseTrace-SI/trace-cli/internal/oplog"
	"github.com/spf13/cobra"
)

// maxImportFileBytes bounds reading one other tool's local history file.
const maxImportFileBytes = 64 << 20

func importCommand(repoPath *string, jsonOutput *bool) *cobra.Command {
	var source, bundle, inputPath string
	cmd := &cobra.Command{Use: "import", Short: "Import history from another Trace database or agent", RunE: func(c *cobra.Command, _ []string) error {
		if (source == "") == (bundle == "") {
			return fmt.Errorf("choose exactly one of --from or --bundle")
		}
		root, err := initializedRoot(*repoPath)
		if err != nil {
			return err
		}
		if inputPath != "" && source != "aider" && source != "continue" && source != "agent-trace" {
			return fmt.Errorf("--path applies only to --from aider, continue or agent-trace")
		}
		switch source {
		case "git-ai":
			return importGitAI(c, root, *jsonOutput)
		case "entire":
			return fmt.Errorf("importing from Entire is not supported: its checkpoint file layout and trailer value are not publicly specified (pass ./entire to import a Trace database file named entire)")
		case "aider", "continue":
			return importAgentHistory(c, root, source, inputPath, *jsonOutput)
		case "agent-trace":
			return importAgentTrace(c, root, inputPath, *jsonOutput)
		}
		if bundle != "" {
			bundleReport, err := readBundleReport(c.Context(), root, bundle)
			if err != nil {
				return err
			}
			report := companions.Refresh(c.Context(), root)
			_ = companions.SaveStatus(root, report)
			e, err := engine.Open(root)
			if err != nil {
				return err
			}
			if _, err := oplog.Record(c.Context(), e.DB.DB, oplog.Input{Command: "import bundle", Kind: "import",
				Summary: "imported bundle " + filepath.Base(bundle)}); err != nil {
				e.Close()
				return err
			}
			if err := e.Close(); err != nil {
				return err
			}
			if *jsonOutput {
				return json.NewEncoder(c.OutOrStdout()).Encode(bundleReport)
			}
			fmt.Fprintf(c.OutOrStdout(), "imported bundle %s (brain: %s, graph: %s)\n", bundle, report.Brain.Status, report.Graph.Status)
			return nil
		}
		if source == "" {
			return fmt.Errorf("--from is required")
		}
		reportData, err := importDatabase(c.Context(), root, source)
		if err != nil {
			return err
		}
		e, err := engine.Open(root)
		if err != nil {
			return err
		}
		if _, err := oplog.Record(c.Context(), e.DB.DB, oplog.Input{Command: "import " + source, Kind: "import",
			Summary: fmt.Sprintf("imported %d rows from %s", reportData.Imported, source)}); err != nil {
			e.Close()
			return err
		}
		if err := e.Close(); err != nil {
			return err
		}

		report := companions.Refresh(c.Context(), root)
		_ = companions.SaveStatus(root, report)
		if *jsonOutput {
			return json.NewEncoder(c.OutOrStdout()).Encode(reportData)
		}
		fmt.Fprintf(c.OutOrStdout(), "imported %d rows, skipped %d duplicates from %s (brain: %s, graph: %s)\n", reportData.Imported, reportData.Skipped, source, report.Brain.Status, report.Graph.Status)
		return nil
	}}
	cmd.Flags().StringVar(&source, "from", "", "source to import: a Trace database, git-ai, agent-trace, aider or continue")
	cmd.Flags().StringVar(&bundle, "bundle", "", "bundle file to import")
	cmd.Flags().StringVar(&inputPath, "path", "", "aider chat history file, continue sessions file/directory (defaults to the tool's standard location), or the Agent Trace records file (required)")
	return cmd
}

func importGitAI(c *cobra.Command, root string, jsonOutput bool) error {
	e, err := engine.Open(root)
	if err != nil {
		return err
	}
	defer e.Close()
	report, err := interop.ImportGitAI(c.Context(), e.DB.DB, root)
	if err != nil {
		return err
	}
	if _, err := oplog.Record(c.Context(), e.DB.DB, oplog.Input{Command: "import git-ai", Kind: "import",
		Summary: fmt.Sprintf("refreshed %d git-ai attribution hints", report.Imported)}); err != nil {
		return err
	}
	if jsonOutput {
		return json.NewEncoder(c.OutOrStdout()).Encode(report)
	}
	_, err = fmt.Fprintf(c.OutOrStdout(), "read %d git-ai notes from %s: %d new or updated range hints, %d unchanged, %d removed, %d notes skipped\n",
		report.Notes, report.Ref, report.Imported, report.Existing, report.Removed, len(report.Skipped))
	for _, s := range report.Skipped {
		if err == nil {
			_, err = fmt.Fprintf(c.OutOrStdout(), "  skipped %s\n", s)
		}
	}
	return err
}

// importAgentTrace reads Agent Trace records another tool wrote and keeps
// their line attribution for `why`, `blame` and `report --with-imported`.
func importAgentTrace(c *cobra.Command, root, path string, jsonOutput bool) error {
	if path == "" {
		return fmt.Errorf("--from agent-trace needs --path FILE: the records, as JSON Lines, one JSON record or a JSON array")
	}
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%s is not a regular file", path)
	}
	if info.Size() > maxImportFileBytes {
		return fmt.Errorf("%s is larger than %d MiB", path, maxImportFileBytes>>20)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	e, err := engine.Open(root)
	if err != nil {
		return err
	}
	defer e.Close()
	report, err := interop.ImportAgentTrace(c.Context(), e.DB.DB, root, filepath.Base(path), data)
	if err != nil {
		return err
	}
	if _, err := oplog.Record(c.Context(), e.DB.DB, oplog.Input{Command: "import agent-trace", Kind: "import",
		Summary: fmt.Sprintf("refreshed %d Agent Trace range hints", report.Imported)}); err != nil {
		return err
	}
	if jsonOutput {
		return json.NewEncoder(c.OutOrStdout()).Encode(report)
	}
	_, err = fmt.Fprintf(c.OutOrStdout(), "read %d Agent Trace records from %s: %d new or updated range hints, %d unchanged, %d removed, %d skipped\n",
		report.Notes, report.Ref, report.Imported, report.Existing, report.Removed, len(report.Skipped))
	for _, s := range report.Skipped {
		if err == nil {
			_, err = fmt.Fprintf(c.OutOrStdout(), "  skipped %s\n", s)
		}
	}
	if err == nil && report.Imported+report.Existing > 0 {
		_, err = fmt.Fprintln(c.OutOrStdout(), "Run trace why or trace blame with --with-imported to use them.")
	}
	return err
}

// importAgentHistory reads Aider's or Continue's local chat stores and adds
// their conversations to Trace's history. Every file is best effort: one
// unknown or malformed file is reported and the others still import, unless it
// was the only file named.
func importAgentHistory(c *cobra.Command, root, source, input string, jsonOutput bool) error {
	files, err := agentHistoryFiles(root, source, input)
	if err != nil {
		return err
	}
	e, err := engine.Open(root)
	if err != nil {
		return err
	}
	defer e.Close()
	summary := interop.ConversationImportReport{Source: source}
	seen := map[string]bool{}
	var conversations []interop.ImportedConversation
	realRoot := root
	if r, err := filepath.EvalSymlinks(root); err == nil {
		realRoot = r
	}
	// Continue keeps every workspace's sessions in one folder, and dates
	// them only in its session list.
	dates := map[string]map[string]int64{}
	datesIn := func(dir string) map[string]int64 {
		if d, ok := dates[dir]; ok {
			return d
		}
		var d map[string]int64
		if data, err := os.ReadFile(filepath.Join(dir, "sessions.json")); err == nil {
			d = interop.ContinueSessionDates(data)
		}
		dates[dir] = d
		return d
	}
	otherWorkspaces, noWorkspace := 0, 0
	for _, file := range files {
		if source == "continue" && filepath.Base(file) == "sessions.json" {
			continue // the session list, read by datesIn
		}
		info, err := os.Stat(file)
		if err != nil {
			return fmt.Errorf("reading %s history %s: %w", source, file, err)
		}
		if info.Size() > maxImportFileBytes {
			summary.Details = append(summary.Details, filepath.Base(file)+": larger than 64 MiB")
			continue
		}
		data, err := os.ReadFile(file)
		if err != nil {
			return fmt.Errorf("reading %s history %s: %w", source, file, err)
		}
		var parsed []interop.ImportedConversation
		var skipped int
		if source == "aider" && strings.HasSuffix(file, ".aider.input.history") {
			parsed, skipped, err = interop.AiderInputConversations(file, data)
		} else if source == "aider" {
			parsed, skipped, err = interop.AiderConversations(file, data)
		} else {
			parsed, skipped, err = interop.ContinueConversations(file, data)
		}
		if err != nil {
			if len(files) == 1 {
				return fmt.Errorf("importing %s history: %w", source, err)
			}
			summary.Details = append(summary.Details, filepath.Base(file)+": "+err.Error())
			continue
		}
		summary.Files++
		summary.Skipped += skipped
		if source == "continue" {
			kept := parsed[:0]
			for _, conversation := range parsed {
				workspace := interop.ContinueLocalPath(conversation.Worktree)
				switch {
				case workspace == "" && strings.TrimSpace(conversation.Worktree) != "":
					// A remote or otherwise non-local workspace is not
					// this repository.
					otherWorkspaces++
					continue
				case workspace == "" && input == "" && !insideDir(realRoot, file):
					// The global store mixes workspaces; a session that
					// names none may belong to any of them.
					noWorkspace++
					continue
				case workspace != "" && !insideDir(realRoot, workspace):
					otherWorkspaces++
					continue
				}
				conversation.SetStart(datesIn(filepath.Dir(file))[conversation.AgentSID])
				conversation.SetStart(info.ModTime().UnixMilli())
				for i := range conversation.Turns {
					conversation.Turns[i].FilesRead = repoFiles(realRoot, conversation.Turns[i].FilesRead)
				}
				kept = append(kept, conversation)
			}
			parsed = kept
		}
		for _, conversation := range parsed {
			key := conversation.AgentSID
			if key == "" {
				key = conversation.Ref
			}
			if seen[key] {
				summary.Skipped++
				continue
			}
			seen[key] = true
			conversations = append(conversations, conversation)
		}
	}
	if otherWorkspaces > 0 {
		summary.Details = append(summary.Details, fmt.Sprintf("%d Continue sessions of other workspaces", otherWorkspaces))
	}
	if noWorkspace > 0 {
		summary.Details = append(summary.Details, fmt.Sprintf("%d Continue sessions that name no workspace (pass --path to import them)", noWorkspace))
	}
	if len(conversations) == 0 {
		if len(summary.Details) > 0 {
			return fmt.Errorf("no importable %s conversations: %s", source, strings.Join(summary.Details, "; "))
		}
		return fmt.Errorf("no importable %s conversations found", source)
	}
	imported, err := interop.ImportConversations(c.Context(), e.DB.DB, root, conversations)
	if err != nil {
		return err
	}
	if len(imported.Inserted) > 0 {
		if _, err := oplog.Record(c.Context(), e.DB.DB, oplog.Input{Command: "import " + source, Kind: "import",
			Summary:    fmt.Sprintf("imported %d sessions and %d turns from %s", imported.Sessions, imported.Turns, source),
			Reversible: true,
			Recipe:     oplog.Recipe{Type: oplog.RecipeDeleteRows, Tables: imported.Inserted}}); err != nil {
			return err
		}
	}
	imported.Files = summary.Files
	imported.Skipped += summary.Skipped
	imported.Details = append(summary.Details, imported.Details...)
	if jsonOutput {
		return json.NewEncoder(c.OutOrStdout()).Encode(imported)
	}
	if _, err := fmt.Fprintf(c.OutOrStdout(), "imported %d sessions, %d turns and %d messages from %s (%d skipped)\n",
		imported.Sessions, imported.Turns, imported.Messages, source, imported.Skipped); err != nil {
		return err
	}
	for _, detail := range imported.Details {
		if _, err := fmt.Fprintf(c.OutOrStdout(), "  skipped %s\n", detail); err != nil {
			return err
		}
	}
	return nil
}

// insideDir reports whether path is dir or inside it, following symlinks
// where the path exists.
func insideDir(dir, path string) bool {
	if real, err := filepath.EvalSymlinks(path); err == nil {
		path = real
	}
	rel, err := filepath.Rel(dir, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

// repoFiles keeps the files inside root, as slash-separated paths relative
// to it.
func repoFiles(root string, files []string) []string {
	var out []string
	for _, file := range files {
		if !insideDir(root, file) {
			continue
		}
		if real, err := filepath.EvalSymlinks(file); err == nil {
			file = real
		}
		if rel, err := filepath.Rel(root, file); err == nil && rel != "." {
			out = append(out, filepath.ToSlash(rel))
		}
	}
	return out
}

// agentHistoryFiles resolves the files to read for an import: an explicit
// path, or the tool's documented local store.
func agentHistoryFiles(root, source, input string) ([]string, error) {
	var candidates []string
	addDir := func(dir string) {
		switch source {
		case "aider":
			chat := filepath.Join(dir, ".aider.chat.history.md")
			if _, err := os.Stat(chat); err == nil {
				candidates = append(candidates, chat)
				return
			}
			candidates = append(candidates, filepath.Join(dir, ".aider.input.history"))
		case "continue":
			matches, _ := filepath.Glob(filepath.Join(dir, "*.json"))
			candidates = append(candidates, matches...)
		}
	}
	if input != "" {
		info, err := os.Stat(input)
		if err != nil {
			return nil, fmt.Errorf("reading %s history path: %w", source, err)
		}
		if info.IsDir() {
			addDir(input)
		} else {
			candidates = append(candidates, input)
		}
	} else {
		switch source {
		case "aider":
			addDir(root)
		case "continue":
			dir := filepath.Join(root, ".continue", "sessions")
			if _, err := os.Stat(dir); err != nil {
				home, homeErr := os.UserHomeDir()
				if homeErr != nil {
					return nil, fmt.Errorf("finding Continue sessions: %w", homeErr)
				}
				dir = filepath.Join(home, ".continue", "sessions")
			}
			addDir(dir)
		}
	}
	var files []string
	seen := map[string]bool{}
	for _, file := range candidates {
		info, err := os.Stat(file)
		if err != nil || info.IsDir() || seen[file] {
			continue
		}
		seen[file] = true
		files = append(files, file)
	}
	if len(files) == 0 {
		if input != "" {
			return nil, fmt.Errorf("no %s history files in %s", source, input)
		}
		return nil, fmt.Errorf("no %s chat history found; pass --path to point at its local store", source)
	}
	return files, nil
}
