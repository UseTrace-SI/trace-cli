package tui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/UseTrace-SI/trace-cli/internal/companions"
	"github.com/UseTrace-SI/trace-cli/internal/platform"
	"github.com/UseTrace-SI/trace-cli/internal/redact"
)

const (
	// MaxCommandOutputBytes caps CLI and companion subprocess output (256 KiB).
	MaxCommandOutputBytes = 256 * 1024
	// MaxShellOutputBytes caps !shell output (64 KiB).
	MaxShellOutputBytes = 64 * 1024
	// DefaultCommandTimeout bounds CLI / companion invocations.
	DefaultCommandTimeout = 30 * time.Second
	// SlowCommandTimeout bounds commands that wait for reviewers, a network or
	// a large repository. Esc cancels them earlier.
	SlowCommandTimeout = 30 * time.Minute
	// WholeCommandTimeout only ends a command that hangs: killing one that
	// changes files leaves the change half made.
	WholeCommandTimeout = 6 * time.Hour
	// DefaultShellTimeout bounds !shell invocations.
	DefaultShellTimeout = 20 * time.Second
	// DefaultProbeTimeout bounds lazy companion capability probes.
	DefaultProbeTimeout = 2 * time.Second
)

// commandClass says how a running command may be ended.
type commandClass int

const (
	commandQuick commandClass = iota // the next command replaces it
	commandSlow                      // only Esc ends it
	commandWhole                     // nothing ends it: it changes files or history
)

var commandClasses = map[string]commandClass{
	"rewind": commandWhole, "undo": commandWhole, "gc": commandWhole, "op": commandWhole,
	"revert": commandWhole, "resume": commandWhole, "fork": commandWhole, "checkpoint": commandWhole,
	"worktree": commandWhole, "init": commandWhole, "setup": commandWhole, "uninstall": commandWhole,
	"enable": commandWhole, "disable": commandWhole, "agent": commandWhole, "upgrade": commandWhole,
	"import": commandWhole, "forget": commandWhole, "bundle": commandWhole, "git-native": commandWhole,

	"review": commandSlow, "sync": commandSlow, "companions": commandSlow, "trail": commandSlow,
	"notes": commandSlow, "run": commandSlow, "verify": commandSlow, "evidence": commandSlow,
	"session": commandSlow, "report": commandSlow, "brain": commandSlow, "graph": commandSlow,
}

var companionClasses = map[string]commandClass{
	"refresh": commandSlow, "analyze": commandSlow, "report": commandSlow, "consolidate": commandSlow,
	"import": commandSlow, "documents": commandSlow, "embed": commandSlow,
}

// commandClassOf classifies a command by its name. A preview changes nothing.
func commandClassOf(binary string, args []string) commandClass {
	if hasFlagArg(args, "--dry-run") {
		return commandQuick
	}
	switch binary {
	case "", "trace":
		if len(args) > 0 {
			if args[0] == "doctor" && hasFlagArg(args, "--fix") {
				return commandWhole
			}
			return commandClasses[args[0]]
		}
	case "trace-brain", "trace-graph":
		for i := 0; i < len(args); i++ {
			if args[i] == "--db" || args[i] == "--repo" {
				i++ // its value
				continue
			}
			return companionClasses[args[i]]
		}
	}
	return commandQuick
}

// CappedBuffer captures subprocess output up to Limit bytes without failing writes,
// preventing OOM and pipe deadlocks while recording truncation.
type CappedBuffer struct {
	mu        sync.Mutex
	Limit     int
	buf       strings.Builder
	Truncated bool
}

// Write appends up to Limit bytes into the buffer.
func (c *CappedBuffer) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.Limit <= 0 {
		c.Truncated = true
		return len(p), nil
	}
	if c.buf.Len() >= c.Limit {
		c.Truncated = true
		return len(p), nil
	}
	remain := c.Limit - c.buf.Len()
	if len(p) > remain {
		c.buf.Write(p[:remain])
		c.Truncated = true
		return len(p), nil
	}
	c.buf.Write(p)
	return len(p), nil
}

// String returns the captured text safely.
func (c *CappedBuffer) String() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.buf.String()
}

// WasTruncated reports whether any output exceeded Limit.
func (c *CappedBuffer) WasTruncated() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.Truncated
}

