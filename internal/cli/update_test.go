package cli

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/UseTrace-SI/trace-cli/internal/release"
	"github.com/UseTrace-SI/trace-cli/internal/testpath"
	"github.com/spf13/cobra"
)

// stackServer serves body as stack.json and counts requests.
type stackServer struct {
	*httptest.Server
	hits atomic.Int32
	body atomic.Value
}

func newStackServer(t *testing.T, body string) *stackServer {
	t.Helper()
	s := &stackServer{}
	s.body.Store(body)
	s.Server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/stack.json" {
			http.NotFound(w, r)
			return
		}
		s.hits.Add(1)
		_, _ = w.Write([]byte(s.body.Load().(string)))
	}))
	t.Cleanup(s.Close)
	savedURL, savedClient := stackManifestURL, newUpdateClient
	stackManifestURL = s.URL + "/stack.json"
	newUpdateClient = func() *http.Client {
		c := s.Client()
		c.CheckRedirect = httpsOnlyRedirect
		return c
	}
	t.Cleanup(func() { stackManifestURL, newUpdateClient = savedURL, savedClient })
	return s
}

// isolateUpdateState keeps update state out of the user's home and runs from
// a directory that is not a repository.
func isolateUpdateState(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("TRACE_HOME", home)
	t.Setenv("TRACE_NO_UPDATE_CHECK", "")
	t.Chdir(t.TempDir())
	return home
}

func withBinaryEpoch(t *testing.T, epoch string) {
	t.Helper()
	saved := release.Epoch
	release.Epoch = epoch
	t.Cleanup(func() { release.Epoch = saved })
}

func runVersionCommands(t *testing.T, current string, args ...string) (string, error) {
	t.Helper()
	var jsonOutput bool
	root := &cobra.Command{Use: "trace", SilenceUsage: true, SilenceErrors: true}
	root.PersistentFlags().BoolVar(&jsonOutput, "json", false, "")
	root.AddCommand(updateCommand(&jsonOutput, current), upgradeCommand(&jsonOutput, current))
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&out)
	root.SetIn(strings.NewReader(""))
	root.SetArgs(args)
	err := root.Execute()
	return out.String(), err
}

func decodeStatus(t *testing.T, out string) updateStatus {
	t.Helper()
	var st updateStatus
	if err := json.Unmarshal([]byte(out), &st); err != nil {
		t.Fatalf("decoding %q: %v", out, err)
	}
	return st
}

