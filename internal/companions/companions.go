// Package companions implements the bounded protocol between Trace and its
// optional Brain/Graph executables. Capture never depends on their availability.
package companions

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/UseTrace-SI/trace-cli/internal/platform"
)

const protocol = 1
const maxOutput = 1 << 20

type State struct {
	Status string `json:"status"`
}

type Report struct {
	Protocol  int   `json:"protocol"`
	UpdatedAt int64 `json:"updated_at"`
	Brain     State `json:"brain"`
	Graph     State `json:"graph"`
}

type Memory struct {
	ID               string   `json:"id"`
	Scope            string   `json:"scope"`
	Content          string   `json:"content"`
	Source           string   `json:"source"`
	SessionID        string   `json:"session_id,omitempty"`
	TurnID           string   `json:"turn_id,omitempty"`
	CreatedAt        int64    `json:"created_at"`
	Score            *float64 `json:"score,omitempty"`
	KeywordRank      int      `json:"keyword_rank,omitempty"`
	SemanticRank     int      `json:"semantic_rank,omitempty"`
	CosineScore      *float64 `json:"cosine_score,omitempty"`
	ContentTruncated bool     `json:"content_truncated,omitempty"`
}

type Symbol struct {
	ID        string `json:"id"`
	File      string `json:"file"`
	Name      string `json:"name"`
	Kind      string `json:"kind"`
	Line      int    `json:"line"`
	Signature string `json:"signature"`
}

type Relation struct {
	FromID     string `json:"from_symbol_id,omitempty"`
	ToID       string `json:"to_symbol_id,omitempty"`
	Resolution string `json:"resolution,omitempty"`
	From       string `json:"from_symbol"`
	To         string `json:"to_symbol"`
	Kind       string `json:"kind"`
	File       string `json:"file"`
	Line       int    `json:"line"`
}

type MemoryContext struct {
	Protocol  int          `json:"protocol"`
	Status    string       `json:"status"`
	Memories  []Memory     `json:"memories"`
	Retrieval string       `json:"retrieval,omitempty"`
	Learned   *LearnedInfo `json:"learned,omitempty"`
}

type CodeContext struct {
	Analysis struct {
		Analyzer      string   `json:"analyzer"`
		Relationships string   `json:"relationships"`
		Limitations   []string `json:"limitations"`
	} `json:"analysis"`
	Protocol  int        `json:"protocol"`
	Status    string     `json:"status"`
	Repo      string     `json:"repo"`
	IndexedAt int64      `json:"indexed_at,omitempty"`
	Symbols   []Symbol   `json:"symbols"`
	Relations []Relation `json:"relations"`
}

// DBPath preserves a pre-existing standalone database. New integrated state
// lives under .trace, alongside the history from which it can be rebuilt.
func DBPath(root, name string) string {
	legacy := filepath.Join(root, ".trace-"+name, map[string]string{"brain": "memory.db", "graph": "graph.db"}[name])
	if _, err := os.Stat(legacy); !os.IsNotExist(err) {
		return legacy
	}
	file := "graph.db"
	if name == "brain" {
		file = "memory.db"
	}
	return filepath.Join(root, ".trace", name, file)
}

type cappedBuffer struct {
	buf      bytes.Buffer
	limit    int
	cancel   context.CancelFunc
	exceeded bool
}

func (b *cappedBuffer) Write(p []byte) (int, error) {
	if len(p) > b.limit-b.buf.Len() {
		b.exceeded = true
		b.cancel()
		return 0, fmt.Errorf("companion output exceeds limit")
	}
	return b.buf.Write(p)
}

// companionProgramEnv names the environment override for each companion
// executable. It lets a local build or a test stub replace an installed copy.
var companionProgramEnv = map[string]string{
	"trace-brain": "TRACE_BRAIN_BIN",
	"trace-graph": "TRACE_GRAPH_BIN",
}

// Override returns the configured TRACE_*_BIN value for a companion, if any.
func Override(program string) string {
	env := companionProgramEnv[program]
	if env == "" {
		return ""
	}
	return strings.TrimSpace(os.Getenv(env))
}

// Program resolves a companion executable, honouring the TRACE_BRAIN_BIN and
// TRACE_GRAPH_BIN overrides before PATH and a sibling executable beside trace.
func Program(program string) (string, error) {
	if override := Override(program); override != "" {
		exe, err := exec.LookPath(override)
		if err != nil {
			return "", err
		}
		return filepath.Abs(exe)
	}
	if exe, err := exec.LookPath(program); err == nil {
		return filepath.Abs(exe)
	}
	if self, err := os.Executable(); err == nil {
		candidate := filepath.Join(filepath.Dir(self), platform.ProgramFile(program))
		if info, stErr := os.Stat(candidate); stErr == nil && !info.IsDir() && platform.IsProgram(info) {
			return filepath.Abs(candidate)
		}
	}
	return "", exec.ErrNotFound
}