// SplitShellWords splits a command line into arguments, honoring single and
// double quotes and backslash escapes inside double quotes or unquoted words.
func SplitShellWords(s string) ([]string, error) {
	var args []string
	var cur strings.Builder
	inToken := false
	var quote rune
	escaped := false
	for _, r := range s {
		if escaped {
			cur.WriteRune(r)
			escaped = false
			inToken = true
			continue
		}
		if quote != 0 {
			if r == quote {
				quote = 0
				continue
			}
			if quote == '"' && r == '\\' {
				escaped = true
				continue
			}
			cur.WriteRune(r)
			inToken = true
			continue
		}
		switch r {
		case '\\':
			escaped = true
			inToken = true
		case '\'', '"':
			quote = r
			inToken = true
		case ' ', '\t', '\n', '\r':
			if inToken {
				args = append(args, cur.String())
				cur.Reset()
				inToken = false
			}
		default:
			cur.WriteRune(r)
			inToken = true
		}
	}
	if escaped || quote != 0 {
		return nil, fmt.Errorf("unterminated quote or escape in command")
	}
	if inToken {
		args = append(args, cur.String())
	}
	return args, nil
}

// SafeRunner runs Trace CLI, companion binaries, and system shell commands
// with companions.Program resolution, process-group isolation, output capping,
// secret redaction, and clean context cancellation.
type SafeRunner struct {
	CommandTimeout time.Duration
	ShellTimeout   time.Duration
	MaxCmdBytes    int
	MaxShellBytes  int
	TraceExe       string // optional override for tests
}

// NewSafeRunner returns a SafeRunner with production defaults.
func NewSafeRunner() *SafeRunner {
	return &SafeRunner{
		CommandTimeout: DefaultCommandTimeout,
		ShellTimeout:   DefaultShellTimeout,
		MaxCmdBytes:    MaxCommandOutputBytes,
		MaxShellBytes:  MaxShellOutputBytes,
	}
}

func (r *SafeRunner) cmdLimit() int {
	if r != nil && r.MaxCmdBytes > 0 {
		return r.MaxCmdBytes
	}
	return MaxCommandOutputBytes
}

func (r *SafeRunner) shellLimit() int {
	if r != nil && r.MaxShellBytes > 0 {
		return r.MaxShellBytes
	}
	return MaxShellOutputBytes
}

func (r *SafeRunner) cmdTimeout() time.Duration {
	if r != nil && r.CommandTimeout > 0 {
		return r.CommandTimeout
	}
	return DefaultCommandTimeout
}

func (r *SafeRunner) shellTimeout() time.Duration {
	if r != nil && r.ShellTimeout > 0 {
		return r.ShellTimeout
	}
	return DefaultShellTimeout
}

