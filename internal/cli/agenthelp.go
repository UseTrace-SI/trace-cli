package cli

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/spf13/cobra"
)

func agentHelpCommand(repoPath *string, jsonOutput *bool) *cobra.Command {
	var outFile string
	cmd := &cobra.Command{Use: "agent-help", RunE: func(c *cobra.Command, _ []string) error {
		text := `Trace agent help

Commands:
  trace agents --json       discover supported integrations and detection state
  trace login               sign in once with a code entered on the website
  trace login --status      inspect saved login metadata without sign-in
  trace enable --all        configure supported installed CLI/desktop agents
  trace enable --agent NAME enable one integration across projects
  trace disable             pause recording and automatic uploads
  trace disable --agent NAME pause recording for one integration
  trace sync                optional immediate upload; normal sync is automatic
  trace status              daemon, sessions, latest step, size
  trace log                 step timeline
  trace show <step>         prompt, reasoning, tools, diff
  trace diff <a> <b>        compare two keyframes
  trace why <file>:<line>    which step/agent touched a line, across Git rewrites
  trace blame <file>        origin, commit and confidence of every line
  trace search <query>      search history, memories and code; --source selects
  trace activity            local turn and session overview
  trace messages            conversation per turn
  trace rewind <step>       restore tree to a step (undoable)
  trace fork <step>         new worktree at a keyframe
  trace resume <step>       rewind + launch agent
  trace export --format agent-trace [--rev A..B]  Agent Trace JSONL
  trace gc / clean          prune old history
  trace doctor              self-diagnose
  trace tui                 interactive timeline

MCP tools (trace mcp, stdio, read-only):
  list_checkpoints, get_turn, get_context, why_line, search, search_history, get_messages
`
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
	}}
	cmd.Flags().StringVar(&outFile, "write", "", "write the agent guide to a file (e.g. CLAUDE.md or .cursorrules)")
	return cmd
}
