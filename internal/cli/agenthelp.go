package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"

	mcpserver "github.com/UseTrace-SI/trace-cli/internal/mcp"
	"github.com/spf13/cobra"
)

func agentHelpCommand(repoPath *string, jsonOutput *bool) *cobra.Command {
	var outFile string
	cmd := &cobra.Command{
		Use:   "agent-help",
		Short: "Print a concise command and MCP tool guide for coding agents",
		Args:  cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			text := renderAgentHelp(c)
			if outFile != "" {
				if err := os.WriteFile(outFile, []byte(text), 0644); err != nil {
					return fmt.Errorf("writing agent guide: %w", err)
				}
				if *jsonOutput {
					return json.NewEncoder(c.OutOrStdout()).Encode(map[string]string{"file": outFile})
				}
				_, err := fmt.Fprintf(c.OutOrStdout(), "Wrote agent guide to %s\n", outFile)
				return err
			}
			if *jsonOutput {
				return json.NewEncoder(c.OutOrStdout()).Encode(map[string]string{"help": text})
			}
			_, err := fmt.Fprint(c.OutOrStdout(), text)
			return err
		},
	}
	cmd.Flags().StringVar(&outFile, "write", "", "write the agent guide to a file (e.g. CLAUDE.md or .cursorrules)")
	return cmd
}

func renderAgentHelp(c *cobra.Command) string {
	var b strings.Builder
	b.WriteString("Trace agent help\n\nCommands:\n")
	coreCommands := [][2]string{
		{"trace agents --json", "discover supported integrations and detection state"},
		{"trace init [--agent NAME] [--if-needed]", "initialize Trace hooks, MCP and Git hooks in a repo"},
		{"trace enable --all", "configure supported installed CLI/desktop agents"},
		{"trace disable [--agent NAME]", "pause recording and automatic uploads"},
		{"trace status", "daemon, sessions, latest step, size"},
		{"trace log", "step timeline"},
		{"trace sessions [--tree] [--json]", "list sessions or parent-child subagent trees"},
		{"trace show <step>", "prompt, reasoning, tools, diff"},
		{"trace diff <a> <b>", "compare two keyframes"},
		{"trace explain <file>:<line>", "why a line is there: author, turn, change, commit, users, tests, findings"},
		{"trace why <file>:<line>", "which step/agent touched a line, across Git rewrites"},
		{"trace blame <file>", "origin, commit and confidence of every line"},
		{"trace search <query>", "search history, memories and code; --source selects"},
		{"trace context [query] [--path FILE]", "history + Brain memories + Graph code relationships"},
		{"trace activity", "local turn and session overview"},
		{"trace stats [--ai-attribution]", "summarize local history, tokens, cost and attribution"},
		{"trace messages", "conversation per turn"},
		{"trace rewind <step>", "restore tree to a step (undoable)"},
		{"trace undo", "undo the last reversible Trace operation"},
		{"trace revert <turn>", "preview taking back one agent turn while keeping later edits"},
		{"trace verify [--rev A..B]", "is this change proven ready to review: tests, policy, approval, findings"},
		{"trace fork <step>", "new worktree at a keyframe"},
		{"trace resume <step>", "rewind + launch agent"},
		{"trace report --rev A..B", "AI-share provenance report"},
		{"trace policy check --rev A..B", "check commits against .trace-policy"},
		{"trace export --format agent-trace|markdown|pr-markdown|otlp|bundle", "export attribution, telemetry or bundles"},
		{"trace config get|set <key> [value]", "read or change repository settings (including otlp-endpoint)"},
		{"trace mcp [--http 127.0.0.1:8765]", "serve read-only MCP tools over stdio or Streamable HTTP"},
		{"trace gc / clean", "prune old history"},
		{"trace doctor [--fix]", "self-diagnose and repair hook executable paths"},
		{"trace tui", "interactive timeline"},
	}
	listed := map[string]bool{}
	for _, entry := range coreCommands {
		fmt.Fprintf(&b, "  %-66s %s\n", entry[0], entry[1])
		fields := strings.Fields(entry[0])
		if len(fields) >= 2 {
			listed[fields[1]] = true
		}
	}
	// Dynamically surface any additional visible top-level commands registered on root.
	if c != nil && c.Root() != nil && c.Root() != c {
		var extra []*cobra.Command
		for _, sub := range c.Root().Commands() {
			if sub.Hidden || !sub.IsAvailableCommand() || isPluginCommand(sub) || listed[sub.Name()] {
				continue
			}
			extra = append(extra, sub)
		}
		sort.Slice(extra, func(i, j int) bool { return extra[i].Name() < extra[j].Name() })
		if len(extra) > 0 {
			var names []string
			for _, sub := range extra {
				names = append(names, sub.Name())
			}
			fmt.Fprintf(&b, "\nAdditional commands:\n  %s\n", strings.Join(names, ", "))
		}
	}
	tools := mcpserver.ToolNames()
	fmt.Fprintf(&b, "\nMCP tools (trace mcp, stdio or Streamable HTTP, read-only, %d tools):\n  %s\n",
		len(tools), strings.Join(tools, ", "))
	return b.String()
}
