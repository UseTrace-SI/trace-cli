package cli

import (
	"encoding/json"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/UseTrace-SI/trace-cli/internal/engine"
)

// commandGroups orders `trace --help` by what a person wants to do. A command
// that is in no group lands under "Additional Commands";
// TestEveryCommandIsDescribedAndGrouped keeps that from happening by accident.
var commandGroups = []struct {
	id, title string
	commands  []string
}{
	{"start", "Start here:", []string{"init", "setup", "enable", "disable", "status", "run", "tui", "agent", "agents", "doctor", "brief", "dashboard"}},
	{"history", "Look at history:", []string{"session", "checkpoint", "search", "explain", "why", "blame", "recap", "log", "show", "diff", "messages",
		"sessions", "turns", "activity", "dispatch", "timeline", "context", "stats", "tokens", "report", "experts", "dag", "anchor"}},
	{"restore", "Go back or continue:", []string{"rewind", "revert", "undo", "op", "resume", "fork", "handoff"}},
	{"review", "Review changes:", []string{"verify", "evidence", "trail", "review", "comments", "policy", "notes", "keys"}},
	{"account", "Account and sync:", []string{"login", "logout", "whoami", "auth", "connect", "sync", "api"}},
	{"tools", "Agents and tools:", []string{"mcp", "acp", "agent-help", "companions", "plugin", "export", "import"}},
	{"system", "Settings and upkeep:", []string{"config", "configure", "gc", "clean", "upgrade", "update-check", "version", "changelog",
		"uninstall", "completion", "help"}},
	{"labs", "Experimental:", []string{"labs", "cloud-run", "git-native", "shadow"}},
}

func groupCommands(root *cobra.Command) {
	groupOf := map[string]string{}
	for _, group := range commandGroups {
		root.AddGroup(&cobra.Group{ID: group.id, Title: group.title})
		for _, name := range group.commands {
			groupOf[name] = group.id
		}
	}
	root.SetHelpCommandGroupID("system")
	root.SetCompletionCommandGroupID("system")
	for _, cmd := range root.Commands() {
		if !isPluginCommand(cmd) {
			cmd.GroupID = groupOf[cmd.Name()]
		}
	}
}

// under returns cmd for use inside a command group, with its own name and
// description there.
func under(cmd *cobra.Command, use, short string) *cobra.Command {
	cmd.Use = use
	if short != "" {
		cmd.Short = short
	}
	return cmd
}

// authCommand groups the account commands. The flat ones remain.
func authCommand(repoPath *string, jsonOutput *bool) *cobra.Command {
	cmd := &cobra.Command{Use: "auth", Short: "Sign in, sign out or check your login"}
	cmd.AddCommand(loginCommand(repoPath, jsonOutput), logoutCommand(repoPath, jsonOutput),
		under(whoamiCommand(repoPath, jsonOutput), "status", ""))
	return cmd
}

// checkpointCommand groups what can be done with a step. A step is Trace's
// checkpoint: the saved files and conversation at the end of a turn.
func checkpointCommand(repoPath *string, jsonOutput *bool) *cobra.Command {
	cmd := &cobra.Command{Use: "checkpoint", Aliases: []string{"checkpoints"}, Short: "List, explain, compare and restore saved steps"}
	explain := under(showCommand(repoPath, jsonOutput), "explain <step|turn>", "Show a step's prompt, reasoning, tools and file changes")
	explain.Aliases = []string{"show"}
	cmd.AddCommand(
		under(logCommand(repoPath, jsonOutput), "list", "List saved steps, oldest first"),
		explain,
		diffCommand(repoPath, jsonOutput),
		under(searchCommand(repoPath, jsonOutput), "search [terms...]", ""),
		checkpointTokensCommand(repoPath, jsonOutput),
		rewindCommand(repoPath, jsonOutput),
		resumeCommand(repoPath, jsonOutput),
		under(syncPushCommand(repoPath, jsonOutput), "push", "Upload waiting steps to your dashboard now"),
	)
	return cmd
}

func checkpointTokensCommand(repoPath *string, jsonOutput *bool) *cobra.Command {
	return &cobra.Command{Use: "tokens <step|turn>", Short: "Show the tokens and cost of one step", Args: cobra.ExactArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			e, err := openHistory(*repoPath)
			if err != nil {
				return err
			}
			defer e.Close()
			step, err := stepArg(c.Context(), e, args[0])
			if err != nil {
				return err
			}
			var agent, model string
			var d sessionDetail
			if err := e.DB.QueryRowContext(c.Context(), `SELECT COALESCE(s.agent,''),COALESCE(t.model,''),COALESCE(t.tokens_in,0),COALESCE(t.tokens_out,0),
				COALESCE(t.cache_read_tokens,0),COALESCE(t.cache_write_tokens,0),COALESCE(t.cost_usd,0)
				FROM keyframes k LEFT JOIN turns t ON t.id=k.turn_id LEFT JOIN sessions s ON s.id=t.session_id WHERE k.seq=?`, step).
				Scan(&agent, &model, &d.TokensIn, &d.TokensOut, &d.CacheReadTokens, &d.CacheWriteTokens, &d.CostUSD); err != nil {
				return engine.StepError(step, err)
			}
			if *jsonOutput {
				return json.NewEncoder(c.OutOrStdout()).Encode(map[string]any{"step": step, "agent": agent, "model": model,
					"tokens_in": d.TokensIn, "tokens_out": d.TokensOut, "cache_read_tokens": d.CacheReadTokens,
					"cache_write_tokens": d.CacheWriteTokens, "cost_usd": d.CostUSD})
			}
			_, err = fmt.Fprintf(c.OutOrStdout(), "#%d  %s  %s\n", step, agent, sessionTokens(d))
			return err
		}}
}

// labsCommand lists what is still experimental, so nobody has to guess.
func labsCommand(jsonOutput *bool) *cobra.Command {
	return &cobra.Command{Use: "labs", Short: "List experimental commands", Args: cobra.NoArgs, RunE: func(c *cobra.Command, _ []string) error {
		type lab struct {
			Command string `json:"command"`
			Summary string `json:"summary"`
		}
		labs := []lab{}
		for _, sub := range c.Root().Commands() {
			if sub.GroupID == "labs" && sub.Name() != "labs" {
				labs = append(labs, lab{Command: sub.CommandPath(), Summary: sub.Short})
			}
		}
		if *jsonOutput {
			return json.NewEncoder(c.OutOrStdout()).Encode(map[string]any{"experimental": labs})
		}
		if _, err := fmt.Fprintln(c.OutOrStdout(), "These commands work but may still change:"); err != nil {
			return err
		}
		for _, l := range labs {
			if _, err := fmt.Fprintf(c.OutOrStdout(), "  %-18s %s\n", l.Command, l.Summary); err != nil {
				return err
			}
		}
		return nil
	}}
}
