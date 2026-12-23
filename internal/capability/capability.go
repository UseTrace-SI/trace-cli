// Package capability is the one statement of what each integration records,
// how that was checked and which release has it. `trace version --json`,
// `trace agents show`, docs/capabilities.json, the tables in docs/agents.md
// and the website all come from Build.
//
// What an integration records is declared by its adapter. Whether it works
// with the real agent is not declared anywhere: it follows from the live
// acceptance records in acceptance.json, which scripts/record_acceptance.py
// makes from receipts of scripts/live_acceptance.py. An integration without
// a passing record is never shown as verified.
package capability

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"time"

	"github.com/UseTrace-SI/trace-cli/internal/adapters"
)

// Format versions the manifest. New keys may be added without a bump;
// removing or changing a key bumps it.
const Format = 1

// Status is the result of the latest live check of an integration.
type Status string

const (
	// Verified: the latest live run on this system passed.
	Verified Status = "verified"
	// Failed: the latest live run on this system failed.
	Failed Status = "failed"
	// NoReceipt: no receipt of a live run on this system exists. Offline
	// tests cover the integration.
	NoReceipt Status = "no_receipt"
)

// Systems are the operating systems Trace is published for.
var Systems = []string{"linux", "macos", "windows"}

// Release is one published version.
type Release struct {
	Version string `json:"version"`
	Date    string `json:"date"`
	// Commit is the trace-cli commit the published binaries report.
	Commit string `json:"commit"`
}

// Releases lists the published versions, oldest first. A test compares it
// with CHANGELOG.md.
var Releases = []Release{
	{"0.0.1", "2026-12-09", "5e8126a0fd4502be28d00d57d036b4d5ac2731a4"},
	{"0.0.2", "2026-12-15", "234cb99d78ba8e92edefd0106f643074d5c1c366"},
	{"0.0.3", "2026-12-22", "0811a60aa803729aa5e5984a31723f2036e5e81e"},
}

// Next is the version unreleased work will carry.
const Next = "0.0.4"

// Record is one live acceptance run.
type Record struct {
	Agent        string   `json:"agent"`
	AgentVersion string   `json:"agent_version"`
	OS           string   `json:"os"`
	Status       string   `json:"status"`
	Capture      string   `json:"capture,omitempty"`
	FinishedAt   string   `json:"finished_at"`
	TraceVersion string   `json:"trace_version,omitempty"`
	TraceCommit  string   `json:"trace_commit,omitempty"`
	Binary       string   `json:"trace_binary_sha256"`
	Receipt      string   `json:"receipt_sha256"`
	FailedChecks []string `json:"failed_checks,omitempty"`
}

// Acceptance is what is known about one integration on one system.
type Acceptance struct {
	Status Status `json:"status"`
	// The latest run. Empty when Status is no_receipt.
	AgentVersion string `json:"agent_version,omitempty"`
	TraceVersion string `json:"trace_version,omitempty"`
	TraceCommit  string `json:"trace_commit,omitempty"`
	// ReleaseBuild reports that the run used the published build of
	// TraceVersion, not a build from before the release.
	ReleaseBuild bool     `json:"release_build,omitempty"`
	CheckedAt    string   `json:"checked_at,omitempty"`
	FailedChecks []string `json:"failed_checks,omitempty"`
	Receipt      string   `json:"receipt_sha256,omitempty"`
}

// Setup is where an integration can be enabled.
type Setup struct {
	Repository      bool `json:"repository"`
	EveryRepository bool `json:"every_repository"`
	Run             bool `json:"run"`
}

// Records is what an integration records, and what Trace can do with it.
type Records struct {
	Prompt    adapters.Support `json:"prompt"`
	Tools     adapters.Support `json:"tools"`
	Reads     adapters.Support `json:"reads"`
	Response  adapters.Support `json:"response"`
	Subagents adapters.Support `json:"subagents"`
	Usage     adapters.Support `json:"usage"`
	Snapshots adapters.Support `json:"snapshots"`
	// Attribution of lines is as reliable as the snapshots it compares.
	Attribution adapters.Support `json:"attribution"`
	// Restore is `trace rewind` to a recorded turn.
	Restore adapters.Support `json:"restore"`
	// Import is `trace import --from` for older conversations.
	Import adapters.Support `json:"import"`
	// Resume is `trace resume` and `trace fork` starting this agent.
	Resume adapters.Support `json:"resume"`
	// HandoffFrom is another agent continuing this agent's session.
	HandoffFrom adapters.Support `json:"handoff_from"`
	// SessionBrief is recent history given to a new session.
	SessionBrief adapters.Support `json:"session_brief"`
	// Review is `trace review` running this agent as a reviewer.
	Review adapters.Support `json:"review"`
}