func TestUpdateCheckReleaseEpochUpgradePaths(t *testing.T) {
	for _, tc := range []struct {
		name, current, epoch, stack string
		want                        bool
	}{
		{"1.1.0-solo.4 sees 0.0.1", "1.1.0-solo.4", "0", `{"version":"0.0.1","release_epoch":1}`, true},
		{"v1.0.0 sees 0.0.1", "v1.0.0", "0", `{"version":"0.0.1","release_epoch":1}`, true},
		{"equal", "0.0.1", "1", `{"version":"0.0.1","release_epoch":1}`, false},
		{"0.0.1 ignores epoch-less 1.1.0-solo.4", "0.0.1", "1", `{"version":"1.1.0-solo.4"}`, false},
		{"same epoch newer", "0.0.1", "1", `{"version":"0.0.2","release_epoch":1}`, true},
		{"development build", "dev", "1", `{"version":"0.0.2","release_epoch":1}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			isolateUpdateState(t)
			withBinaryEpoch(t, tc.epoch)
			newStackServer(t, tc.stack)
			out, err := runVersionCommands(t, tc.current, "update-check", "--json")
			if err != nil {
				t.Fatal(err)
			}
			if st := decodeStatus(t, out); st.UpdateAvailable != tc.want {
				t.Fatalf("update_available = %v, want %v: %s", st.UpdateAvailable, tc.want, out)
			}
		})
	}
}

func TestUpdateCheckMalformedManifest(t *testing.T) {
	for _, body := range []string{`{"version":"latest"}`, `{"version":"0.0.2","release_epoch":"1"}`, `not json`} {
		isolateUpdateState(t)
		newStackServer(t, body)
		if _, err := runVersionCommands(t, "0.0.1", "update-check"); err == nil {
			t.Fatalf("malformed manifest %s accepted", body)
		}
	}
}

func TestUpdateCheckWorksOutsideRepoAndCachesForADay(t *testing.T) {
	home := isolateUpdateState(t)
	withBinaryEpoch(t, "1")
	s := newStackServer(t, `{"version":"0.0.2","release_epoch":1}`)
	out, err := runVersionCommands(t, "0.0.1", "update-check")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(out, "Current: 0.0.1\nLatest: 0.0.2\n") || !strings.Contains(out, "trace upgrade") {
		t.Fatalf("output = %q", out)
	}
	info, err := os.Stat(filepath.Join(home, "update-check.json"))
	if err != nil || info.Mode().Perm() != testpath.Perm(0600) {
		t.Fatalf("state file: %v %v", info, err)
	}
	s.body.Store(`{"version":"0.0.3","release_epoch":1}`)
	out, _ = runVersionCommands(t, "0.0.1", "update-check")
	if s.hits.Load() != 1 || !strings.Contains(out, "Latest: 0.0.2") {
		t.Fatalf("cache not used: hits=%d out=%q", s.hits.Load(), out)
	}
	// Age the cache past 24 hours.
	state, path, _ := loadUpdateState()
	state.FetchedAt = time.Now().Add(-25 * time.Hour).UnixMilli()
	if err := saveUpdateState(path, state); err != nil {
		t.Fatal(err)
	}
	out, _ = runVersionCommands(t, "0.0.1", "update-check")
	if s.hits.Load() != 2 || !strings.Contains(out, "Latest: 0.0.3") {
		t.Fatalf("stale cache not refreshed: hits=%d out=%q", s.hits.Load(), out)
	}
}

func TestUpdateCheckOptOut(t *testing.T) {
	isolateUpdateState(t)
	s := newStackServer(t, `{"version":"0.0.2","release_epoch":1}`)
	t.Setenv("TRACE_NO_UPDATE_CHECK", "1")
	if _, err := runVersionCommands(t, "0.0.1", "update-check"); err == nil || s.hits.Load() != 0 {
		t.Fatalf("opt-out ignored: err=%v hits=%d", err, s.hits.Load())
	}
	if _, err := runVersionCommands(t, "0.0.1", "upgrade", "--dry-run"); err == nil || s.hits.Load() != 0 {
		t.Fatalf("upgrade ignored the opt-out: err=%v hits=%d", err, s.hits.Load())
	}
}

const advisoryStack = `{"version":"0.0.3","release_epoch":1,"yanked":["0.0.1"],"advisories":[
 {"id":"TRACE-2026-001","severity":"high","summary":"Credential leak in Brain URLs","url":"https://usetrace.si/security","affected":[">=0.0.1 <0.0.3"]},
 {"id":"TRACE-2026-002","severity":"low","summary":"Old line only","affected":["<=0:1.1.0-solo.4"]}]}`

func TestUpdateCheckYankedAndAdvisory(t *testing.T) {
	isolateUpdateState(t)
	withBinaryEpoch(t, "1")
	newStackServer(t, advisoryStack)
	out, err := runVersionCommands(t, "0.0.1", "update-check", "--json")
	if err != nil {
		t.Fatal(err)
	}
	st := decodeStatus(t, out)
	if !st.Yanked || len(st.Advisories) != 1 || st.Advisories[0].ID != "TRACE-2026-001" || !st.UpdateAvailable {
		t.Fatalf("status = %+v", st)
	}
	out, _ = runVersionCommands(t, "0.0.1", "update-check")
	for _, want := range []string{"Warning: Trace 0.0.1 has been yanked", "Warning: Trace 0.0.1 is affected by TRACE-2026-001 (high): Credential leak in Brain URLs https://usetrace.si/security"} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in %q", want, out)
		}
	}
	out, _ = runVersionCommands(t, "0.0.2", "update-check", "--json")
	if st := decodeStatus(t, out); st.Yanked || len(st.Advisories) != 1 {
		t.Fatalf("0.0.2 status = %+v", st)
	}
	out, _ = runVersionCommands(t, "0.0.3", "update-check", "--json")
	if st := decodeStatus(t, out); st.Yanked || len(st.Advisories) != 0 || st.UpdateAvailable {
		t.Fatalf("0.0.3 status = %+v", st)
	}
}

func TestUpdateCheckNeverRecommendsYankedLatest(t *testing.T) {
	isolateUpdateState(t)
	withBinaryEpoch(t, "1")
	newStackServer(t, `{"version":"0.0.2","release_epoch":1,"yanked":["0.0.2"]}`)
	out, err := runVersionCommands(t, "0.0.1", "update-check", "--json")
	if err != nil {
		t.Fatal(err)
	}
	if st := decodeStatus(t, out); st.UpdateAvailable || !st.LatestYanked {
		t.Fatalf("status = %+v", st)
	}
}

func TestUpdateNoticeAllowed(t *testing.T) {
	root := &cobra.Command{Use: "trace"}
	leaf := func(use string, hidden bool) *cobra.Command {
		c := &cobra.Command{Use: use, Hidden: hidden, Run: func(*cobra.Command, []string) {}}
		root.AddCommand(c)
		return c
	}
	log, mcp, hook, upgrade := leaf("log", false), leaf("mcp", false), leaf("hook", true), leaf("upgrade", false)
	brief, resume, rewind := leaf("brief", false), leaf("resume", false), leaf("rewind", false)
	resume.Flags().Bool("preview", true, "")
	rewind.Flags().Bool("dry-run", true, "")
	plugin := &cobra.Command{Use: "brain", Short: "plugin: brain", DisableFlagParsing: true}
	root.AddCommand(plugin)
	daemon := leaf("daemon", true)
	start := &cobra.Command{Use: "start"}
	daemon.AddCommand(start)
	config := leaf("config", false)
	set := &cobra.Command{Use: "set"}
	config.AddCommand(set)
	env := func(vars map[string]string) func(string) string { return func(k string) string { return vars[k] } }
	none := env(nil)
	for _, tc := range []struct {
		name     string
		cmd      *cobra.Command
		json     bool
		getenv   func(string) string
		terminal bool
		want     bool
	}{
		{"interactive top-level", log, false, none, true, true},
		{"json output", log, true, none, true, false},
		{"not a terminal", log, false, none, false, false},
		{"opt-out", log, false, env(map[string]string{"TRACE_NO_UPDATE_CHECK": "1"}), true, false},
		{"opt-out true", log, false, env(map[string]string{"TRACE_NO_UPDATE_CHECK": "true"}), true, false},
		{"DO_NOT_TRACK", log, false, env(map[string]string{"DO_NOT_TRACK": "1"}), true, false},
		{"TRACE_OFFLINE", log, false, env(map[string]string{"TRACE_OFFLINE": "1"}), true, false},
		{"CI", log, false, env(map[string]string{"CI": "true"}), true, false},
		{"GITHUB_ACTIONS", log, false, env(map[string]string{"GITHUB_ACTIONS": "true"}), true, false},
		{"CI=false is not CI", log, false, env(map[string]string{"CI": "false"}), true, true},
		{"MCP", mcp, false, none, true, false},
		{"brief", brief, false, none, true, false},
		{"implicit revert preview", leaf("revert", false), false, none, true, false},
		{"handoff preview", resume, false, none, true, false},
		{"dry run", rewind, false, none, true, false},
		{"hook", hook, false, none, true, false},
		{"upgrade", upgrade, false, none, true, false},
		{"plugin", plugin, false, none, true, false},
		{"nested daemon command", start, false, none, true, false},
		{"nested command", set, false, none, true, false},
		{"root TUI", root, false, none, true, false},
		{"nil", nil, false, none, true, false},
	} {
		if got := updateNoticeAllowed(tc.cmd, tc.json, tc.getenv, tc.terminal); got != tc.want {
			t.Errorf("%s: allowed = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestUpdateNoticeOncePerDay(t *testing.T) {
	isolateUpdateState(t)
	withBinaryEpoch(t, "1")
	s := newStackServer(t, `{"version":"0.0.2","release_epoch":1}`)
	now := time.Now()
	var out bytes.Buffer
	writeUpdateNotice("0.0.1", &out, now)
	if out.String() != "trace: 0.0.2 is available (current 0.0.1); run `trace upgrade`.\n" {
		t.Fatalf("notice = %q", out.String())
	}
	out.Reset()
	writeUpdateNotice("0.0.1", &out, now.Add(time.Hour))
	if out.Len() != 0 || s.hits.Load() != 1 {
		t.Fatalf("notice repeated within a day: %q hits=%d", out.String(), s.hits.Load())
	}
	writeUpdateNotice("0.0.1", &out, now.Add(25*time.Hour))
	if out.Len() == 0 || s.hits.Load() != 2 {
		t.Fatalf("notice not shown the next day: %q hits=%d", out.String(), s.hits.Load())
	}
	out.Reset()
	writeUpdateNotice("dev", &out, now.Add(72*time.Hour))
	if out.Len() != 0 {
		t.Fatalf("development build notified: %q", out.String())
	}
}

func TestUpdateNoticeSecurityWarningUsesFreshCache(t *testing.T) {
	isolateUpdateState(t)
	withBinaryEpoch(t, "1")
	s := newStackServer(t, advisoryStack)
	if _, err := runVersionCommands(t, "0.0.2", "update-check"); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	writeUpdateNotice("0.0.2", &out, time.Now())
	if s.hits.Load() != 1 || out.String() != "trace: warning: Trace 0.0.2 is affected by TRACE-2026-001 (high); run `trace update-check` for details.\n" {
		t.Fatalf("notice = %q hits=%d", out.String(), s.hits.Load())
	}
	out.Reset()
	writeUpdateNotice("0.0.1", &out, time.Now().Add(25*time.Hour))
	if !strings.Contains(out.String(), "Trace 0.0.1 has been yanked") {
		t.Fatalf("yanked notice = %q", out.String())
	}
}

func TestUpdateNoticeOfflineIsNotRetriedEveryCommand(t *testing.T) {
	isolateUpdateState(t)
	withBinaryEpoch(t, "1")
	var hits atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		http.Error(w, "unavailable", http.StatusServiceUnavailable)
	}))
	defer server.Close()
	savedURL, savedClient := stackManifestURL, newUpdateClient
	defer func() { stackManifestURL, newUpdateClient = savedURL, savedClient }()
	stackManifestURL, newUpdateClient = server.URL+"/stack.json", server.Client
	now := time.Now()
	var out bytes.Buffer
	writeUpdateNotice("0.0.1", &out, now)
	writeUpdateNotice("0.0.1", &out, now.Add(time.Minute))
	if hits.Load() != 1 || out.Len() != 0 {
		t.Fatalf("hits = %d, out = %q", hits.Load(), out.String())
	}
	writeUpdateNotice("0.0.1", &out, now.Add(25*time.Hour))
	if hits.Load() != 2 {
		t.Fatalf("not retried after a day: hits = %d", hits.Load())
	}
}

func TestUpdateStateIgnoresOldOrCorruptCache(t *testing.T) {
	home := isolateUpdateState(t)
	withBinaryEpoch(t, "1")
	s := newStackServer(t, `{"version":"0.0.2","release_epoch":1}`)
	// The previous per-repository format had no schema or manifest.
	if err := os.WriteFile(filepath.Join(home, "update-check.json"), []byte(`{"checked_at":`+jsonNumber(time.Now().UnixMilli())+`,"latest":"9.9.9"}`), 0600); err != nil {
		t.Fatal(err)
	}
	out, err := runVersionCommands(t, "0.0.1", "update-check")
	if err != nil || s.hits.Load() != 1 || !strings.Contains(out, "Latest: 0.0.2") {
		t.Fatalf("old cache trusted: %v hits=%d %q", err, s.hits.Load(), out)
	}
}

func jsonNumber(n int64) string {
	b, _ := json.Marshal(n)
	return string(b)
}

func TestHTTPSOnlyRedirect(t *testing.T) {
	req, _ := http.NewRequest(http.MethodGet, "http://usetrace.si/stack.json", nil)
	if httpsOnlyRedirect(req, nil) == nil {
		t.Fatal("HTTP redirect allowed")
	}
	req, _ = http.NewRequest(http.MethodGet, "https://usetrace.si/stack.json", nil)
	if err := httpsOnlyRedirect(req, nil); err != nil {
		t.Fatal(err)
	}
}
