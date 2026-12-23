package cli

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/UseTrace-SI/trace-cli/internal/adapters"
	"github.com/UseTrace-SI/trace-cli/internal/brief"
	"github.com/UseTrace-SI/trace-cli/internal/companions"
	"github.com/UseTrace-SI/trace-cli/internal/daemon"
	"github.com/UseTrace-SI/trace-cli/internal/engine"
	"github.com/UseTrace-SI/trace-cli/internal/event"
	"github.com/UseTrace-SI/trace-cli/internal/gitx"
	"github.com/UseTrace-SI/trace-cli/internal/notes"
	"github.com/UseTrace-SI/trace-cli/internal/platform"
	"github.com/UseTrace-SI/trace-cli/internal/policy"
	"github.com/UseTrace-SI/trace-cli/internal/redact"
	"github.com/UseTrace-SI/trace-cli/internal/userstate"
	"github.com/UseTrace-SI/trace-cli/internal/watch"
	"github.com/spf13/cobra"
)

const maxDaemonLogBytes = 10 << 20

type rotatingLog struct {
	mu    sync.Mutex
	path  string
	file  *os.File
	size  int64
	limit int64
}

func openDaemonLog(path string) (*rotatingLog, error) {
	return openRotatingLog(path, maxDaemonLogBytes)
}

func openRotatingLog(path string, limit int64) (*rotatingLog, error) {
	if info, err := os.Stat(path); err == nil && info.Size() > limit {
		_ = platform.ReplaceFile(path, path+".1")
	}
	f, err := platform.OpenFileNoFollow(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return nil, err
	}
	info, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, err
	}
	return &rotatingLog{path: path, file: f, size: info.Size(), limit: limit}, nil
}

func (l *rotatingLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.file == nil {
		return 0, os.ErrClosed
	}
	if l.size+int64(len(p)) > l.limit {
		_ = l.file.Close()
		l.file = nil
		_ = platform.ReplaceFile(l.path, l.path+".1")
		f, err := platform.OpenFileNoFollow(l.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
		if err != nil {
			return 0, err
		}
		l.file = f
		l.size = 0
	}
	n, err := l.file.Write(p)
	l.size += int64(n)
	return n, err
}

func (l *rotatingLog) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.file == nil {
		return nil
	}
	err := l.file.Close()
	l.file = nil
	return err
}