// RunBinary executes trace (when binary == "" or "trace") or a companion binary
// resolved via companions.Program (honoring TRACE_BRAIN_BIN, TRACE_GRAPH_BIN,
// PATH, sibling binaries, and Windows .exe).
func (r *SafeRunner) RunBinary(ctx context.Context, root, binary string, fields []string) RunResult {
	start := time.Now()
	if len(fields) == 0 {
		return RunResult{Title: "trace", Output: "(empty command)"}
	}
	if ctx == nil {
		ctx = context.Background()
	}

	var exe string
	var titlePrefix string
	var args []string

	switch binary {
	case "", "trace":
		titlePrefix = "trace"
		if r != nil && r.TraceExe != "" {
			exe = r.TraceExe
		} else if self, err := os.Executable(); err == nil {
			exe = self
		} else {
			exe = "trace"
		}
		if root != "" {
			args = append(args, "--repo", root)
		}
	case "trace-brain", "trace-graph":
		titlePrefix = binary
		resolved, err := companions.Program(binary)
		if err != nil {
			return RunResult{
				Title:     (redact.Redactor{}).Text(titlePrefix + " " + strings.Join(fields, " ")),
				Output:    fmt.Sprintf("%s is not installed (install companions or set %s)", binary, companionEnvHint(binary)),
				IsErr:     true,
				ElapsedMs: time.Since(start).Milliseconds(),
			}
		}
		exe = resolved
	default:
		titlePrefix = binary
		resolved, err := exec.LookPath(binary)
		if err != nil {
			return RunResult{
				Title:     (redact.Redactor{}).Text(titlePrefix + " " + strings.Join(fields, " ")),
				Output:    fmt.Sprintf("%s not found on PATH: %v", binary, err),
				IsErr:     true,
				ElapsedMs: time.Since(start).Milliseconds(),
			}
		}
		exe = resolved
	}

	args = append(args, fields...)
	// Keep the internal destination check out of the displayed command.
	if binary == "" && strings.HasPrefix(fields[len(fields)-1], "--expect-destination=") {
		fields = fields[:len(fields)-1]
	}
	title := (redact.Redactor{}).Text(titlePrefix + " " + strings.Join(fields, " "))

	timeout := r.cmdTimeout()
	switch commandClassOf(binary, fields) {
	case commandSlow:
		timeout = max(timeout, SlowCommandTimeout)
	case commandWhole:
		timeout = max(timeout, WholeCommandTimeout)
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	cmd := exec.CommandContext(runCtx, exe, args...)
	if root != "" {
		cmd.Dir = root
	}
	return r.execGrouped(ctx, runCtx, cmd, title, r.cmdLimit(), start)
}

// RunShell uses the user's permissions. The separate process group supports
// cancellation. Redaction of the captured output is best effort.
func (r *SafeRunner) RunShell(ctx context.Context, root, cmdLine string) RunResult {
	start := time.Now()
	title := (redact.Redactor{}).Text("!" + cmdLine)
	if strings.TrimSpace(cmdLine) == "" {
		return RunResult{Title: title, Output: "(empty shell command)"}
	}
	if ctx == nil {
		ctx = context.Background()
	}
	runCtx, cancel := context.WithTimeout(ctx, r.shellTimeout())
	defer cancel()

	cmd := platform.ShellCommand(runCtx, cmdLine)
	if root != "" {
		cmd.Dir = root
	}
	return r.execGrouped(ctx, runCtx, cmd, title, r.shellLimit(), start)
}

func (r *SafeRunner) execGrouped(parentCtx, runCtx context.Context, cmd *exec.Cmd, title string, limit int, start time.Time) RunResult {
	group := platform.NewProcessGroup(cmd)
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		err := group.Kill()
		if errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		}
		return err
	}
	cmd.WaitDelay = time.Second

	buf := &CappedBuffer{Limit: limit}
	cmd.Stdout = buf
	cmd.Stderr = buf

	err := group.Run()
	elapsed := time.Since(start).Milliseconds()

	title = (redact.Redactor{}).Text(title)
	raw := buf.String()
	truncated := buf.WasTruncated()
	if truncated {
		// Drop a potentially partial trailing line (or trailing token on single-line
		// output) before redaction so a secret cannot be split across the cap boundary
		// and evade pattern matching.
		if idx := strings.LastIndexByte(raw, '\n'); idx >= 0 {
			raw = raw[:idx]
		} else if ws := strings.LastIndexAny(raw, " \t"); ws >= 0 {
			raw = raw[:ws]
		} else {
			raw = ""
		}
		if limit >= 1024 {
			raw += fmt.Sprintf("\n… (output truncated at %d KiB)", limit/1024)
		} else {
			raw += fmt.Sprintf("\n… (output truncated at %d bytes)", limit)
		}
	}

	redacted := strings.TrimSpace((redact.Redactor{}).Text(raw))
	cancelled := parentCtx.Err() != nil
	if cancelled {
		if redacted != "" {
			redacted += "\n\n"
		}
		redacted += "(cancelled)"
		return RunResult{
			Title:     title,
			Output:    redacted,
			IsErr:     false,
			Cancelled: true,
			Truncated: truncated,
			ElapsedMs: elapsed,
		}
	}

	if err != nil {
		if redacted != "" {
			redacted += "\n\n"
		}
		if runCtx.Err() == context.DeadlineExceeded {
			redacted += "error: command timed out"
		} else {
			redacted += fmt.Sprintf("error: %v", (redact.Redactor{}).Text(err.Error()))
		}
	}
	if redacted == "" {
		redacted = "(completed with no output)"
	}

	return RunResult{
		Title:     title,
		Output:    redacted,
		IsErr:     err != nil,
		Truncated: truncated,
		ElapsedMs: elapsed,
	}
}

