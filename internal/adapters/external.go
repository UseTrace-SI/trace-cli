package adapters

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/UseTrace-SI/trace-cli/internal/event"
	"github.com/UseTrace-SI/trace-cli/internal/plugins"
	"github.com/UseTrace-SI/trace-cli/internal/repo"
	"github.com/UseTrace-SI/trace-cli/internal/userstate"
)

const (
	ExternalProtocolVersion = 1
	ExternalBinaryPrefix    = "trace-agent-"
	maxExternalOutputBytes  = 1 << 20
	defaultExternalTimeout  = 3 * time.Second
	// externalWaitDelay bounds how long Run waits for the output pipes
	// after the deadline kills the binary, in case a child process it
	// started still holds them open.
	externalWaitDelay = 500 * time.Millisecond
)

var _ Adapter = (*ExternalAdapter)(nil)

var externalNamePattern = regexp.MustCompile(`^[a-z][a-z0-9-]{0,47}$`)

// ExternalCapabilities declares what an external agent binary supports.
type ExternalCapabilities struct {
	Hooks      bool `json:"hooks"`
	Transcript bool `json:"transcript"`
	Launch     bool `json:"launch"`
}

// ExternalInfo is the protocol-1 response of `trace-agent-<name> info`.
type ExternalInfo struct {
	Protocol      int                  `json:"protocol"`
	Name          string               `json:"name"`
	DisplayName   string               `json:"display_name,omitempty"`
	Capabilities  ExternalCapabilities `json:"capabilities"`
	LaunchCommand []string             `json:"launch_command,omitempty"`
}

// ExternalHookInstallResult is returned by `install-hooks` and `uninstall-hooks`.
type ExternalHookInstallResult struct {
	Installed bool     `json:"installed"`
	Files     []string `json:"files,omitempty"`
	Message   string   `json:"message,omitempty"`
}

// ExternalParseResult is returned by `parse-hook`.
type ExternalParseResult struct {
	Events []event.Event `json:"events"`
	Ignore bool          `json:"ignore,omitempty"`
}

// ExternalAgent describes one discovered external agent binary.
type ExternalAgent struct {
	Name        string `json:"name"`
	Binary      string `json:"binary"`
	TrustSource string `json:"trust_source"` // "signed-plugin" or "path"
	PluginName  string `json:"plugin_name,omitempty"`
}

// ExternalAdapter wraps an ExternalAgent and speaks the JSON external agent
// protocol over stdin/stdout with bounded execution timeouts.
type ExternalAdapter struct {
	Hooks
	Agent   ExternalAgent
	Timeout time.Duration
	info    *ExternalInfo
}

// NewExternalAdapter constructs an ExternalAdapter with default bounds.
func NewExternalAdapter(agent ExternalAgent) *ExternalAdapter {
	return &ExternalAdapter{
		Agent:   agent,
		Timeout: defaultExternalTimeout,
	}
}

func (a *ExternalAdapter) Name() string { return a.Agent.Name }

func (a *ExternalAdapter) Capabilities() Capabilities {
	display := a.Agent.Name
	if a.info != nil && a.info.DisplayName != "" {
		display = a.info.DisplayName
	}
	return Capabilities{DisplayName: display, Verification: Preview}
}

func (a *ExternalAdapter) timeout() time.Duration {
	if a.Timeout <= 0 {
		return defaultExternalTimeout
	}
	return a.Timeout
}

func (a *ExternalAdapter) runJSON(ctx context.Context, stdin []byte, args []string, result any) error {
	if ctx == nil {
		ctx = context.Background()
	}
	runCtx, cancel := context.WithTimeout(ctx, a.timeout())
	defer cancel()
	cmd := exec.CommandContext(runCtx, a.Agent.Binary, args...)
	cmd.WaitDelay = externalWaitDelay
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	var stdout, stderr bytes.Buffer
	out := &limitedWriter{buf: &stdout, limit: maxExternalOutputBytes}
	cmd.Stdout = out
	cmd.Stderr = &limitedWriter{buf: &stderr, limit: 16 << 10}
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg != "" {
			return fmt.Errorf("external agent %s (%s): %s: %w", a.Agent.Name, strings.Join(args, " "), msg, err)
		}
		return fmt.Errorf("external agent %s (%s): %w", a.Agent.Name, strings.Join(args, " "), err)
	}
	if out.truncated {
		return fmt.Errorf("external agent %s (%s): output exceeds %d bytes", a.Agent.Name, strings.Join(args, " "), maxExternalOutputBytes)
	}
	if err := json.Unmarshal(stdout.Bytes(), result); err != nil {
		return fmt.Errorf("decoding external agent %s JSON: %w", a.Agent.Name, err)
	}
	return nil
}

