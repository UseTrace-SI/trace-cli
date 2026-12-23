package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"

	"github.com/UseTrace-SI/trace-cli/internal/adapters"
	"github.com/UseTrace-SI/trace-cli/internal/capability"
	"github.com/spf13/cobra"
)

func agentShowCommand(jsonOutput *bool) *cobra.Command {
	return &cobra.Command{Use: "show [name]", Short: "Show what Trace records for an agent, and whether that was checked with the real one", Args: cobra.MaximumNArgs(1), RunE: func(c *cobra.Command, args []string) error {
		m, err := capability.Build()
		if err != nil {
			return err
		}
		out := c.OutOrStdout()
		if len(args) == 0 {
			if *jsonOutput {
				return json.NewEncoder(out).Encode(m)
			}
			return printAgents(out, m)
		}
		for _, a := range m.Agents {
			if a.Name != args[0] {
				continue
			}
			if *jsonOutput {
				return json.NewEncoder(out).Encode(a)
			}
			return printAgent(out, a)
		}
		return fmt.Errorf("unknown agent %q; `trace agent show` lists them", args[0])
	}}
}

// liveCheck says what the latest live run on a system showed, in a few words.
func liveCheck(a capability.Acceptance) string {
	date, _, _ := strings.Cut(a.CheckedAt, "T")
	switch a.Status {
	case capability.Verified:
		return "passed " + date
	case capability.Failed:
		return "failed " + date
	}
	return "no receipt"
}

func printAgents(out io.Writer, m capability.Manifest) error {
	fmt.Fprintf(out, "%d agents: %d passed a live check with the real agent, %d are covered by offline tests only.\n\n", m.Counts.Agents, m.Counts.Verified, m.Counts.Preview)
	w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "AGENT\tLIVE CHECK\tPROMPT\tTOOLS\tSUBAGENTS\tUSAGE\tSNAPSHOTS\tRESUME\tREVIEW")
	for _, a := range m.Agents {
		r := a.Records
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n", a.Name, liveCheck(a.Acceptance["linux"]), r.Prompt, r.Tools, r.Subagents, r.Usage, r.Snapshots, r.Resume, r.Review)
	}
	if err := w.Flush(); err != nil {
		return err
	}
	fmt.Fprintln(out, "\nLive checks ran on Linux. Also recorded:")
	for _, o := range m.Others {
		fmt.Fprintf(out, "  %s (%s)\n", o.Name, o.Command)
	}
	_, err := fmt.Fprintln(out, "\ntrace agent show NAME explains one agent. --json prints the full manifest.")
	return err
}

func printAgent(out io.Writer, a capability.Integration) error {
	kind := map[adapters.Type]string{
		adapters.Native:   "Trace hears from the agent itself",
		adapters.Bridge:   "a bridge you add to your own code",
		adapters.Launched: "records what `trace run` starts",
	}[a.Type]
	fmt.Fprintf(out, "%s (%s): %s\n", a.DisplayName, a.Name, kind)
	release := a.Since
	if !capability.Released(a.Since) {
		release += ", not released yet"
	}
	fmt.Fprintf(out, "Since %s\n\nLive check with the real agent\n", release)
	for _, system := range capability.Systems {
		acceptance := a.Acceptance[system]
		fmt.Fprintf(out, "  %-8s %s", system, liveCheck(acceptance))
		if acceptance.Status != capability.NoReceipt {
			fmt.Fprintf(out, ", %s %s, Trace %s", a.DisplayName, acceptance.AgentVersion, acceptance.TraceVersion)
			if !acceptance.ReleaseBuild {
				fmt.Fprintf(out, " before its release (%.7s)", acceptance.TraceCommit)
			}
		}
		if len(acceptance.FailedChecks) > 0 {
			fmt.Fprintf(out, ": %s", strings.ReplaceAll(strings.Join(acceptance.FailedChecks, ", "), "_", " "))
		}
		fmt.Fprintln(out)
	}
	r := a.Records
	fmt.Fprintln(out, "\nRecords")
	for _, row := range []struct {
		name  string
		value adapters.Support
	}{
		{"prompt", r.Prompt}, {"tools and files", r.Tools}, {"files read", r.Reads}, {"response", r.Response}, {"subagents", r.Subagents},
		{"token usage", r.Usage}, {"snapshot per turn", r.Snapshots}, {"line attribution", r.Attribution},
		{"rewind", r.Restore}, {"import of old chats", r.Import}, {"started by resume", r.Resume}, {"handed to others", r.HandoffFrom},
		{"session brief", r.SessionBrief}, {"runs as reviewer", r.Review},
	} {
		fmt.Fprintf(out, "  %-20s %s\n", row.name, row.value)
	}
	fmt.Fprintf(out, "\nLimits\n  %s\n\nEnable it\n", a.Limits)
	if a.Setup.Repository {
		fmt.Fprintf(out, "  trace init --agent %s     this repository\n", a.Name)
	}
	if a.Setup.EveryRepository {
		fmt.Fprintf(out, "  trace enable --agent %s   every repository\n", a.Name)
	}
	if a.Setup.Run {
		fmt.Fprintf(out, "  trace run %s --prompt \"...\"\n", a.Name)
	}
	return nil
}