// run never starts a shell, exposes subprocess output in errors, or leaves a
// child's process group holding output pipes after cancellation.
func run(ctx context.Context, root, program string, timeout time.Duration, reply any, args ...string) State {
	stdout, _, state := output(ctx, root, program, timeout, maxOutput, args...)
	if state.Status != "" {
		return state
	}
	var header struct {
		Protocol int    `json:"protocol"`
		Status   string `json:"status"`
	}
	if json.Unmarshal(stdout, &header) != nil || header.Protocol != protocol {
		return State{Status: "unsupported_protocol"}
	}
	if header.Status != "ready" && header.Status != "missing_index" && header.Status != "needs_refresh" && header.Status != "needs_embeddings" {
		return State{Status: "invalid_response"}
	}
	if reply != nil && json.Unmarshal(stdout, reply) != nil {
		return State{Status: "invalid_response"}
	}
	return State{Status: header.Status}
}

// output runs a companion and returns what it printed. The state is empty
// when the program succeeded; stderr is for telling failures apart.
func output(ctx context.Context, root, program string, timeout time.Duration, limit int, args ...string) (out, errText []byte, state State) {
	exe, err := Program(program)
	if err != nil {
		return nil, nil, State{Status: "not_installed"}
	}
	parent := ctx
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, args...)
	cmd.Dir = root
	group := platform.NewProcessGroup(cmd)
	cmd.Cancel = func() error {
		err := group.Kill()
		if err == syscall.ESRCH {
			return os.ErrProcessDone
		}
		return err
	}
	cmd.WaitDelay = time.Second
	stdout := &cappedBuffer{limit: limit, cancel: cancel}
	stderr := &cappedBuffer{limit: 4096, cancel: cancel}
	cmd.Stdout, cmd.Stderr = stdout, stderr
	if err := group.Run(); err != nil {
		if stdout.exceeded || stderr.exceeded {
			return nil, nil, State{Status: "output_limit"}
		}
		if parent.Err() != nil {
			return nil, nil, State{Status: "cancelled"}
		}
		if ctx.Err() == context.DeadlineExceeded {
			return nil, nil, State{Status: "timeout"}
		}
		return nil, stderr.buf.Bytes(), State{Status: "failed"}
	}
	return stdout.buf.Bytes(), nil, State{}
}

func Refresh(ctx context.Context, root string) Report {
	out := Report{Protocol: protocol}
	var err error
	root, err = canonicalRoot(root)
	if err != nil {
		out.Brain, out.Graph = State{Status: "failed"}, State{Status: "failed"}
		out.UpdatedAt = time.Now().UnixMilli()
		return out
	}
	out.Brain = run(ctx, root, "trace-brain", time.Minute, nil, "--db", DBPath(root, "brain"), "refresh", "--trace-db", filepath.Join(root, ".trace", "trace.db"))
	out.Graph = run(ctx, root, "trace-graph", time.Minute, nil, "--db", DBPath(root, "graph"), "--repo", root, "refresh")
	out.UpdatedAt = time.Now().UnixMilli()
	return out
}

func AutoEnabled(root string) bool {
	if os.Getenv("TRACE_COMPANIONS") == "0" {
		return false
	}
	_, err := os.Stat(filepath.Join(root, ".trace", "companions", "disabled"))
	return os.IsNotExist(err)
}

func Lookup(ctx context.Context, root, path, query string, limit int) (MemoryContext, CodeContext) {
	return LookupWithLearned(ctx, root, path, query, limit, LearnedOptions{})
}

