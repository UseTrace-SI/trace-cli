package cli

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/UseTrace-SI/trace-cli/internal/adapters"
	"github.com/UseTrace-SI/trace-cli/internal/capability"
)

var updateDocs = flag.Bool("update-docs", false, "rewrite docs/capabilities.json and the tables generated from it")

type releasedCapabilities struct {
	Version string   `json:"version"`
	Commit  string   `json:"commit"`
	Added   []string `json:"added"`
	Removed []string `json:"removed"`
}

// capabilityFile is docs/capabilities.json: the manifest, and since when each
// command and flag exists.
type capabilityFile struct {
	capability.Manifest
	// Commands maps each command, "command --flag" and "agent:name" to the
	// first release that has it. Next means it is not released yet.
	Commands map[string]string `json:"commands"`
	// Removed maps what an earlier release had to the release without it.
	Removed map[string]string `json:"removed"`
}

// released reads what the published binaries said they can do, as recorded by
// scripts/released_capabilities.py.
func released(t *testing.T) []releasedCapabilities {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "released.json"))
	if err != nil {
		t.Fatal(err)
	}
	var list []releasedCapabilities
	if err := json.Unmarshal(b, &list); err != nil {
		t.Fatal(err)
	}
	if len(list) != len(capability.Releases) {
		t.Fatalf("released.json has %d releases, capability.Releases has %d; run scripts/released_capabilities.py on the new binary", len(list), len(capability.Releases))
	}
	for i, r := range capability.Releases {
		if list[i].Version != r.Version || list[i].Commit != r.Commit {
			t.Fatalf("released.json has %s %s, capability.Releases has %s %s", list[i].Version, list[i].Commit, r.Version, r.Commit)
		}
	}
	return list
}

func capabilitiesNow(t *testing.T) capabilityFile {
	t.Helper()
	m, err := capability.Build()
	if err != nil {
		t.Fatal(err)
	}
	var repoPath string
	var jsonOutput bool
	now, _ := commandCapabilities(newRootCommand(&repoPath, &jsonOutput, "dev", "", ""))
	file := capabilityFile{Manifest: m, Commands: map[string]string{}, Removed: map[string]string{}}
	since := map[string]string{}
	for _, r := range released(t) {
		for _, name := range r.Added {
			since[name] = r.Version
			delete(file.Removed, name)
		}
		for _, name := range r.Removed {
			delete(since, name)
			file.Removed[name] = r.Version
		}
	}
	for _, name := range now {
		file.Commands[name] = since[name]
		if since[name] == "" {
			file.Commands[name] = capability.Next
		}
		delete(since, name)
	}
	for name := range since {
		file.Removed[name] = capability.Next
	}
	return file
}

// The capability file and the tables generated from it are current. After a
// change run
//
//	go test ./internal/cli -run TestCapabilityDocs -update-docs
func TestCapabilityDocs(t *testing.T) {
	file := capabilitiesNow(t)
	var out bytes.Buffer
	enc := json.NewEncoder(&out)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(file); err != nil {
		t.Fatal(err)
	}
	sameFile(t, filepath.Join("..", "..", "docs", "capabilities.json"), out.String())

	agents := filepath.Join("..", "..", "docs", "agents.md")
	b, err := os.ReadFile(agents)
	if err != nil {
		t.Fatal(err)
	}
	text := string(b)
	for name, table := range map[string]string{"list": agentTable(file.Manifest), "live": liveTable(file.Manifest), "records": recordTable(file.Manifest)} {
		text = replaceBlock(t, text, name, table)
	}
	sameFile(t, agents, text)
}

func sameFile(t *testing.T, path, want string) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if string(got) == want {
		return
	}
	if !*updateDocs {
		t.Errorf("%s is out of date; run go test ./internal/cli -run TestCapabilityDocs -update-docs", filepath.Base(path))
		return
	}
	if err := os.WriteFile(path, []byte(want), 0o644); err != nil {
		t.Fatal(err)
	}
}

func replaceBlock(t *testing.T, text, name, table string) string {
	t.Helper()
	begin, end := "<!-- generated:"+name+" -->\n", "<!-- /generated:"+name+" -->"
	head, rest, ok := strings.Cut(text, begin)
	_, tail, ok2 := strings.Cut(rest, end)
	if !ok || !ok2 {
		t.Fatalf("no %s block in docs/agents.md", name)
	}
	return head + begin + table + end + tail
}

func supportWord(ok bool) string {
	if ok {
		return "Yes"
	}
	return "No"
}

func agentTable(m capability.Manifest) string {
	var b strings.Builder
	b.WriteString("| Agent | `--agent` name | Kind | Live check | One repository | Every repository | Other |\n| --- | --- | --- | --- | --- | --- | --- |\n")
	kinds := map[adapters.Type]string{adapters.Native: "Agent", adapters.Bridge: "Bridge in your code", adapters.Launched: "Launcher"}
	for _, a := range m.Agents {
		live := "Preview"
		switch a.Status {
		case capability.Verified:
			live = "Verified"
		case capability.Failed:
			live = "Failing"
		}
		var other []string
		if a.Records.Resume == adapters.Yes {
			other = append(other, "launch")
		}
		if a.Setup.Run {
			other = append(other, "`trace run "+a.Name+"`")
		}
		if a.Records.Review == adapters.Yes {
			other = append(other, "review")
		}
		if a.Records.Import == adapters.Yes {
			other = append(other, "import")
		}
		fmt.Fprintf(&b, "| %s | `%s` | %s | %s | %s | %s | %s |\n", a.DisplayName, a.Name, kinds[a.Type], live, supportWord(a.Setup.Repository), supportWord(a.Setup.EveryRepository), strings.Join(other, ", "))
	}
	return b.String()
}