func daemonCommand(repoPath *string, jsonOutput *bool) *cobra.Command {
	cmd := &cobra.Command{Use: "daemon", Short: "Run the background recorder", Hidden: true, Args: cobra.NoArgs, RunE: func(_ *cobra.Command, _ []string) error {
		root, err := rootFromFlag(*repoPath)
		if err != nil {
			return err
		}
		// Hooks start the daemon in any repository an agent opens. Refuse a
		// .trace that the repository controls before writing any state.
		if err := daemon.CheckTraceDir(root); err != nil {
			return err
		}
		dir := filepath.Join(root, ".trace")
		if err := os.MkdirAll(dir, 0700); err != nil {
			return fmt.Errorf("creating trace directory: %w", err)
		}
		lock, acquired, err := daemon.TryAcquireDaemonLock(dir)
		if err != nil {
			return err
		}
		if !acquired {
			return nil
		}
		defer daemon.ReleaseDaemonLock(lock)
		logfile, err := openDaemonLog(filepath.Join(dir, "daemon.log"))
		if err != nil {
			return fmt.Errorf("opening daemon log: %w", err)
		}
		defer logfile.Close()
		personalReady := filepath.Join(dir, "personal-sync.ready")
		var wroteIdentity, wrotePersonalReady bool
		// Remove daemon identity and readiness markers strictly after all
		// workers and e.Close() have finished.
		defer func() {
			if wrotePersonalReady {
				_ = os.Remove(personalReady)
			}
			if wroteIdentity {
				daemon.RemoveDaemonIdentity(dir)
			}
		}()
		logger := slog.New(slog.NewTextHandler(logfile, nil))
		// Honor TRACE_LOG_LEVEL (debug/info/warn/error) and ACCESSIBLE (screen-reader-friendly) env vars.
		if lvl := strings.ToLower(strings.TrimSpace(os.Getenv("TRACE_LOG_LEVEL"))); lvl != "" {
			var level slog.Level
			switch lvl {
			case "debug":
				level = slog.LevelDebug
			case "info":
				level = slog.LevelInfo
			case "warn", "warning":
				level = slog.LevelWarn
			case "error":
				level = slog.LevelError
			}
			logger = slog.New(slog.NewTextHandler(logfile, &slog.HandlerOptions{Level: level}))
		}
		redact.EnsureMarkerKey()
		e, err := engine.Open(root)
		if err != nil {
			return err
		}
		defer e.Close()
		// Lazily take a baseline so a daemon started in an un-initialized repo
		// can still capture turns (hooks must still be installed separately).
		if err := addExclude(root); err != nil {
			logger.Error("excluding Trace data from Git", "error", err)
		}
		if err := e.Baseline(); err != nil {
			logger.Error("recording the starting state", "error", err)
		}
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		ctx, cancel := context.WithCancel(ctx)
		defer stop()
		defer cancel()
		// Where a process cannot be sent SIGTERM, "trace daemon stop" leaves
		// a request in the state directory instead.
		daemon.WatchStopRequests(ctx, dir, cancel)
		// A single worker serializes checkpoints and logs their errors; one
		// pending request is enough, so a turn cannot spawn an unbounded number
		// of goroutines each copying the trace directory.
		var wg sync.WaitGroup
		checkpointReq := make(chan struct{}, 1)
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-ctx.Done():
					return
				case <-checkpointReq:
					if err := gitx.Checkpoint(root); err != nil {
						logger.Error("git checkpoint", "error", err)
					}
				}
			}
		}()
		briefWorker := companions.StartDelayed(ctx, func(ctx context.Context) {
			if !brief.Enabled(root) {
				return
			}
			if err := writeBrief(ctx, e, root); err != nil {
				logger.Error("writing the session brief", "error", err)
			}
		}, 2*time.Second)
		defer briefWorker.Close()
		companionWorker := companions.StartDelayed(ctx, func(ctx context.Context) {
			if userstate.Disabled() || !companions.AutoEnabled(root) {
				return
			}
			if _, err := os.Stat(filepath.Join(dir, "trace.db")); err != nil {
				return
			}
			report := companions.Refresh(ctx, root)
			if err := saveCompanionSnapshot(ctx, e); err != nil {
				logger.Error("saving companion snapshot", "error", err)
			}
			if err := companions.SaveStatus(root, report); err != nil {
				logger.Error("saving companion refresh status", "error", err)
			}
		}, time.Second)
		defer companionWorker.Close()
		// Files can have changed while no recorder was running. Record that
		// before anything else, but only once new changes are watched too.
		watching := make(chan struct{})
		watchStarted := sync.OnceFunc(func() { close(watching) })
		catchUp := sync.OnceFunc(func() {
			<-watching
			if err := e.CatchUp(); err != nil {
				logger.Error("recording changes made while Trace was not running", "error", err)
			}
		})
		process := func(ev event.Event) error {
			if userstate.DisabledFor(ev.Agent) {
				return nil
			}
			catchUp()
			err := e.Process(ev)
			if err == nil && gitx.NotesEnabled(root) {
				writeDaemonNotes(e, root, ev, logger)
			}
			// A commit made during the turn that just ended can have been
			// described before all its changes were settled.
			for _, sha := range e.RedescribedCommits() {
				if !gitx.NotesEnabled(root) {
					break
				}
				if _, err := notes.Refresh(e.DB, e.Blobs, root, sha, policyRequiresSignedNotes(root, sha)); err != nil {
					logger.Error("correcting commit note", "commit", sha, "error", err)
				}
			}
			if err == nil && (ev.Kind == event.TurnEnd || ev.Kind == event.SessionEnd) {
				companionWorker.Notify()
				briefWorker.Notify()
				if gitx.GitNativeEnabled(root) {
					select {
					case checkpointReq <- struct{}{}:
					default:
					}
				}
			}
			return err
		}
		sources := newSessionSources(process)
		sources.settle = func() { waitForSpool(ctx, dir) }
		if err := daemon.WriteDaemonIdentity(dir); err != nil {
			return err
		}
		wroteIdentity = true
		if err := daemon.WriteStateFile(personalReady, []byte(strconv.Itoa(os.Getpid()))); err != nil {
			return fmt.Errorf("marking personal sync support: %w", err)
		}
		wrotePersonalReady = true
		onOverflow := func(_ error) {
			if err := os.WriteFile(filepath.Join(dir, "force-scan"), []byte("1\n"), 0600); err != nil {
				logger.Error("marking full scan after watcher overflow", "error", err)
			}
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer watchStarted() // also when watching fails
			if err := watch.RunWithOptions(ctx, root, func(changed map[string]time.Time) {
				if !watchedCaptureAllowed(e) {
					return
				}
				catchUp()
				if err := e.RecordChangesAt(changed); err != nil {
					logger.Error("recording file changes", "error", err)
					// The watcher does not report them again.
					onOverflow(err)
				}
			}, watch.Options{
				Logger:     logger,
				Watching:   watchStarted,
				OnOverflow: onOverflow,
			}); err != nil {
				logger.Error("watcher stopped", "error", err)
				onOverflow(err)
			}
		}()
		if !userstate.Disabled() {
			wg.Add(1)
			go func() {
				defer wg.Done()
				catchUp()
			}()
		}
		syncWake := make(chan struct{}, 1)
		wg.Add(1)
		go func() {
			defer wg.Done()
			autoSyncLoop(ctx, root, e, logger, syncWake)
		}()
		// Collect expired history in the background. Wait for a collection in
		// progress and all worker goroutines before the engine closes.
		gcDone := make(chan struct{})
		go func() {
			defer close(gcDone)
			autoGCLoop(ctx, root, e, logger)
		}()
		defer func() {
			cancel()
			wg.Wait()
			<-gcDone
		}()
		wakeSync := func(ev event.Event) {
			if ev.Kind == event.TurnEnd || ev.Kind == event.SessionEnd {
				select {
				case syncWake <- struct{}{}:
				default:
				}
			}
		}
		// Agents enabled by a marker are read from their own session files.
		for _, reader := range adapters.SessionReaders() {
			if _, err := os.Stat(filepath.Join(dir, reader.EnableMarker().File)); err != nil {
				continue
			}
			baseSend := process
			if reader.HooksSupersedeSessions() {
				baseSend = sources.transcript
			}
			send := func(ev event.Event) error {
				err := baseSend(ev)
				if err == nil {
					wakeSync(ev)
				}
				return err
			}
			if done := reader.StartSessionReader(ctx, root, logger, send); done != nil {
				wg.Add(1)
				go func() {
					defer wg.Done()
					<-done
				}()
			}
		}
		err = daemon.ServeCheckedWithLogger(ctx, dir, logger, func(ev event.Event) error {
			err := sources.hook(ev)
			if err != nil {
				logger.Error("processing event", "kind", ev.Kind, "error", err)
			} else {
				wakeSync(ev)
			}
			return err
		})
		if err != nil {
			logger.Error("daemon stopped", "error", err)
		}
		return err
	}}
	cmd.AddCommand(&cobra.Command{Use: "start", Short: "Start the recorder for this repository", RunE: func(c *cobra.Command, _ []string) error {
		root, err := rootFromFlag(*repoPath)
		if err != nil {
			return err
		}
		if err := daemon.EnsureRunning(root); err != nil {
			return err
		}
		if *jsonOutput {
			return json.NewEncoder(c.OutOrStdout()).Encode(map[string]bool{"running": true})
		}
		_, err = fmt.Fprintln(c.OutOrStdout(), "daemon running")
		return err
	}})
	cmd.AddCommand(&cobra.Command{Use: "stop", Short: "Stop the recorder for this repository", RunE: func(c *cobra.Command, _ []string) error {
		root, err := rootFromFlag(*repoPath)
		if err != nil {
			return err
		}
		b, err := os.ReadFile(filepath.Join(root, ".trace", "daemon.pid"))
		if os.IsNotExist(err) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("reading daemon pid: %w", err)
		}
		pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
		if err != nil {
			return fmt.Errorf("parsing daemon pid: %w", err)
		}
		switch daemon.CheckTraceDaemon(pid, root) {
		case daemon.DaemonAbsent:
			_ = os.Remove(filepath.Join(root, ".trace", "daemon.pid"))
			return nil
		case daemon.DaemonUnknown:
			// Deleting the pid file here would orphan a running daemon.
			return fmt.Errorf("cannot confirm that process %d is the Trace daemon; daemon.pid was kept, stop the process manually", pid)
		}
		p, err := os.FindProcess(pid)
		if err != nil {
			return err
		}
		if err := daemon.RequestStop(root, p); err != nil {
			return fmt.Errorf("stopping daemon: %w", err)
		}
		if *jsonOutput {
			return json.NewEncoder(c.OutOrStdout()).Encode(map[string]bool{"stopped": true})
		}
		_, err = fmt.Fprintln(c.OutOrStdout(), "daemon stopping")
		return err
	}})
	return cmd
}