func LookupWithLearned(ctx context.Context, root, path, query string, limit int, options LearnedOptions) (MemoryContext, CodeContext) {
	brain := MemoryContext{Protocol: protocol, Memories: []Memory{}}
	code := CodeContext{Protocol: protocol, Symbols: []Symbol{}, Relations: []Relation{}}
	if err := options.Validate(query); err != nil {
		brain.Status, code.Status = "invalid_configuration", "invalid_configuration"
		return brain, code
	}
	var err error
	root, err = canonicalRoot(root)
	if err != nil {
		brain.Status, code.Status = "failed", "failed"
		return brain, code
	}
	if limit <= 0 || limit > 50 {
		limit = 20
	}
	brainArgs := []string{"--db", DBPath(root, "brain"), "context", "--trace-db", filepath.Join(root, ".trace", "trace.db"), "--query", query, "--limit", strconv.Itoa(limit)}
	brainTimeout := 2 * time.Second
	if options.Model != "" {
		brainTimeout = 61 * time.Second
		brainArgs = append(brainArgs, "--learned-model", options.Model, "--learned-endpoint", options.origin(), "--learned-min-score", strconv.FormatFloat(options.MinScore, 'g', -1, 64))
		if options.Scope != "" {
			brainArgs = append(brainArgs, "--learned-scope", options.Scope)
		}
		if options.IncludeDocuments {
			brainArgs = append(brainArgs, "--learned-include-documents")
		}
		if options.Hybrid {
			brainArgs = append(brainArgs, "--learned-hybrid")
		}
	}
	brain.Status = run(ctx, root, "trace-brain", brainTimeout, &brain, brainArgs...).Status
	code.Status = run(ctx, root, "trace-graph", 2*time.Second, &code, "--db", DBPath(root, "graph"), "--repo", root, "context", "--path", path, "--query", query, "--limit", strconv.Itoa(limit)).Status
	// Natural-language task queries (e.g. "authentication") often match Brain
	// memories without matching literal symbol names inside --path. When both
	// are given and the combined lookup finds zero symbols, fall back to the
	// file's indexed symbols so the caller still gets code context for --path.
	if code.Status == "ready" && path != "" && query != "" && len(code.Symbols) == 0 {
		var byPath CodeContext
		byPath.Status = run(ctx, root, "trace-graph", 2*time.Second, &byPath, "--db", DBPath(root, "graph"), "--repo", root, "context", "--path", path, "--limit", strconv.Itoa(limit)).Status
		if byPath.Status == "ready" && len(byPath.Symbols) > 0 {
			code = byPath
		}
	}
	// Bound even a misbehaving executable that claims the supported protocol.
	if len(brain.Memories) > limit {
		brain.Status = "invalid_response"
	}
	if options.Model != "" {
		if brain.Status == "ready" || brain.Status == "needs_embeddings" || brain.Status == "missing_index" || brain.Status == "needs_refresh" {
			if !options.validReply(brain) {
				brain.Status = "invalid_response"
			}
		}
	} else if brain.Retrieval != "" || brain.Learned != nil || brain.Status == "needs_embeddings" {
		brain.Status = "invalid_response"
	}
	if len(code.Analysis.Limitations) > 8 || len(code.Symbols) > limit || len(code.Relations) > 50 || (code.Status == "ready" && code.Repo != root) {
		code.Status = "invalid_response"
	}
	if brain.Status != "ready" {
		brain.Memories = []Memory{}
	}
	if brain.Status != "ready" && brain.Status != "needs_embeddings" && brain.Status != "missing_index" && brain.Status != "needs_refresh" {
		brain.Retrieval = ""
		brain.Learned = nil
	}
	if code.Status != "ready" {
		code.Symbols, code.Relations = []Symbol{}, []Relation{}
	}
	return brain, code
}

func canonicalRoot(root string) (string, error) {
	abs, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(abs)
}

// SaveStatus only writes safe operation metadata, never companion content.
func SaveStatus(root string, report Report) error {
	if _, err := os.Stat(filepath.Join(root, ".trace", "trace.db")); err != nil {
		return err
	}
	dir := filepath.Join(root, ".trace", "companions")
	if err := os.Mkdir(dir, 0700); err != nil && !os.IsExist(err) {
		return err
	}
	f, err := os.CreateTemp(dir, ".status-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(report)
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return platform.ReplaceFile(f.Name(), filepath.Join(dir, "status.json"))
}

// Worker coalesces completed-turn notifications. Notify never waits for a
// refresh, so companion work stays outside event capture and agent hooks.
type Worker struct {
	wake   chan struct{}
	cancel context.CancelFunc
	done   chan struct{}
	once   sync.Once
}

// StartDelayed runs refresh after each Notify. It waits initialDelay before the
// first refresh, letting callers finish setup work without contending on companion databases.
func StartDelayed(ctx context.Context, refresh func(context.Context), initialDelay time.Duration) *Worker {
	return start(ctx, refresh, 250*time.Millisecond, initialDelay)
}

func start(ctx context.Context, refresh func(context.Context), delay time.Duration, initialDelay time.Duration) *Worker {
	ctx, cancel := context.WithCancel(ctx)
	w := &Worker{wake: make(chan struct{}, 1), cancel: cancel, done: make(chan struct{})}
	go func() {
		defer close(w.done)
		if initialDelay > 0 {
			timer := time.NewTimer(initialDelay)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
		}
		w.Notify() // Catch up after a daemon restart or an interrupted refresh.
		for {
			select {
			case <-ctx.Done():
				return
			case <-w.wake:
			}
			timer := time.NewTimer(delay)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
			select {
			case <-w.wake:
			default:
			}
			refresh(ctx)
		}
	}()
	if initialDelay == 0 {
		w.Notify()
	}
	return w
}

func (w *Worker) Notify() {
	select {
	case w.wake <- struct{}{}:
	default:
	}
}

func (w *Worker) Close() {
	w.once.Do(w.cancel)
	<-w.done
}
