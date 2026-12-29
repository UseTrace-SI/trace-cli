package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/UseTrace-SI/trace-cli/internal/platform"
	"github.com/UseTrace-SI/trace-cli/internal/release"
	"github.com/UseTrace-SI/trace-cli/internal/userstate"
	"github.com/spf13/cobra"
)

// stackManifestURL is the hosted coordinated release manifest. Tests point it
// at a local server.
var stackManifestURL = "https://usetrace.si/stack.json"

// newUpdateClient returns the HTTP client for update checks and upgrades.
// Redirects must stay on HTTPS.
var newUpdateClient = func() *http.Client {
	return &http.Client{CheckRedirect: httpsOnlyRedirect}
}

func httpsOnlyRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= 5 {
		return errors.New("too many redirects")
	}
	if req.URL.Scheme != "https" {
		return fmt.Errorf("refusing non-HTTPS redirect to %s", req.URL.Redacted())
	}
	return nil
}

const (
	updateCheckInterval = 24 * time.Hour
	updateStateSchema   = 2
	updateStateName     = "update-check.json"
	// The automatic notice must not hold up a command for long.
	noticeCheckTimeout = 2 * time.Second
	explicitTimeout    = 5 * time.Second
)

// updateState lives in $TRACE_HOME (default ~/.trace), so update checks work
// outside a repository. CheckedAt records the last attempt, FetchedAt the
// last success; Manifest holds the validated manifest with explicit epochs.
type updateState struct {
	Schema     int             `json:"schema"`
	CheckedAt  int64           `json:"checked_at"`
	FetchedAt  int64           `json:"fetched_at"`
	NotifiedAt int64           `json:"notified_at,omitempty"`
	Manifest   json.RawMessage `json:"manifest,omitempty"`
}

func updateStatePath() (string, error) { return userstate.Path(updateStateName) }

func loadUpdateState() (updateState, string, error) {
	path, err := updateStatePath()
	if err != nil {
		return updateState{}, "", err
	}
	var state updateState
	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return state, path, nil
		}
		return state, path, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, 2*release.MaxManifestBytes))
	if err != nil {
		return state, path, err
	}
	if json.Unmarshal(b, &state) != nil || state.Schema != updateStateSchema {
		// Unreadable or older caches are refetched.
		return updateState{}, path, nil
	}
	return state, path, nil
}

func saveUpdateState(path string, state updateState) error {
	state.Schema = updateStateSchema
	b, err := json.Marshal(state)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".update-check-*.json")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(0600); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return platform.ReplaceFile(tmp.Name(), path)
}

// cachedManifest returns the cached manifest, if any.
func (s updateState) cachedManifest() (release.Manifest, bool) {
	if len(s.Manifest) == 0 {
		return release.Manifest{}, false
	}
	m, err := release.ParseManifest(s.Manifest)
	return m, err == nil
}