// ProbeCapabilities lazily checks whether binary ("trace-brain" or "trace-graph")
// is installed and optionally queries `<binary> capabilities --json` with a short
// bounded timeout to discover any extra tools.
func (r *SafeRunner) ProbeCapabilities(ctx context.Context, root, binary string) (bool, []CompanionTool) {
	if _, err := companions.Program(binary); err != nil {
		return false, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	probeCtx, cancel := context.WithTimeout(ctx, DefaultProbeTimeout)
	defer cancel()

	// Use a dedicated short-timeout copy so probes never stall.
	// Both trace-brain and trace-graph emit JSON from bare `capabilities`
	// (and trace-brain rejects a --json flag).
	prober := &SafeRunner{
		CommandTimeout: DefaultProbeTimeout,
		MaxCmdBytes:    64 * 1024,
	}
	res := prober.RunBinary(probeCtx, root, binary, []string{"capabilities"})
	if res.IsErr || res.Cancelled {
		return true, nil
	}
	tools := parseCompanionCapabilities(binary, root, res.Output)
	return true, tools
}

func parseCompanionCapabilities(binary, root, raw string) []CompanionTool {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed[0] != '{' {
		return nil
	}
	var payload struct {
		Commands []struct {
			Name  string `json:"name"`
			Usage string `json:"usage"`
			Short string `json:"short"`
			Desc  string `json:"description"`
		} `json:"commands"`
		// trace-brain capabilities schema
		Consolidation *struct {
			ReviewQueue bool `json:"review_queue"`
			Undo        bool `json:"undo"`
		} `json:"consolidation"`
		Documents *struct {
			Formats []string `json:"formats"`
		} `json:"documents"`
		MemoryLifecycle    []string `json:"memory_lifecycle"`
		WorkspaceRetrieval string   `json:"workspace_retrieval"`
		// trace-graph capabilities schema
		Analyzer  string   `json:"analyzer"`
		Languages []string `json:"languages"`
	}
	if err := json.Unmarshal([]byte(trimmed), &payload); err != nil {
		return nil
	}
	prefix := "brain"
	if binary == "trace-graph" {
		prefix = "graph"
	}
	var out []CompanionTool
	seen := map[string]bool{}
	add := func(t CompanionTool) {
		if seen[t.Name] {
			return
		}
		seen[t.Name] = true
		out = append(out, t)
	}
	for _, c := range payload.Commands {
		name := strings.TrimSpace(c.Name)
		if name == "" {
			continue
		}
		desc := strings.TrimSpace(c.Short)
		if desc == "" {
			desc = strings.TrimSpace(c.Desc)
		}
		usage := strings.TrimSpace(c.Usage)
		if usage == "" {
			usage = "/" + prefix + " " + name
		} else if !strings.HasPrefix(usage, "/") {
			usage = "/" + prefix + " " + usage
		}
		add(CompanionTool{
			Binary:   binary,
			Name:     "/" + prefix + " " + name,
			Usage:    usage,
			Category: prefix,
			Desc:     desc,
			Args:     strings.Fields(name),
		})
	}
	if binary == "trace-brain" {
		if payload.Consolidation != nil && payload.Consolidation.ReviewQueue {
			add(CompanionTool{
				Binary: binary, Name: "/brain consolidate scan", Usage: "/brain consolidate scan",
				Category: "brain", Desc: "Scan memories for consolidation proposals",
				Args: []string{"consolidate", "scan"},
			})
		}
		if payload.Documents != nil && len(payload.Documents.Formats) > 0 {
			docArgs := []string{"documents", "list"}
			if strings.TrimSpace(root) != "" {
				docArgs = append(docArgs, "--root", root)
			}
			add(CompanionTool{
				Binary: binary, Name: "/brain documents list", Usage: "/brain documents list [--root <dir>]",
				Category: "brain", Desc: fmt.Sprintf("List ingested documents (%d formats)", len(payload.Documents.Formats)),
				Args: docArgs,
			})
		}
		for _, lc := range payload.MemoryLifecycle {
			if lc == "verify_references" {
				add(CompanionTool{
					Binary: binary, Name: "/brain verify", Usage: "/brain verify <id>",
					Category: "brain", Desc: "Verify memory references against current repo",
					Args: []string{"verify"},
				})
				break
			}
		}
		if payload.WorkspaceRetrieval != "" {
			add(CompanionTool{
				Binary: binary, Name: "/brain workspace query", Usage: "/brain workspace query --databases <db1,db2> <query>",
				Category: "brain", Desc: "Search read-only multi-repo brain workspace",
				Args: []string{"workspace", "query"},
			})
		}
	}
	if binary == "trace-graph" && payload.Analyzer != "" {
		add(CompanionTool{
			Binary: binary, Name: "/graph capabilities", Usage: "/graph capabilities",
			Category: "graph", Desc: fmt.Sprintf("Show graph analyzer capabilities (%s, %d languages)", payload.Analyzer, len(payload.Languages)),
			Args: []string{"capabilities"},
		})
		add(CompanionTool{
			Binary: binary, Name: "/graph map", Usage: "/graph map",
			Category: "graph", Desc: "Generate compact repository code map",
			Args: []string{"map"},
		})
	}
	return out
}

func companionEnvHint(binary string) string {
	switch binary {
	case "trace-brain":
		return "TRACE_BRAIN_BIN"
	case "trace-graph":
		return "TRACE_GRAPH_BIN"
	default:
		return "PATH"
	}
}