func liveTable(m capability.Manifest) string {
	var b strings.Builder
	b.WriteString("| Agent | Linux | macOS | Windows |\n| --- | --- | --- | --- |\n")
	for _, a := range m.Agents {
		if a.Status == capability.NoReceipt {
			continue
		}
		fmt.Fprintf(&b, "| %s |", a.DisplayName)
		for _, system := range []string{"linux", "macos", "windows"} {
			r := a.Acceptance[system]
			cell := "No receipt"
			if r.Status != capability.NoReceipt {
				word := "Passed"
				if r.Status == capability.Failed {
					word = "Failed"
				}
				build := "published build"
				if !r.ReleaseBuild {
					build = fmt.Sprintf("build before the release, `%.7s`", r.TraceCommit)
				}
				date, _, _ := strings.Cut(r.CheckedAt, "T")
				cell = fmt.Sprintf("%s %s with version %s, Trace %s (%s)", word, date, r.AgentVersion, r.TraceVersion, build)
			}
			fmt.Fprintf(&b, " %s |", cell)
		}
		b.WriteString("\n")
	}
	return b.String()
}

func recordTable(m capability.Manifest) string {
	var b strings.Builder
	b.WriteString("| Agent | Prompt | Tools and files | Files read | Response | Subagents | Tokens | Snapshot per turn | Main limit |\n| --- | --- | --- | --- | --- | --- | --- | --- | --- |\n")
	word := map[adapters.Support]string{adapters.Yes: "Yes", adapters.Partial: "Partial", adapters.No: "No"}
	for _, a := range m.Agents {
		r := a.Records
		fmt.Fprintf(&b, "| %s | %s | %s | %s | %s | %s | %s | %s | %s |\n", a.DisplayName, word[r.Prompt], word[r.Tools], word[r.Reads], word[r.Response], word[r.Subagents], word[r.Usage], word[r.Snapshots], a.Limits)
	}
	return b.String()
}

// Numbers and versions that people read elsewhere come from the manifest.
func TestDocsQuoteTheManifest(t *testing.T) {
	m, err := capability.Build()
	if err != nil {
		t.Fatal(err)
	}
	read := func(parts ...string) string {
		b, err := os.ReadFile(filepath.Join(append([]string{"..", ".."}, parts...)...))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	// The newest dated heading is the current release.
	heading := regexp.MustCompile(`(?m)^## \[(\d+\.\d+\.\d+)\] - \d{4}-`).FindStringSubmatch(read("CHANGELOG.md"))
	if heading == nil {
		t.Fatal("CHANGELOG.md has no release")
	}
	latest := heading[1]
	readme := read("README.md")
	for _, want := range []string{
		fmt.Sprintf("%d agents share one timeline: %d verified against the real agents and %d in Preview", m.Counts.Agents, m.Counts.Verified, m.Counts.Preview),
		latest + " is the current public version",
	} {
		if !strings.Contains(readme, want) {
			t.Errorf("README.md does not say %q", want)
		}
	}
	for _, a := range m.Agents {
		row := strings.Contains(readme, "\n| "+a.DisplayName+" | Real ")
		if row != (a.Status == capability.Verified) {
			t.Errorf("README.md lists %s as verified: %t, manifest: %s", a.DisplayName, row, a.Status)
		}
		if a.Status != capability.Verified && !strings.Contains(readme, a.DisplayName+" (`"+a.Name+"`)") {
			t.Errorf("README.md does not list %s (`%s`) as a preview", a.DisplayName, a.Name)
		}
	}
	// Install examples pin the current release.
	pinned := regexp.MustCompile(`(?:--version v|-Version v|TRACE_VERSION = 'v|downloads/v|version ")(\d+\.\d+\.\d+)`)
	for _, name := range []string{"README.md", "docs/install.md", "docs/windows.md", "Formula/trace.rb"} {
		found := pinned.FindAllStringSubmatch(read(strings.Split(name, "/")...), -1)
		if len(found) == 0 {
			t.Errorf("%s names no version", name)
		}
		for _, f := range found {
			if f[1] != latest {
				t.Errorf("%s: %q does not name the current release %s", name, f[0], latest)
			}
		}
	}
	// Commands in the README exist, and are marked when not released yet.
	file := capabilitiesNow(t)
	for _, f := range regexp.MustCompile("`trace ([a-z][a-z-]+(?: [a-z][a-z-]+)?)").FindAllStringSubmatch(readme, -1) {
		name := f[1]
		if _, ok := file.Commands[name]; !ok {
			name, _, _ = strings.Cut(name, " ")
		}
		if since, ok := file.Commands[name]; !ok && !slices.Contains([]string{"brain", "graph"}, name) {
			t.Errorf("README.md names `trace %s`, which does not exist", f[1])
		} else if since == capability.Next && latest != capability.Next {
			t.Errorf("README.md names `trace %s`, which is not released yet", f[1])
		}
	}
}