// limitedWriter keeps at most limit bytes and reports whether more arrived.
// It never returns an error, so a chatty binary is not killed by EPIPE.
type limitedWriter struct {
	buf       *bytes.Buffer
	limit     int
	truncated bool
}

func (w *limitedWriter) Write(p []byte) (int, error) {
	rem := w.limit - w.buf.Len()
	if rem < len(p) {
		w.truncated = true
	}
	if rem > 0 {
		if rem > len(p) {
			rem = len(p)
		}
		_, _ = w.buf.Write(p[:rem])
	}
	return len(p), nil
}

// Info queries `info` from the external agent binary and validates protocol v1.
func (a *ExternalAdapter) Info(ctx context.Context) (ExternalInfo, error) {
	var info ExternalInfo
	if err := a.runJSON(ctx, nil, []string{"info"}, &info); err != nil {
		return info, err
	}
	if info.Protocol != ExternalProtocolVersion {
		return info, fmt.Errorf("external agent %s reported unsupported protocol %d (want %d)", a.Agent.Name, info.Protocol, ExternalProtocolVersion)
	}
	if info.Name == "" {
		info.Name = a.Agent.Name
	} else if info.Name != a.Agent.Name {
		return info, fmt.Errorf("external agent %s reported mismatched name %q", a.Agent.Name, info.Name)
	}
	a.info = &info
	return info, nil
}

// InstallHooks invokes `install-hooks --repo <root>` on the external agent.
func (a *ExternalAdapter) InstallHooks(ctx context.Context, root string) (ExternalHookInstallResult, error) {
	var res ExternalHookInstallResult
	if err := a.runJSON(ctx, nil, []string{"install-hooks", "--repo", root}, &res); err != nil {
		return res, err
	}
	return res, nil
}

// UninstallHooks invokes `uninstall-hooks --repo <root>` on the external agent.
func (a *ExternalAdapter) UninstallHooks(ctx context.Context, root string) (ExternalHookInstallResult, error) {
	var res ExternalHookInstallResult
	if err := a.runJSON(ctx, nil, []string{"uninstall-hooks", "--repo", root}, &res); err != nil {
		return res, err
	}
	return res, nil
}

// DecodeHook invokes `parse-hook --event <event> --repo <root>` with body on
// stdin and sanitizes every returned event.
func (a *ExternalAdapter) DecodeHook(c *HookCall, body []byte, root string) ([]event.Event, error) {
	var res ExternalParseResult
	args := []string{"parse-hook", "--event", c.Event, "--repo", root}
	if err := a.runJSON(context.Background(), body, args, &res); err != nil {
		return nil, err
	}
	if res.Ignore {
		return nil, nil
	}
	now := time.Now().UnixMilli()
	out := make([]event.Event, 0, len(res.Events))
	for _, ev := range res.Events {
		if ev.Kind == "" {
			ev.Kind = event.Kind(c.Event)
		}
		// An external binary is less trusted than a built-in adapter: it
		// may only report agent lifecycle events, always under its own
		// name and for the worktree the hook resolved. Git events come
		// from Trace's own Git hooks, never from an agent.
		if !externalEventKinds[ev.Kind] {
			continue
		}
		ev.Agent = a.Agent.Name
		ev.Worktree = root
		ev.Paths = repoPaths(root, ev.Paths)
		if ev.At == 0 {
			ev.At = now
		}
		out = append(out, ev.Sanitized())
	}
	return out, nil
}

// externalEventKinds are the event kinds an external agent may emit.
var externalEventKinds = map[event.Kind]bool{
	event.SessionStart: true,
	event.TurnStart:    true,
	event.ToolEdit:     true,
	event.FileRead:     true,
	event.TurnContext:  true,
	event.TurnEnd:      true,
	event.SessionEnd:   true,
}

// repoPaths keeps the paths that resolve inside root, as root-relative
// paths. The engine applies the same check; doing it here as well keeps
// paths outside the repository out of the spool and the daemon socket.
func repoPaths(root string, paths []string) []string {
	if len(paths) == 0 {
		return paths
	}
	kept := make([]string, 0, len(paths))
	for _, p := range paths {
		if p == "" {
			continue
		}
		rel, err := repo.RelativePath(root, p)
		if err != nil {
			continue
		}
		kept = append(kept, rel)
	}
	return kept
}

