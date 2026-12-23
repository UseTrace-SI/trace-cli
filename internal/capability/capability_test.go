package capability

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/UseTrace-SI/trace-cli/internal/adapters"
	"github.com/UseTrace-SI/trace-cli/internal/event"
)

func built(t *testing.T) Manifest {
	t.Helper()
	m, err := Build()
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestEveryAdapterStatesWhatItRecords(t *testing.T) {
	support := []adapters.Support{adapters.Yes, adapters.Partial, adapters.No}
	for _, a := range adapters.All() {
		caps := a.Capabilities()
		if caps.DisplayName == "" || caps.Limits == "" {
			t.Errorf("%s: no display name or limits", a.Name())
		}
		if caps.Type == adapters.GitHooks {
			continue
		}
		if !slices.Contains([]adapters.Type{adapters.Native, adapters.Bridge, adapters.Launched}, caps.Type) {
			t.Errorf("%s: type %q", a.Name(), caps.Type)
		}
		for name, value := range map[string]adapters.Support{"prompt": caps.Prompt, "tools": caps.Tools, "reads": caps.Reads, "response": caps.Response, "subagents": caps.Subagents, "usage": caps.Usage, "snapshots": caps.Snapshots} {
			if !slices.Contains(support, value) {
				t.Errorf("%s: %s is %q", a.Name(), name, value)
			}
		}
	}
}

// What an adapter states must match what its decoder makes of the recorded
// hook payloads, or what its session or transcript reader returns.
func TestStatedRecordsMatchDecodedPayloads(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "cmd", "trace", "testdata", "golden", "hook_payloads.json"))
	if err != nil {
		t.Fatal(err)
	}
	var payloads []struct{ Agent, Event, Stdin string }
	if err := json.Unmarshal(raw, &payloads); err != nil {
		t.Fatal(err)
	}
	type seen struct{ prompt, paths, reads, response bool }
	got := map[string]*seen{}
	root := t.TempDir()
	for _, p := range payloads {
		a, global := adapters.ForHook(p.Agent)
		s := got[a.Name()]
		if s == nil {
			s = &seen{}
			got[a.Name()] = s
		}
		events, err := a.DecodeHook(adapters.NewHookCall(a.Name(), p.Agent, p.Event, global, strings.NewReader("")), []byte(strings.ReplaceAll(p.Stdin, "{{ROOT}}", strings.ReplaceAll(root, `\`, `\\`))), root)
		if err != nil {
			continue // Malformed payloads are part of the fixtures.
		}
		for _, ev := range events {
			s.prompt = s.prompt || ev.Kind == event.TurnStart && ev.Prompt != ""
			s.paths = s.paths || ev.Kind == event.ToolEdit && len(ev.Paths) > 0
			s.reads = s.reads || ev.Kind == event.FileRead
			s.response = s.response || ev.ContextType == "response" || ev.Kind == event.TurnEnd && ev.Text != ""
		}
	}
	for _, a := range adapters.All() {
		caps, s := a.Capabilities(), got[a.Name()]
		if caps.Type == adapters.GitHooks {
			continue
		}
		_, transcript := a.(adapters.TranscriptReader)
		_, sessions := a.(adapters.SessionReader)
		check := func(what string, stated adapters.Support, evidence bool) {
			if (stated != adapters.No) != evidence {
				t.Errorf("%s states %s=%s, but its payloads show %t", a.Name(), what, stated, evidence)
			}
		}
		check("prompt", caps.Prompt, s.prompt || transcript)
		check("reads", caps.Reads, s.reads || transcript)
		switch caps.Type {
		case adapters.Native:
			// Factory sends the text of its subagents, which is a part of the
			// response and has another context type.
			check("response", caps.Response, s.response || transcript || sessions || a.Name() == "factory")
			// Codex's hooks name files, but the mode verified live reads its
			// session file, which does not, so it states partial.
			if (caps.Tools == adapters.Yes) != s.paths && a.Name() != "codex" {
				t.Errorf("%s states tools=%s, but its payloads show paths=%t", a.Name(), caps.Tools, s.paths)
			}
		default:
			// Bridges and launchers report that something may have changed,
			// never which file.
			if caps.Tools != adapters.Partial {
				t.Errorf("%s states tools=%s", a.Name(), caps.Tools)
			}
		}
	}
}

// Token usage is stated exactly where an adapter reads it.
func TestStatedUsageMatchesSource(t *testing.T) {
	packages := map[string]string{"claude-code": "claudecode"}
	for _, a := range adapters.All() {
		name := a.Name()
		if a.Capabilities().Type != adapters.Native {
			continue
		}
		dir := packages[name]
		if dir == "" {
			dir = name
		}
		files, _ := filepath.Glob(filepath.Join("..", "adapters", dir, "*.go"))
		reads := false
		for _, f := range files {
			if strings.HasSuffix(f, "_test.go") {
				continue
			}
			b, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			reads = reads || strings.Contains(string(b), "TokensIn")
		}
		if stated := a.Capabilities().Usage != adapters.No; stated != reads {
			t.Errorf("%s states usage=%s, but its package reads tokens: %t", name, a.Capabilities().Usage, reads)
		}
	}
}

func TestStatusComesFromTheLatestReceipt(t *testing.T) {
	digest := strings.Repeat("a", 64)
	run := func(agent, system, status, at string) Record {
		return Record{Agent: agent, AgentVersion: "1.0.0", OS: system, Status: status, FinishedAt: at, TraceVersion: "0.0.3", TraceCommit: Releases[2].Commit, Binary: digest, Receipt: digest}
	}
	find := func(m Manifest, name string) Integration {
		for _, a := range m.Agents {
			if a.Name == name {
				return a
			}
		}
		t.Fatalf("no %s", name)
		return Integration{}
	}
	for _, tc := range []struct {
		name    string
		records []Record
		want    Status
		linux   Status
	}{
		{"no receipt", nil, NoReceipt, NoReceipt},
		{"passed", []Record{run("codex", "linux", "passed", "2026-12-20T00:00:00Z")}, Verified, Verified},
		{"failed", []Record{run("codex", "linux", "failed", "2026-12-20T00:00:00Z")}, Failed, Failed},
		{"failed after a pass", []Record{run("codex", "linux", "passed", "2026-12-20T00:00:00Z"), run("codex", "linux", "failed", "2026-12-21T00:00:00Z")}, Failed, Failed},
		{"passed after a failure", []Record{run("codex", "linux", "passed", "2026-12-21T00:00:00Z"), run("codex", "linux", "failed", "2026-12-20T00:00:00Z")}, Verified, Verified},
		{"blocked proves nothing", []Record{run("codex", "linux", "blocked", "2026-12-21T00:00:00Z")}, NoReceipt, NoReceipt},
		{"blocked keeps the last result", []Record{run("codex", "linux", "failed", "2026-12-20T00:00:00Z"), run("codex", "linux", "blocked", "2026-12-21T00:00:00Z")}, Failed, Failed},
		{"failed on another system", []Record{run("codex", "linux", "passed", "2026-12-20T00:00:00Z"), run("codex", "macos", "failed", "2026-12-20T00:00:00Z")}, Failed, Verified},
		{"another agent", []Record{run("cursor", "linux", "passed", "2026-12-20T00:00:00Z")}, NoReceipt, NoReceipt},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := build(tc.records)
			a := find(m, "codex")
			if a.Status != tc.want || a.Acceptance["linux"].Status != tc.linux {
				t.Fatalf("status %s, linux %s", a.Status, a.Acceptance["linux"].Status)
			}
			if verified := slices.ContainsFunc(m.Agents, func(a Integration) bool { return a.Status == Verified }); verified != (m.Counts.Verified > 0) || m.Counts.Verified+m.Counts.Preview != m.Counts.Agents {
				t.Fatalf("counts %+v", m.Counts)
			}
		})
	}
	release := build([]Record{run("codex", "linux", "passed", "2026-12-20T00:00:00Z")})
	if !find(release, "codex").Acceptance["linux"].ReleaseBuild {
		t.Error("a run of the published build is not marked as one")
	}
	early := run("codex", "linux", "passed", "2026-12-20T00:00:00Z")
	early.TraceCommit = strings.Repeat("b", 40)
	if find(build([]Record{early}), "codex").Acceptance["linux"].ReleaseBuild {
		t.Error("a run from before the release is marked as the published build")
	}
}

func TestInvalidRecordsAreRefused(t *testing.T) {
	good := `{"agent":"codex","agent_version":"1.0","os":"linux","status":"passed","finished_at":"2026-12-20T00:00:00Z","trace_binary_sha256":"` + strings.Repeat("a", 64) + `","receipt_sha256":"` + strings.Repeat("b", 64) + `"}`
	if _, err := parseRecords([]byte(`{"format":1,"records":[` + good + `]}`)); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string][2]string{
		"unknown agent":        {`"codex"`, `"gemini"`},
		"no agent version":     {`"1.0"`, `""`},
		"unknown system":       {`"linux"`, `"plan9"`},
		"declared, not run":    {`"passed"`, `"verified"`},
		"passed with failures": {`"os"`, `"failed_checks":["keyframe_recorded"],"os"`},
		"no time":              {`"2026-12-20T00:00:00Z"`, `"yesterday"`},
		"no receipt":           {strings.Repeat("b", 64), ``},
	} {
		if _, err := parseRecords([]byte(`{"format":1,"records":[` + strings.Replace(good, change[0], change[1], 1) + `]}`)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if _, err := parseRecords([]byte(`{"format":2,"records":[]}`)); err == nil {
		t.Error("an unknown format was accepted")
	}
}

// The published versions, and what comes next, are those of CHANGELOG.md. The
// publication tag needs the internal/ of the published source, so while a
// release is being published the changelog is one version ahead.
func TestReleasesMatchChangelog(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", "CHANGELOG.md"))
	if err != nil {
		t.Fatal(err)
	}
	var want []string
	for _, m := range regexp.MustCompile(`(?m)^## \[(\d+\.\d+\.\d+)\] - (\d{4}-\d{2}-\d{2})`).FindAllStringSubmatch(string(b), -1) {
		want = append(want, m[1]+" "+m[2])
	}
	slices.Reverse(want)
	publishing := len(want) > 0 && strings.HasPrefix(want[len(want)-1], Next+" ")
	if publishing {
		want = want[:len(want)-1]
	}
	var got []string
	for _, r := range Releases {
		got = append(got, r.Version+" "+r.Date)
	}
	if !slices.Equal(got, want) {
		t.Errorf("Releases = %v, CHANGELOG.md has %v", got, want)
	}
	next := regexp.MustCompile(`(?m)^## \[Unreleased\] - next: (\S+)`).FindStringSubmatch(string(b))
	if !publishing && (next == nil || next[1] != Next) {
		t.Errorf("Next = %s, CHANGELOG.md has %v", Next, next)
	}
	if Released(Next) {
		t.Errorf("%s is both released and next", Next)
	}
}

func TestCountsAndNames(t *testing.T) {
	m := built(t)
	if m.Counts.Agents != len(m.Agents) || m.Counts.Native+m.Counts.Bridges+m.Counts.Launchers != m.Counts.Agents || len(adapters.All()) != m.Counts.Agents+1 {
		t.Fatalf("counts %+v, %d agents, %d adapters", m.Counts, len(m.Agents), len(adapters.All()))
	}
	for _, a := range m.Agents {
		if a.Name == "git" || a.Name == "gemini" {
			t.Errorf("%s is counted as an agent", a.Name)
		}
		if !a.Setup.Repository && !a.Setup.EveryRepository && !a.Setup.Run {
			t.Errorf("%s cannot be enabled", a.Name)
		}
		if a.Status == Verified && a.Acceptance["linux"].Receipt == "" && a.Acceptance["macos"].Receipt == "" && a.Acceptance["windows"].Receipt == "" {
			t.Errorf("%s is verified without a receipt", a.Name)
		}
	}
}