func fetchStackManifest(ctx context.Context) (release.Manifest, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, stackManifestURL, nil)
	if err != nil {
		return release.Manifest{}, err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := newUpdateClient().Do(req)
	if err != nil {
		return release.Manifest{}, fmt.Errorf("checking releases: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return release.Manifest{}, fmt.Errorf("release check returned %s", resp.Status)
	}
	return release.ReadManifest(resp.Body)
}

// refreshManifest returns the manifest from the cache when it was fetched in
// the last 24 hours, and otherwise fetches it and updates the cache.
func refreshManifest(ctx context.Context, state *updateState, path string, now time.Time, force bool) (release.Manifest, error) {
	if m, ok := state.cachedManifest(); ok && !force && now.Sub(time.UnixMilli(state.FetchedAt)) < updateCheckInterval {
		return m, nil
	}
	state.CheckedAt = now.UnixMilli()
	m, err := fetchStackManifest(ctx)
	if err != nil {
		// Record the attempt so an offline machine is not retried on every
		// command; keep the previous manifest.
		_ = saveUpdateState(path, *state)
		return release.Manifest{}, err
	}
	encoded, err := m.Encode()
	if err != nil {
		return release.Manifest{}, err
	}
	state.FetchedAt = now.UnixMilli()
	state.Manifest = encoded
	if err := saveUpdateState(path, *state); err != nil {
		return release.Manifest{}, err
	}
	return m, nil
}

type updateStatus struct {
	Current         string             `json:"current"`
	CurrentEpoch    int                `json:"current_epoch"`
	Latest          string             `json:"latest"`
	LatestEpoch     int                `json:"latest_epoch"`
	UpdateAvailable bool               `json:"update_available"`
	Yanked          bool               `json:"yanked"`
	Advisories      []release.Advisory `json:"advisories"`
	LatestYanked    bool               `json:"latest_yanked,omitempty"`
	IgnoredEntries  int                `json:"ignored_entries,omitempty"`
}

func currentRelease(current string) (release.Version, bool) {
	return release.ParseSemver(current, release.BinaryEpoch())
}

func computeUpdateStatus(current string, m release.Manifest) updateStatus {
	st := updateStatus{
		Current:        current,
		CurrentEpoch:   release.BinaryEpoch(),
		Latest:         m.Latest.String(),
		LatestEpoch:    m.Latest.Epoch,
		Advisories:     []release.Advisory{},
		LatestYanked:   m.IsYanked(m.Latest),
		IgnoredEntries: m.Ignored,
	}
	v, ok := currentRelease(current)
	if !ok {
		// Development builds have no comparable version.
		return st
	}
	st.UpdateAvailable = release.Newer(m.Latest, v) && !st.LatestYanked
	st.Yanked = m.IsYanked(v)
	if found := m.AdvisoriesFor(v); len(found) > 0 {
		st.Advisories = found
	}
	return st
}

// securityLines describes yanked or affected installs, one line each.
func (st updateStatus) securityLines() []string {
	var lines []string
	if st.Yanked {
		lines = append(lines, fmt.Sprintf("Trace %s has been yanked; upgrade with `trace upgrade`.", st.Current))
	}
	for _, a := range st.Advisories {
		line := fmt.Sprintf("Trace %s is affected by %s (%s): %s", st.Current, a.ID, a.Severity, a.Summary)
		if a.URL != "" {
			line += " " + a.URL
		}
		lines = append(lines, line)
	}
	return lines
}

func updateCommand(jsonOutput *bool, current string) *cobra.Command {
	return &cobra.Command{
		Use:   "update-check",
		Short: "Check the hosted stack manifest for a newer release, at most once per day",
		Args:  cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			if updateChecksDisabled(os.Getenv) {
				return fmt.Errorf("update checks are disabled")
			}
			state, path, err := loadUpdateState()
			if err != nil {
				return err
			}
			ctx, cancel := context.WithTimeout(c.Context(), explicitTimeout)
			defer cancel()
			m, err := refreshManifest(ctx, &state, path, time.Now(), false)
			if err != nil {
				return err
			}
			st := computeUpdateStatus(current, m)
			if *jsonOutput {
				return json.NewEncoder(c.OutOrStdout()).Encode(st)
			}
			out := c.OutOrStdout()
			fmt.Fprintf(out, "Current: %s\nLatest: %s\n", current, st.Latest)
			if st.UpdateAvailable {
				fmt.Fprintln(out, "Update available: run `trace upgrade`.")
			}
			if st.LatestYanked {
				fmt.Fprintf(out, "The hosted release %s is marked as yanked; do not install it.\n", st.Latest)
			}
			for _, line := range st.securityLines() {
				fmt.Fprintln(out, "Warning: "+line)
			}
			return nil
		},
	}
}

func envTruthy(v string) bool {
	s := strings.ToLower(strings.TrimSpace(v))
	return s == "1" || s == "true" || s == "yes"
}

func updateChecksDisabled(getenv func(string) string) bool {
	return envTruthy(getenv("TRACE_NO_UPDATE_CHECK")) ||
		envTruthy(getenv("DO_NOT_TRACK")) ||
		envTruthy(getenv("TRACE_OFFLINE"))
}

func inCI(getenv func(string) string) bool {
	for _, key := range []string{"CI", "GITHUB_ACTIONS", "GITLAB_CI", "BUILDKITE", "JENKINS_URL", "CIRCLECI", "TF_BUILD"} {
		v := strings.ToLower(strings.TrimSpace(getenv(key)))
		if v != "" && v != "0" && v != "false" {
			return true
		}
	}
	return false
}

