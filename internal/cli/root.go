package cli

import (
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/spf13/cobra"
)

// cliVersion holds the active binary version set by Execute.
var cliVersion = "dev"

func Execute(version, commit, date string) int {
	version = effectiveVersion(version)
	cliVersion = version
	var jsonOutput bool
	var repoPath string
	root := newRootCommand(&repoPath, &jsonOutput, version, commit, date)
	addPathPlugin(root, os.Args[1:])
	if isCharDevice(os.Stdout) {
		root.SetOut(terminalOutput{os.Stdout})
	}
	executed, err := root.ExecuteC()
	if err == nil {
		printUpdateNotice(executed, jsonOutput, version, os.Stderr, time.Now())
	}
	if err != nil {
		var agentErr agentExit
		var gateErr gateExit
		var trailGate trailGateExit
		var policyGate policyGateExit
		var unverified verifyExit
		var refused revertExit
		if !errors.As(err, &agentErr) && !errors.As(err, &gateErr) && !errors.As(err, &trailGate) && !errors.As(err, &policyGate) && !errors.As(err, &unverified) && !errors.As(err, &refused) {
			fmt.Fprintln(os.Stderr, err)
		}
	}
	return exitCode(err)
}

// newRootCommand builds the whole command tree.
func newRootCommand(repoPath *string, jsonOutput *bool, version, commit, date string) *cobra.Command {
	root := &cobra.Command{
		Use:           "trace",
		Short:         "Local coding-agent history",
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(c *cobra.Command, _ []string) error {
			if isInteractiveTTY() {
				return runTUI(*repoPath, c)
			}
			return c.Help()
		},
	}
	root.Version = versionLine(version, commit, date)
	root.SetVersionTemplate("{{.Version}}\n")
	root.InitDefaultVersionFlag()
	useShortSwitchHelp(root)
	root.PersistentFlags().BoolVar(jsonOutput, "json", false, "machine-readable output")
	root.PersistentFlags().StringVar(repoPath, "repo", "", "repository root")
	root.AddCommand(versionCommand(version, commit, date, jsonOutput))
	root.AddCommand(daemonCommand(repoPath, jsonOutput))
	root.AddCommand(hookCommand(repoPath))
	root.AddCommand(initCommand(repoPath, jsonOutput))
	root.AddCommand(setupCommand(jsonOutput))
	root.AddCommand(enableCommand(jsonOutput))
	root.AddCommand(agentsCommand(jsonOutput))
	root.AddCommand(disableCommand(jsonOutput))
	root.AddCommand(runCommandWithJSON(repoPath, jsonOutput, false))
	root.AddCommand(acpCommand(repoPath))
	root.AddCommand(uninstallCommand(repoPath, jsonOutput))
	root.AddCommand(logCommand(repoPath, jsonOutput))
	root.AddCommand(briefCommand(repoPath, jsonOutput))
	root.AddCommand(sessionsCommand(repoPath, jsonOutput))
	root.AddCommand(sessionCommand(repoPath, jsonOutput))
	root.AddCommand(turnsCommand(repoPath, jsonOutput))
	root.AddCommand(showCommand(repoPath, jsonOutput))
	root.AddCommand(anchorCommand(repoPath, jsonOutput))
	root.AddCommand(rewindCommand(repoPath, jsonOutput))
	root.AddCommand(revertCommand(repoPath, jsonOutput))
	root.AddCommand(statusCommand(repoPath, jsonOutput))
	root.AddCommand(tuiCommand(repoPath, jsonOutput))
	root.AddCommand(doctorCommand(repoPath, jsonOutput))
	root.AddCommand(whyCommand(repoPath, jsonOutput), explainCommand(repoPath, jsonOutput))
	root.AddCommand(blameCommand(repoPath, jsonOutput))
	root.AddCommand(diffCommand(repoPath, jsonOutput))
	root.AddCommand(messagesCommand(repoPath, jsonOutput))
	root.AddCommand(searchCommand(repoPath, jsonOutput))
	root.AddCommand(activityCommand(repoPath, jsonOutput))
	root.AddCommand(statsCommand(repoPath, jsonOutput))
	root.AddCommand(trailCommand(repoPath, jsonOutput))
	root.AddCommand(worktreeCommand(repoPath, jsonOutput))
	root.AddCommand(forkCommand(repoPath, jsonOutput))
	root.AddCommand(resumeCommand(repoPath, jsonOutput))
	root.AddCommand(mcpCommand(repoPath, version))
	root.AddCommand(gcCommand(repoPath, jsonOutput))
	root.AddCommand(updateCommand(jsonOutput, version))
	root.AddCommand(changelogCommand(jsonOutput))
	root.AddCommand(upgradeCommand(jsonOutput, version))
	root.AddCommand(exportCommandWithVersion(repoPath, jsonOutput, version))
	root.AddCommand(loginCommand(repoPath, jsonOutput))
	root.AddCommand(logoutCommand(repoPath, jsonOutput))
	root.AddCommand(whoamiCommand(repoPath, jsonOutput))
	root.AddCommand(connectCommand(repoPath, jsonOutput))
	root.AddCommand(syncCommand(repoPath, jsonOutput))
	root.AddCommand(agentCommand(repoPath, jsonOutput))
	root.AddCommand(dispatchCommand(repoPath, jsonOutput))
	root.AddCommand(cleanCommand(repoPath, jsonOutput))
	root.AddCommand(apiCommand(repoPath, jsonOutput))
	root.AddCommand(contextCommand(repoPath, jsonOutput))
	root.AddCommand(companionsCommand(repoPath, jsonOutput))
	root.AddCommand(dashboardCommand(repoPath, jsonOutput))
	root.AddCommand(commentsCommand(repoPath, jsonOutput))
	root.AddCommand(timelineCommand(repoPath, jsonOutput))
	root.AddCommand(dagCommand(repoPath, jsonOutput))
	root.AddCommand(handoffCommand(repoPath, jsonOutput))
	root.AddCommand(cloudRunCommand(repoPath, jsonOutput))
	root.AddCommand(gitNativeCommand(repoPath, jsonOutput))
	root.AddCommand(configCommand(repoPath, jsonOutput))
	root.AddCommand(notesCommand(repoPath, jsonOutput))
	root.AddCommand(evidenceCommand(repoPath, jsonOutput))
	root.AddCommand(keysCommand(jsonOutput))
	root.AddCommand(reportCommand(repoPath, jsonOutput))
	root.AddCommand(policyCommand(repoPath, jsonOutput), verifyCommand(repoPath, jsonOutput))
	root.AddCommand(configureCommand(repoPath, jsonOutput))
	root.AddCommand(commitTrailerHookCommand(repoPath))
	root.AddCommand(shadowCommand(repoPath, jsonOutput))
	root.AddCommand(tokensCommand(repoPath, jsonOutput))
	root.AddCommand(expertsCommand(repoPath, jsonOutput))
	root.AddCommand(importCommand(repoPath, jsonOutput))
	root.AddCommand(opCommand(repoPath, jsonOutput))
	root.AddCommand(undoCommand(repoPath, jsonOutput))
	root.AddCommand(reviewCommand(repoPath, jsonOutput))
	root.AddCommand(agentHelpCommand(repoPath, jsonOutput))
	root.AddCommand(pluginManagerCommand(repoPath, jsonOutput))
	root.AddCommand(authCommand(repoPath, jsonOutput))
	root.AddCommand(checkpointCommand(repoPath, jsonOutput))
	root.AddCommand(recapCommand(repoPath, jsonOutput))
	root.AddCommand(labsCommand(jsonOutput))
	groupCommands(root)
	return root
}

// exitCode maps a command error to the process exit status: a review, trail,
// policy or verification gate hit is 2, a wrapped agent's status is preserved, and anything else is 1.
func exitCode(err error) int {
	if err == nil {
		return 0
	}
	var gate gateExit
	var trailGate trailGateExit
	var policyGate policyGateExit
	var unverified verifyExit
	var refused revertExit
	if errors.As(err, &gate) || errors.As(err, &trailGate) || errors.As(err, &policyGate) || errors.As(err, &unverified) || errors.As(err, &refused) {
		return 2
	}
	var agentErr agentExit
	if errors.As(err, &agentErr) {
		return agentErr.code
	}
	return 1
}