// LaunchCommand returns the command and arguments to start the external agent
// if its info declared launch capability.
func (a *ExternalAdapter) LaunchCommand(contextText string) (string, []string, error) {
	info := a.info
	if info == nil {
		fetched, err := a.Info(context.Background())
		if err != nil {
			return "", nil, err
		}
		info = &fetched
	}
	if !info.Capabilities.Launch || len(info.LaunchCommand) == 0 {
		return "", nil, fmt.Errorf("external agent %s does not declare launch capability", a.Agent.Name)
	}
	binary := info.LaunchCommand[0]
	var args []string
	replaced := false
	for _, raw := range info.LaunchCommand[1:] {
		if strings.Contains(raw, "{{context}}") {
			replaced = true
			if contextText != "" {
				args = append(args, strings.ReplaceAll(raw, "{{context}}", contextText))
			}
			continue
		}
		args = append(args, raw)
	}
	if !replaced && contextText != "" {
		args = append(args, contextText)
	}
	return binary, args, nil
}

// DiscoverExternal finds opt-in external agents from signed plugins and PATH.
// When enabled is false, discovery is disabled and returns nil immediately.
func DiscoverExternal(_ string, enabled bool) ([]ExternalAgent, error) {
	if !enabled {
		return nil, nil
	}
	pluginRoot := ""
	if p, err := userstate.Path("plugins"); err == nil {
		pluginRoot = p
	}
	return DiscoverExternalWithPlugins("", true, pluginRoot)
}

// DiscoverExternalWithPlugins finds opt-in external agents using an explicit
// signed plugin directory (for tests and custom TRACE_HOME layouts).
func DiscoverExternalWithPlugins(_ string, enabled bool, pluginRoot string) ([]ExternalAgent, error) {
	if !enabled {
		return nil, nil
	}
	seen := map[string]ExternalAgent{}
	if pluginRoot != "" {
		mgr := plugins.Manager{Root: pluginRoot}
		if items, err := mgr.List(); err == nil {
			for _, item := range items {
				if !item.Verified {
					continue
				}
				rawName := item.Receipt.Manifest.Name
				if !strings.HasPrefix(rawName, "agent-") {
					continue
				}
				agentName := strings.TrimPrefix(rawName, "agent-")
				if !ValidExternalAgentName(agentName) {
					continue
				}
				if _, collision := Lookup(agentName); collision {
					continue
				}
				exe, err := mgr.Executable(rawName)
				if err != nil {
					continue
				}
				seen[agentName] = ExternalAgent{
					Name:        agentName,
					Binary:      exe,
					TrustSource: "signed-plugin",
					PluginName:  rawName,
				}
			}
		}
	}

	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		// Relative entries such as "." resolve against the working
		// directory, which is often a repository someone else wrote. Like
		// exec.LookPath, never run a binary found that way.
		if dir == "" || !filepath.IsAbs(dir) {
			continue
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			if entry.IsDir() {
				continue
			}
			fname := entry.Name()
			if runtime.GOOS == "windows" {
				lower := strings.ToLower(fname)
				if !strings.HasPrefix(lower, ExternalBinaryPrefix) || !strings.HasSuffix(lower, ".exe") {
					continue
				}
				fname = fname[:len(fname)-len(".exe")]
			} else if !strings.HasPrefix(fname, ExternalBinaryPrefix) {
				continue
			}
			agentName := strings.TrimPrefix(fname, ExternalBinaryPrefix)
			if !ValidExternalAgentName(agentName) {
				continue
			}
			if _, collision := Lookup(agentName); collision {
				continue
			}
			if _, exists := seen[agentName]; exists {
				continue
			}
			full := filepath.Join(dir, entry.Name())
			info, err := os.Stat(full)
			if err != nil || !info.Mode().IsRegular() {
				continue
			}
			if runtime.GOOS != "windows" && info.Mode()&0111 == 0 {
				continue
			}
			seen[agentName] = ExternalAgent{
				Name:        agentName,
				Binary:      full,
				TrustSource: "path",
			}
		}
	}

	out := make([]ExternalAgent, 0, len(seen))
	for _, ag := range seen {
		out = append(out, ag)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// ValidExternalAgentName reports whether name is valid for trace-agent-<name>.
func ValidExternalAgentName(name string) bool {
	return externalNamePattern.MatchString(name)
}

// LookupExternal finds one named external agent when enabled is true.
func LookupExternal(root, name string, enabled bool) (*ExternalAdapter, bool, error) {
	if !enabled || !ValidExternalAgentName(name) {
		return nil, false, nil
	}
	list, err := DiscoverExternal(root, true)
	if err != nil {
		return nil, false, err
	}
	for _, ag := range list {
		if ag.Name == name {
			return NewExternalAdapter(ag), true, nil
		}
	}
	return nil, false, nil
}

var _ io.Writer = (*limitedWriter)(nil)
