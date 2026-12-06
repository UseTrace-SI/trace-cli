package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/UseTrace-SI/trace-cli/internal/platform"
	"github.com/spf13/cobra"
)

// discoverExternalAgents returns names of trace-agent-<name> executables on PATH.
func discoverExternalAgents() map[string]string {
	out := map[string]string{}
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if e.IsDir() {
				continue
			}
			name := e.Name()
			if !strings.HasPrefix(name, "trace-agent-") {
				continue
			}
			info, err := e.Info()
			if err != nil || !platform.IsProgram(info) {
				continue
			}
			agentName := platform.ProgramName(strings.TrimPrefix(name, "trace-agent-"))
			if agentName == "" {
				continue
			}
			if _, seen := out[agentName]; !seen {
				out[agentName] = filepath.Join(dir, name)
			}
		}
	}
	return out
}

// ExternalAgentRequest is the JSON envelope sent to an external agent binary.
type ExternalAgentRequest struct {
	Command string          `json:"command"`
	Repo    string          `json:"repo,omitempty"`
	Payload json.RawMessage `json:"payload,omitempty"`
}

// runExternalAgent invokes a trace-agent binary with the given request over stdin/stdout.
func runExternalAgent(bin, repo, command string, payload any) (json.RawMessage, error) {
	req := ExternalAgentRequest{Command: command, Repo: repo}
	if payload != nil {
		b, err := json.Marshal(payload)
		if err != nil {
			return nil, err
		}
		req.Payload = b
	}
	input, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(bin)
	cmd.Stdin = strings.NewReader(string(input))
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("external agent %s: %w", bin, err)
	}
	return json.RawMessage(strings.TrimSpace(string(out))), nil
}

// registerExternalAgents adds discovered trace-agent-<name> binaries as
// `trace agent <name>` subcommands and a `trace agent external list` command.
func registerExternalAgents(agentCmd *cobra.Command, repoPath *string, jsonOutput *bool) {
	agents := discoverExternalAgents()
	for name, bin := range agents {
		name, bin := name, bin
		sub := &cobra.Command{Use: name + " <command>", Short: "external agent: " + name, Args: cobra.MaximumNArgs(1), RunE: func(c *cobra.Command, args []string) error {
			command := "status"
			if len(args) > 0 {
				command = args[0]
			}
			root, _ := rootFromFlag(*repoPath)
			out, err := runExternalAgent(bin, root, command, nil)
			if err != nil {
				return err
			}
			if *jsonOutput {
				var v any
				if json.Unmarshal(out, &v) == nil {
					return json.NewEncoder(c.OutOrStdout()).Encode(v)
				}
			}
			_, err = fmt.Fprintln(c.OutOrStdout(), string(out))
			return err
		}}
		agentCmd.AddCommand(sub)
	}
	list := &cobra.Command{Use: "external list", Short: "List discovered external agent binaries", RunE: func(c *cobra.Command, _ []string) error {
		if *jsonOutput {
			return json.NewEncoder(c.OutOrStdout()).Encode(agents)
		}
		if len(agents) == 0 {
			_, err := fmt.Fprintln(c.OutOrStdout(), "No external agents found (install trace-agent-<name> on PATH)")
			return err
		}
		for name, bin := range agents {
			if _, err := fmt.Fprintf(c.OutOrStdout(), "%s\t%s\n", name, bin); err != nil {
				return err
			}
		}
		return nil
	}}
	agentCmd.AddCommand(list)
}