func watchedCaptureAllowed(e *engine.Engine) bool {
	if userstate.Disabled() {
		return false
	}
	var agent string
	err := e.DB.QueryRow(`SELECT s.agent FROM turns t JOIN sessions s ON s.id=t.session_id
		WHERE s.worktree=? AND t.ended_at IS NULL AND s.ended_at IS NULL ORDER BY t.started_at DESC LIMIT 1`, e.Root).Scan(&agent)
	if err == sql.ErrNoRows {
		return true
	}
	return err == nil && !userstate.AgentDisabled(agent)
}

// writeDaemonNotes attaches or refreshes Trace notes after GitCommit and
// GitRewrite events when commit notes are enabled. Best effort: note errors
// are logged and never block capture.
func writeDaemonNotes(e *engine.Engine, root string, ev event.Event, logger *slog.Logger) {
	if ev.Kind != event.GitCommit && ev.Kind != event.GitRewrite {
		return
	}
	if logger == nil {
		logger = slog.Default()
	}
	switch ev.Kind {
	case event.GitCommit:
		if ev.GitSHA == "" {
			return
		}
		includeHuman := policyRequiresSignedNotes(root, ev.GitSHA)
		if res, nerr := notes.WriteWithOptions(e.DB, e.Blobs, root, ev.GitSHA, notes.WriteOptions{IncludeHuman: includeHuman}); nerr != nil {
			logger.Error("writing commit note", "commit", ev.GitSHA, "error", nerr)
		} else if res.Status == notes.TooLarge {
			logger.Warn("commit note too large; not written", "commit", ev.GitSHA)
		}
	case event.GitRewrite:
		seen := make(map[string]bool, len(ev.GitRewrites))
		for _, rewrite := range ev.GitRewrites {
			sha := rewrite.New
			if sha == "" || sha == rewrite.Old || seen[sha] {
				continue
			}
			seen[sha] = true
			includeHuman := policyRequiresSignedNotes(root, sha)
			if res, nerr := notes.RefreshRewritten(e.DB, e.Blobs, root, sha, includeHuman); nerr != nil {
				logger.Error("refreshing rewritten commit note", "commit", sha, "error", nerr)
			} else if res.Status == notes.TooLarge {
				logger.Warn("rewritten commit note too large; not written", "commit", sha)
			}
		}
	}
}

func policyRequiresSignedNotes(root, sha string) bool {
	rules, err := policy.Load(root, sha)
	if err != nil {
		return false
	}
	for _, r := range rules {
		if r.Kind == policy.RequireSignedNotes {
			return true
		}
	}
	return false
}