// noticeSkippedCommands never print the automatic notice: they serve
// protocols, wrap other programs, draw full-screen interfaces, or already
// report versions.
var noticeSkippedCommands = map[string]bool{
	"acp": true, "brief": true, "completion": true, "daemon": true, "dashboard": true, "help": true,
	"hook": true, "mcp": true, "revert": true, "run": true, "tui": true, "update-check": true,
	"upgrade": true, "version": true,
}

// updateNoticeAllowed limits the automatic notice to interactive top-level
// commands: never in hooks, MCP, plugins, --json output, CI, non-terminal
// output, or when TRACE_NO_UPDATE_CHECK=1.
func updateNoticeAllowed(cmd *cobra.Command, jsonOutput bool, getenv func(string) string, terminal bool) bool {
	if cmd == nil || jsonOutput || !terminal || updateChecksDisabled(getenv) || inCI(getenv) {
		return false
	}
	for _, flag := range []string{"preview", "dry-run"} {
		if enabled, _ := cmd.Flags().GetBool(flag); enabled {
			return false
		}
	}
	if !cmd.HasParent() || cmd.Parent() != cmd.Root() || cmd.Hidden || cmd.DisableFlagParsing {
		return false
	}
	return !noticeSkippedCommands[cmd.Name()] && !strings.HasPrefix(cmd.Name(), "__")
}

// updateNoticeText returns at most one line. Security warnings take
// precedence over update availability.
func updateNoticeText(st updateStatus) string {
	switch {
	case st.Yanked:
		return fmt.Sprintf("trace: warning: Trace %s has been yanked; run `trace upgrade`.", st.Current)
	case len(st.Advisories) == 1:
		a := st.Advisories[0]
		return fmt.Sprintf("trace: warning: Trace %s is affected by %s (%s); run `trace update-check` for details.", st.Current, a.ID, a.Severity)
	case len(st.Advisories) > 1:
		return fmt.Sprintf("trace: warning: Trace %s is affected by %d advisories; run `trace update-check` for details.", st.Current, len(st.Advisories))
	case st.UpdateAvailable:
		return fmt.Sprintf("trace: %s is available (current %s); run `trace upgrade`.", st.Latest, st.Current)
	}
	return ""
}

// printUpdateNotice prints the optional one-line notice at most once per day.
// It refreshes a stale cache with a short timeout and records failures so an
// offline machine is not retried on every command.
func printUpdateNotice(cmd *cobra.Command, jsonOutput bool, current string, stderr io.Writer, now time.Time) {
	terminal := isCharDevice(os.Stdin) && isCharDevice(os.Stdout) && isCharDevice(os.Stderr)
	if !updateNoticeAllowed(cmd, jsonOutput, os.Getenv, terminal) {
		return
	}
	writeUpdateNotice(current, stderr, now)
}

func writeUpdateNotice(current string, stderr io.Writer, now time.Time) {
	if _, ok := currentRelease(current); !ok {
		return
	}
	state, path, err := loadUpdateState()
	if err != nil || now.Sub(time.UnixMilli(state.NotifiedAt)) < updateCheckInterval {
		return
	}
	m, cached := state.cachedManifest()
	stale := !cached || now.Sub(time.UnixMilli(state.FetchedAt)) >= updateCheckInterval
	recentAttempt := now.Sub(time.UnixMilli(state.CheckedAt)) < updateCheckInterval
	if stale && !recentAttempt {
		ctx, cancel := context.WithTimeout(context.Background(), noticeCheckTimeout)
		fresh, err := refreshManifest(ctx, &state, path, now, true)
		cancel()
		if err == nil {
			m, cached = fresh, true
		}
	}
	if !cached {
		return
	}
	text := updateNoticeText(computeUpdateStatus(current, m))
	if text == "" {
		return
	}
	state.NotifiedAt = now.UnixMilli()
	if saveUpdateState(path, state) != nil {
		return // never repeat a notice that cannot be throttled
	}
	fmt.Fprintln(stderr, text)
}