// Integration is one entry of the manifest.
type Integration struct {
	Name        string        `json:"name"`
	DisplayName string        `json:"display_name"`
	Type        adapters.Type `json:"type"`
	// Status is verified when the latest run passed on at least one system
	// and failed on none, failed when it failed on any, else no_receipt.
	Status Status `json:"status"`
	// Since is the first release with this integration. A version that is
	// not in Releases is not published yet.
	Since      string                `json:"since"`
	Setup      Setup                 `json:"setup"`
	Records    Records               `json:"records"`
	Acceptance map[string]Acceptance `json:"acceptance"`
	Limits     string                `json:"limits"`
}

// Counts are the numbers other pages may quote.
type Counts struct {
	// Agents is every coding-agent integration. Git and the Agent Client
	// Protocol are not agents and are not counted.
	Agents    int `json:"agents"`
	Verified  int `json:"verified"`
	Preview   int `json:"preview"`
	Native    int `json:"native"`
	Bridges   int `json:"bridges"`
	Launchers int `json:"launchers"`
}

// Manifest is the whole statement.
type Manifest struct {
	Format   int       `json:"format"`
	Releases []Release `json:"releases"`
	Next     string    `json:"next"`
	Counts   Counts    `json:"counts"`
	// Agents are the coding-agent integrations in registry order.
	Agents []Integration `json:"agents"`
	// Others work with any agent and are not counted as agents.
	Others []Other `json:"others"`
	// Imports are the other sources `trace import --from` reads.
	Imports []Import `json:"imports"`
	// CheckedLive names what a passing acceptance record proves. The rest
	// of an integration's records is covered by offline tests only.
	CheckedLive []string `json:"checked_live"`
}

// Other is an integration that is not one agent: Git, or a protocol.
type Other struct {
	Name    string `json:"name"`
	Command string `json:"command"`
	Status  Status `json:"status"`
	Since   string `json:"since"`
	Limits  string `json:"limits"`
}

// Import is a source of older history or attribution.
type Import struct {
	From   string `json:"from"`
	Reads  string `json:"reads"`
	Status Status `json:"status"`
	Since  string `json:"since"`
}

var checkedLive = []string{
	"the agent runs with Trace enabled and exits normally",
	"a completed turn is recorded",
	"the file the agent changed is in the turn's snapshot",
}

var others = []Other{
	{"Git", "trace init", NoReceipt, "0.0.1", "Its post-commit and post-rewrite hooks link commits, amends and rebases to turns. They record no agent activity."},
	{"Agent Client Protocol", "trace acp -- <agent command>", NoReceipt, "0.0.1", "Records what the editor and the agent exchange. Edits the agent makes without reporting them come from a scan."},
}

var imports = []Import{
	{"aider", "Aider's chat history file", NoReceipt, "0.0.2"},
	{"continue", "Continue's saved sessions", NoReceipt, "0.0.2"},
	{"git-ai", "line attribution in Git AI's notes", NoReceipt, "0.0.1"},
	{"agent-trace", "line attribution in Agent Trace records", NoReceipt, "0.0.2"},
}

//go:embed acceptance.json
var acceptanceJSON []byte

var (
	hexCommit = regexp.MustCompile(`^[0-9a-f]{40}$`)
	hexSHA256 = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// Acceptances returns the acceptance records in acceptance.json.
func Acceptances() ([]Record, error) { return parseRecords(acceptanceJSON) }

func parseRecords(raw []byte) ([]Record, error) {
	var file struct {
		Format  int      `json:"format"`
		Records []Record `json:"records"`
	}
	if err := json.Unmarshal(raw, &file); err != nil {
		return nil, fmt.Errorf("acceptance records: %w", err)
	}
	if file.Format != 1 {
		return nil, fmt.Errorf("acceptance records: unknown format %d", file.Format)
	}
	for i, r := range file.Records {
		if err := r.valid(); err != nil {
			return nil, fmt.Errorf("acceptance record %d (%s): %w", i, r.Agent, err)
		}
	}
	return file.Records, nil
}

func (r Record) valid() error {
	if _, ok := adapters.Lookup(r.Agent); !ok {
		return fmt.Errorf("unknown agent")
	}
	if r.AgentVersion == "" {
		return fmt.Errorf("no agent version")
	}
	if !slices.Contains(Systems, r.OS) {
		return fmt.Errorf("unknown system %q", r.OS)
	}
	if _, err := time.Parse(time.RFC3339, r.FinishedAt); err != nil {
		return fmt.Errorf("invalid time %q", r.FinishedAt)
	}
	if !hexSHA256.MatchString(r.Binary) || !hexSHA256.MatchString(r.Receipt) {
		return fmt.Errorf("no binary or receipt digest")
	}
	if r.TraceCommit != "" && !hexCommit.MatchString(r.TraceCommit) {
		return fmt.Errorf("invalid commit %q", r.TraceCommit)
	}
	switch r.Status {
	case "passed":
		if len(r.FailedChecks) > 0 {
			return fmt.Errorf("passed with failed checks")
		}
	case "failed", "blocked":
	default:
		return fmt.Errorf("unknown status %q", r.Status)
	}
	return nil
}

// latest returns the newest record of agent on system. A blocked run did not
// test anything, so it never replaces an earlier result.
func latest(records []Record, agent, system string) (Record, bool) {
	var found Record
	for _, r := range records {
		if r.Agent == agent && r.OS == system && r.Status != "blocked" && r.FinishedAt > found.FinishedAt {
			found = r
		}
	}
	return found, found.FinishedAt != ""
}

func acceptance(records []Record, agent string) (map[string]Acceptance, Status) {
	out := make(map[string]Acceptance, len(Systems))
	overall := NoReceipt
	for _, system := range Systems {
		r, ok := latest(records, agent, system)
		if !ok {
			out[system] = Acceptance{Status: NoReceipt}
			continue
		}
		a := Acceptance{Status: Failed, AgentVersion: r.AgentVersion, TraceVersion: r.TraceVersion, TraceCommit: r.TraceCommit,
			CheckedAt: r.FinishedAt, FailedChecks: r.FailedChecks, Receipt: r.Receipt}
		if r.Status == "passed" {
			a.Status = Verified
		}
		a.ReleaseBuild = slices.ContainsFunc(Releases, func(rel Release) bool {
			return rel.Version == r.TraceVersion && rel.Commit == r.TraceCommit
		})
		out[system] = a
		if a.Status == Failed || overall == NoReceipt {
			overall = a.Status
		}
	}
	return out, overall
}

func provided(ok bool) adapters.Support {
	if ok {
		return adapters.Yes
	}
	return adapters.No
}

// since holds integrations that are newer than the first release.
var since = map[string]string{}

func integration(a adapters.Adapter, records []Record) Integration {
	caps := a.Capabilities()
	name := a.Name()
	_, project := adapters.ForProject(name)
	_, global := adapters.ForGlobal(name)
	_, run := a.(adapters.Runner)
	_, launch := a.(adapters.Launcher)
	_, brief := a.(adapters.SessionContexter)
	accepted, status := acceptance(records, name)
	first := since[name]
	if first == "" {
		first = Releases[0].Version
	}
	out := Integration{
		Name: name, DisplayName: caps.DisplayName, Type: caps.Type, Status: status, Since: first,
		Setup:      Setup{Repository: project, EveryRepository: global, Run: run},
		Acceptance: accepted, Limits: caps.Limits,
	}
	out.Records = Records{
		Prompt: caps.Prompt, Tools: caps.Tools, Reads: caps.Reads, Response: caps.Response,
		Subagents: caps.Subagents, Usage: caps.Usage, Snapshots: caps.Snapshots,
		Attribution: caps.Snapshots, Restore: adapters.Yes, HandoffFrom: adapters.Yes,
		Import:       provided(slices.ContainsFunc(imports, func(i Import) bool { return i.From == name })),
		Resume:       provided(launch),
		SessionBrief: provided(brief),
		Review:       provided(slices.Contains(adapters.ReviewNames(), name)),
	}
	return out
}

// Build returns the manifest of this source tree.
func Build() (Manifest, error) {
	records, err := Acceptances()
	if err != nil {
		return Manifest{}, err
	}
	return build(records), nil
}

func build(records []Record) Manifest {
	m := Manifest{Format: Format, Releases: Releases, Next: Next, Others: others, Imports: imports, CheckedLive: checkedLive}
	for _, a := range adapters.All() {
		if a.Capabilities().Type == adapters.GitHooks {
			continue
		}
		item := integration(a, records)
		m.Agents = append(m.Agents, item)
		m.Counts.Agents++
		if item.Status == Verified {
			m.Counts.Verified++
		} else {
			m.Counts.Preview++
		}
		switch item.Type {
		case adapters.Native:
			m.Counts.Native++
		case adapters.Bridge:
			m.Counts.Bridges++
		case adapters.Launched:
			m.Counts.Launchers++
		}
	}
	return m
}

// Released reports whether version is published.
func Released(version string) bool {
	return slices.ContainsFunc(Releases, func(r Release) bool { return r.Version == version })
}
