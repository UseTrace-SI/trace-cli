package cli

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/UseTrace-SI/trace-cli/internal/adapters"
	"github.com/UseTrace-SI/trace-cli/internal/attribution"
	"github.com/UseTrace-SI/trace-cli/internal/companions"
	"github.com/UseTrace-SI/trace-cli/internal/daemon"
	"github.com/UseTrace-SI/trace-cli/internal/engine"
	"github.com/UseTrace-SI/trace-cli/internal/historysearch"
	"github.com/UseTrace-SI/trace-cli/internal/manifest"
	mcpserver "github.com/UseTrace-SI/trace-cli/internal/mcp"
	"github.com/UseTrace-SI/trace-cli/internal/oplog"
	traceotel "github.com/UseTrace-SI/trace-cli/internal/otel"
	"github.com/UseTrace-SI/trace-cli/internal/redact"
	"github.com/UseTrace-SI/trace-cli/internal/repo"
	"github.com/UseTrace-SI/trace-cli/internal/restore"
	"github.com/UseTrace-SI/trace-cli/internal/search"
	"github.com/UseTrace-SI/trace-cli/internal/syncclient"
	"github.com/UseTrace-SI/trace-cli/internal/tui"
	"github.com/UseTrace-SI/trace-cli/internal/userstate"
	"github.com/aymanbagabas/go-osc52/v2"
	tea "github.com/charmbracelet/bubbletea"
)

type cliTUIService struct {
	root          string
	uninitialized bool
	runner        *tui.SafeRunner
	cobraCmds     []tui.CobraCmdMeta
}

func newCLITUIService(root string, uninit bool, cobraCmds []tui.CobraCmdMeta) *cliTUIService {
	return &cliTUIService{
		root:          root,
		uninitialized: uninit,
		runner:        tui.NewSafeRunner(),
		cobraCmds:     cobraCmds,
	}
}

func (s *cliTUIService) RepoRoot() string                  { return s.root }
func (s *cliTUIService) Branch() string                    { return readGitBranchFast(s.root) }
func (s *cliTUIService) Uninitialized() bool               { return s.uninitialized }
func (s *cliTUIService) Runner() tui.Runner                { return s.runner }
func (s *cliTUIService) CobraCommands() []tui.CobraCmdMeta { return s.cobraCmds }

func readGitBranchFast(root string) string {
	if root == "" {
		return ""
	}
	gitDir, err := repo.GitDir(root)
	if err != nil {
		return ""
	}
	b, err := os.ReadFile(filepath.Join(gitDir, "HEAD"))
	if err != nil {
		return ""
	}
	line := strings.TrimSpace(string(b))
	if strings.HasPrefix(line, "ref: refs/heads/") {
		return strings.TrimPrefix(line, "ref: refs/heads/")
	}
	if len(line) >= 7 {
		return line[:7]
	}
	return ""
}

// LoadWatermark performs a lightweight DB file stat + aggregate count check
// without walking .trace/ or loading keyframes.
func (s *cliTUIService) LoadWatermark(_ context.Context) (tui.Watermark, error) {
	wm := tui.Watermark{
		Branch: readGitBranchFast(s.root),
	}
	if s.root == "" {
		wm.Uninitialized = true
		return wm, nil
	}
	dbPath := filepath.Join(repo.TraceDir(s.root), "trace.db")
	dbInfo, err := os.Stat(dbPath)
	if os.IsNotExist(err) {
		wm.Uninitialized = true
		wm.DaemonUp = daemon.IsRunning(repo.TraceDir(s.root))
		return wm, nil
	}
	if err != nil {
		return wm, err
	}
	wm.DBModTime = dbInfo.ModTime().UnixNano()
	wm.DBSize = dbInfo.Size()
	if walInfo, walErr := os.Stat(dbPath + "-wal"); walErr == nil {
		wm.WALModTime = walInfo.ModTime().UnixNano()
		wm.WALSize = walInfo.Size()
	}

	e, err := engine.Open(s.root)
	if err != nil {
		return wm, err
	}
	_ = e.DB.QueryRow(`PRAGMA data_version`).Scan(&wm.DataVersion)
	_ = e.DB.QueryRow(`SELECT COALESCE(MAX(seq),0), COUNT(*) FROM keyframes`).Scan(&wm.MaxSeq, &wm.StepCount)
	_ = e.DB.QueryRow(`SELECT COUNT(*) FROM sessions`).Scan(&wm.SessionCount)
	_ = e.DB.QueryRow(`SELECT COUNT(*) FROM sessions WHERE ended_at IS NULL`).Scan(&wm.ActiveAgents)
	_ = e.DB.QueryRow(`SELECT COUNT(*) FROM trail_findings WHERE status='open'`).Scan(&wm.OpenFindings)
	wm.DaemonUp = daemon.IsRunning(repo.TraceDir(s.root))
	if st, err := os.Stat(filepath.Join(repo.TraceDir(s.root), "companions", "status.json")); err == nil {
		wm.CompUpdatedAt = st.ModTime().UnixMilli()
	}
	syncInfo := loadCLISyncInfo(s.root, e)
	wm.PendingSync = syncInfo.Pending
	_ = e.Close()
	// Refresh DB/WAL stat after close so settled checkpoint state stays stable across idle polls.
	if st, statErr := os.Stat(dbPath); statErr == nil {
		wm.DBModTime = st.ModTime().UnixNano()
		wm.DBSize = st.Size()
	}
	if walInfo, walErr := os.Stat(dbPath + "-wal"); walErr == nil {
		wm.WALModTime = walInfo.ModTime().UnixNano()
		wm.WALSize = walInfo.Size()
	} else {
		wm.WALModTime = 0
		wm.WALSize = 0
	}
	return wm, nil
}

func (s *cliTUIService) LoadSnapshot(ctx context.Context, stepLimit int) (tui.Snapshot, error) {
	if stepLimit <= 0 {
		stepLimit = tui.DefaultStepLimit
	}
	snap := tui.Snapshot{
		Branch: readGitBranchFast(s.root),
		Companions: companions.Report{
			Protocol: 1,
			Brain:    companions.State{Status: "not_refreshed"},
			Graph:    companions.State{Status: "not_refreshed"},
		},
	}
	if s.root == "" {
		snap.Uninitialized = true
		snap.SyncInfo = loadCLISyncInfo("", nil)
		return snap, nil
	}
	dbPath := filepath.Join(repo.TraceDir(s.root), "trace.db")
	if _, err := os.Stat(dbPath); os.IsNotExist(err) {
		snap.Uninitialized = true
		snap.SyncInfo = loadCLISyncInfo(s.root, nil)
		return snap, nil
	}

	e, err := engine.Open(s.root)
	if err != nil {
		return snap, err
	}
	defer e.Close()

	steps, hasMore, err := queryStepsBounded(e, stepLimit, 0)
	if err != nil {
		return snap, err
	}
	snap.Steps = steps
	snap.HasMoreSteps = hasMore
	_ = e.DB.QueryRow(`SELECT COUNT(*) FROM sessions`).Scan(&snap.SessionCount)
	_ = e.DB.QueryRow(`SELECT COUNT(*) FROM trail_findings WHERE status='open'`).Scan(&snap.OpenFindings)

	if aRows, aErr := e.DB.Query(`SELECT id, COALESCE(agent,''), COALESCE(worktree,''), COALESCE(started_at,0) FROM sessions WHERE ended_at IS NULL ORDER BY started_at DESC LIMIT 8`); aErr == nil {
		for aRows.Next() {
			var ag tui.ActiveAgent
			if aRows.Scan(&ag.ID, &ag.Agent, &ag.Worktree, &ag.StartedAt) == nil {
				snap.ActiveAgents = append(snap.ActiveAgents, ag)
			}
		}
		aRows.Close()
	}

	if b, rErr := os.ReadFile(filepath.Join(repo.TraceDir(s.root), "companions", "status.json")); rErr == nil {
		_ = json.Unmarshal(b, &snap.Companions)
	}
	snap.SyncInfo = loadCLISyncInfo(s.root, e)
	snap.StatsInfo = loadCLIStatsInfo(s.root, e)
	_ = ctx
	return snap, nil
}

func (s *cliTUIService) LoadSteps(_ context.Context, limit, offset int) ([]tui.Step, bool, error) {
	if s.root == "" {
		return nil, false, nil
	}
	e, err := engine.Open(s.root)
	if err != nil {
		return nil, false, err
	}
	defer e.Close()
	return queryStepsBounded(e, limit, offset)
}

func queryStepsBounded(e *engine.Engine, limit, offset int) ([]tui.Step, bool, error) {
	if limit <= 0 {
		limit = tui.DefaultStepLimit
	}
	rows, err := e.DB.Query(`SELECT k.seq,COALESCE(s.agent,''),COALESCE(t.prompt,''),COALESCE(k.tag,''),COALESCE(k.created_at,0)
		FROM keyframes k LEFT JOIN turns t ON t.id=k.turn_id LEFT JOIN sessions s ON s.id=t.session_id
		ORDER BY k.seq DESC LIMIT ? OFFSET ?`, limit+1, offset)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	red := redact.Redactor{}
	var steps []tui.Step
	for rows.Next() {
		var st tui.Step
		if err := rows.Scan(&st.Seq, &st.Agent, &st.Prompt, &st.Tag, &st.CreatedAt); err != nil {
			return nil, false, err
		}
		st.Agent = red.Text(st.Agent)
		st.Prompt = red.Text(st.Prompt)
		st.Tag = red.Text(st.Tag)
		steps = append(steps, st)
	}
	if err := rows.Err(); err != nil {
		return nil, false, err
	}
	hasMore := false
	if len(steps) > limit {
		hasMore = true
		steps = steps[:limit]
	}
	return steps, hasMore, nil
}

func (s *cliTUIService) LoadStepDetail(_ context.Context, seq int64) (tui.StepDetail, error) {
	e, err := engine.Open(s.root)
	if err != nil {
		return tui.StepDetail{Seq: seq}, err
	}
	defer e.Close()

	var prompt, reasoning, agent, tag, turnID string
	err = e.DB.QueryRow(`SELECT COALESCE(k.turn_id,''),COALESCE(t.prompt,''),COALESCE(t.reasoning,''),COALESCE(s.agent,''),COALESCE(k.tag,'')
		FROM keyframes k LEFT JOIN turns t ON t.id=k.turn_id LEFT JOIN sessions s ON s.id=t.session_id WHERE k.seq=?`, seq).
		Scan(&turnID, &prompt, &reasoning, &agent, &tag)
	if err != nil && err != sql.ErrNoRows {
		return tui.StepDetail{Seq: seq}, err
	}

	current, err := e.ManifestAt(seq)
	if err != nil {
		current = manifest.Manifest{}
	}
	previous := manifest.Manifest{}
	var prevSeq int64
	if err := e.DB.QueryRow("SELECT seq FROM keyframes WHERE seq<? ORDER BY seq DESC LIMIT 1", seq).Scan(&prevSeq); err == nil {
		previous, _ = e.ManifestAt(prevSeq)
	}
	files := restore.Plan(previous, current)
	var diff strings.Builder
	for _, p := range files {
		oldText, _, _ := blobTextLimited(e.Blobs, previous[p].Hash)
		newText, _, _ := blobTextLimited(e.Blobs, current[p].Hash)
		diff.WriteString(unifiedDiff(p, oldText, newText))
	}

	var detail strings.Builder
	fmt.Fprintf(&detail, "Step #%d  ·  %s  ·  %s\n", seq, tui.NonEmpty(agent, "unknown"), tui.NonEmpty(tag, "turn"))
	if strings.TrimSpace(prompt) != "" {
		fmt.Fprintf(&detail, "\nPrompt\n%s\n", strings.TrimSpace(prompt))
	}
	if strings.TrimSpace(reasoning) != "" {
		fmt.Fprintf(&detail, "\nReasoning\n%s\n", tui.Truncate(strings.TrimSpace(reasoning), 600))
	}
	if len(files) > 0 {
		fmt.Fprintf(&detail, "\nFiles (%d)\n", len(files))
		for i, f := range files {
			if i >= 25 {
				fmt.Fprintf(&detail, "  … +%d more\n", len(files)-25)
				break
			}
			fmt.Fprintf(&detail, "  · %s\n", f)
		}
	}

	var msgs strings.Builder
	if turnID != "" {
		if mRows, mErr := e.DB.Query(`SELECT role, COALESCE(content,'') FROM messages WHERE turn_id=? ORDER BY at ASC LIMIT 6`, turnID); mErr == nil {
			for mRows.Next() {
				var role, content string
				if mRows.Scan(&role, &content) == nil && strings.TrimSpace(content) != "" {
					fmt.Fprintf(&msgs, "  [%s] %s\n", role, tui.Truncate(strings.ReplaceAll(strings.TrimSpace(content), "\n", " "), 240))
				}
			}
			mRows.Close()
		}
	}

	red := redact.Redactor{}
	return tui.StepDetail{
		Seq:      seq,
		Detail:   red.Text(detail.String()),
		Diff:     red.Text(diff.String()),
		Files:    files,
		Messages: red.Text(msgs.String()),
	}, nil
}

func (s *cliTUIService) LoadStepDiff(_ context.Context, seq int64) (string, error) {
	e, err := engine.Open(s.root)
	if err != nil {
		return "", err
	}
	defer e.Close()
	current, err := e.ManifestAt(seq)
	if err != nil {
		return "", err
	}
	previous := manifest.Manifest{}
	var prevSeq int64
	if err := e.DB.QueryRow("SELECT seq FROM keyframes WHERE seq<? ORDER BY seq DESC LIMIT 1", seq).Scan(&prevSeq); err == nil {
		previous, _ = e.ManifestAt(prevSeq)
	}
	files := restore.Plan(previous, current)
	var diff strings.Builder
	for _, p := range files {
		oldText, _, _ := blobTextLimited(e.Blobs, previous[p].Hash)
		newText, _, _ := blobTextLimited(e.Blobs, current[p].Hash)
		diff.WriteString(unifiedDiff(p, oldText, newText))
	}
	return (redact.Redactor{}).Text(diff.String()), nil
}

func (s *cliTUIService) LoadRepoFiles(_ context.Context) ([]string, error) {
	if s.root == "" {
		return nil, nil
	}
	isExcluded, exErr := manifest.PathExclusions(s.root)
	if exErr != nil {
		isExcluded = manifest.Excluded
	}
	files := make([]string, 0, 128)
	_ = filepath.WalkDir(s.root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		name := d.Name()
		if d.IsDir() {
			switch name {
			case ".git", ".trace", ".trace-brain", ".trace-graph", "node_modules", "vendor", "dist", "build", ".astro", ".next", "target":
				return filepath.SkipDir
			}
			if rel, rErr := filepath.Rel(s.root, p); rErr == nil && rel != "." && isExcluded(filepath.ToSlash(rel)) {
				return filepath.SkipDir
			}
			return nil
		}
		rel, rErr := filepath.Rel(s.root, p)
		if rErr != nil {
			return nil
		}
		rel = filepath.ToSlash(rel)
		if isExcluded(rel) {
			return nil
		}
		files = append(files, rel)
		if len(files) >= 500 {
			return fs.SkipAll
		}
		return nil
	})
	sort.Strings(files)
	return files, nil
}

func (s *cliTUIService) LoadSessions(ctx context.Context, limit int) ([]*traceotel.SessionNode, error) {
	e, err := engine.Open(s.root)
	if err != nil {
		return nil, err
	}
	defer e.Close()
	return traceotel.BuildSessionTrees(ctx, e.DB.DB, "", limit)
}

func (s *cliTUIService) LoadOplog(ctx context.Context, limit int) ([]oplog.Entry, error) {
	e, err := engine.Open(s.root)
	if err != nil {
		return nil, err
	}
	defer e.Close()
	return oplog.List(ctx, e.DB.DB, limit)
}

func (s *cliTUIService) LoadTrails(_ context.Context) ([]tui.TrailItem, []tui.FindingItem, []tui.EvalItem, error) {
	e, err := engine.Open(s.root)
	if err != nil {
		return nil, nil, nil, err
	}
	defer e.Close()

	red := redact.Redactor{}
	var trails []tui.TrailItem
	if rows, err := e.DB.Query(`SELECT t.id,t.title,t.kind,COALESCE(t.goal,''),COALESCE(t.status,'open'),
		t.base_step,t.head_step,t.created_at,COALESCE(t.updated_at,t.created_at),
		(SELECT COUNT(*) FROM trail_findings f WHERE f.trail_id=t.id AND f.status='open')
		FROM trails t ORDER BY t.created_at DESC LIMIT 100`); err == nil {
		for rows.Next() {
			var it tui.TrailItem
			if rows.Scan(&it.ID, &it.Title, &it.Kind, &it.Goal, &it.Status, &it.BaseStep, &it.HeadStep, &it.CreatedAt, &it.UpdatedAt, &it.OpenFindings) == nil {
				it.Title = red.Text(it.Title)
				it.Goal = red.Text(it.Goal)
				trails = append(trails, it)
			}
		}
		rows.Close()
	}

	var findings []tui.FindingItem
	if rows, err := e.DB.Query(`SELECT trail_id,finding_id,severity,summary,COALESCE(file,''),COALESCE(line,0),status,COALESCE(rule,''),COALESCE(agent,'')
		FROM trail_findings
		ORDER BY
			CASE status WHEN 'open' THEN 0 WHEN 'addressed' THEN 1 ELSE 2 END,
			CASE LOWER(severity) WHEN 'critical' THEN 0 WHEN 'high' THEN 1 WHEN 'medium' THEN 2 WHEN 'low' THEN 3 ELSE 4 END,
			finding_id ASC
		LIMIT 200`); err == nil {
		for rows.Next() {
			var f tui.FindingItem
			if rows.Scan(&f.TrailID, &f.FindingID, &f.Severity, &f.Summary, &f.File, &f.Line, &f.Status, &f.Rule, &f.Agent) == nil {
				f.Summary = red.Text(f.Summary)
				f.File = red.Text(f.File)
				f.Rule = red.Text(f.Rule)
				findings = append(findings, f)
			}
		}
		rows.Close()
	}

	var evals []tui.EvalItem
	if rows, err := e.DB.Query(`SELECT id,trail_id,name,status,exit_code,duration_ms,command,head,required,created_at
		FROM trail_evals ORDER BY created_at DESC LIMIT 100`); err == nil {
		for rows.Next() {
			var ev tui.EvalItem
			var req int
			if rows.Scan(&ev.ID, &ev.TrailID, &ev.Name, &ev.Status, &ev.ExitCode, &ev.DurationMs, &ev.Command, &ev.Head, &req, &ev.CreatedAt) == nil {
				ev.Name = red.Text(ev.Name)
				ev.Command = red.Text(ev.Command)
				ev.Required = req != 0
				evals = append(evals, ev)
			}
		}
		rows.Close()
	}

	return trails, findings, evals, nil
}

func (s *cliTUIService) LoadSystem(_ context.Context) ([]tui.AgentRow, []tui.ConfigSwitch, string, []tui.DoctorCheck, error) {
	home, _ := os.UserHomeDir()
	configured, _ := userstate.ConfiguredAgents()
	known := map[string]bool{}
	for _, name := range configured {
		known[name] = true
	}
	globals := adapters.Globals()
	agentRows := make([]tui.AgentRow, 0, len(globals))
	for _, ag := range globals {
		item, name := ag.Integration(), ag.Name()
		_, canLaunch := ag.(adapters.Launcher)
		agentRows = append(agentRows, tui.AgentRow{
			Name:       name,
			Kind:       item.Kind,
			Detected:   home != "" && item.Detected(home),
			Configured: known[name],
			Paused:     userstate.DisabledFor(name),
			CanLaunch:  canLaunch,
		})
	}

	switchDescs := map[string]string{
		"commit-trailer": "Append Trace-Turn trailers via prepare-commit-msg hook",
		"notes":          "Automatically attach Agent Trace Git notes on commit",
		"notes-intent":   "Include redacted one-line intent summaries in Git notes",
		"session-brief":  "Generate .trace/brief.md handoff summary for next session",
	}
	cfgSwitches := make([]tui.ConfigSwitch, 0, len(switches))
	for _, sw := range switches {
		val := false
		if s.root != "" {
			val = sw.get(s.root)
		}
		cfgSwitches = append(cfgSwitches, tui.ConfigSwitch{
			Key:   sw.key,
			Desc:  switchDescs[sw.key],
			Value: val,
		})
	}
	otlp := ""
	if s.root != "" {
		otlp = traceotel.Endpoint(s.root)
	}

	checks := quickDoctorChecks(s.root)
	return agentRows, cfgSwitches, otlp, checks, nil
}

func quickDoctorChecks(root string) []tui.DoctorCheck {
	var checks []tui.DoctorCheck
	add := func(name string, ok bool, detail string) {
		checks = append(checks, tui.DoctorCheck{Name: name, OK: ok, Detail: detail})
	}
	if root == "" {
		add("git repository", false, "no workspace root")
		return checks
	}
	if _, err := repo.GitDir(root); err != nil {
		add("git repository", false, err.Error())
	} else {
		add("git repository", true, root)
	}
	td := repo.TraceDir(root)
	if info, err := os.Stat(td); err != nil || !info.IsDir() {
		add("trace directory", false, "run /init")
	} else {
		add("trace directory", true, td)
	}
	if _, err := os.Stat(filepath.Join(td, "trace.db")); err != nil {
		add("trace database", false, "missing; run /init")
	} else {
		add("trace database", true, "trace.db present")
	}
	if exPath, err := gitExcludePath(root); err == nil {
		if b, rErr := os.ReadFile(exPath); rErr == nil && strings.Contains(string(b), ".trace/") {
			add(".trace in git exclude", true, "")
		} else {
			add(".trace in git exclude", false, "run /doctor-fix")
		}
	}
	daemonUp := daemon.IsRunning(td)
	add("daemon running", daemonUp, map[bool]string{true: "active", false: "idle (press S in 6 Sync or run /daemon start)"}[daemonUp])
	return checks
}

// SearchUnified runs History, Brain, and Graph searches concurrently!
func (s *cliTUIService) SearchUnified(ctx context.Context, query, filePath string, limit int) ([]tui.UnifiedResult, string, error) {
	if limit <= 0 {
		limit = 12
	}
	e, err := engine.Open(s.root)
	if err != nil {
		return nil, "", fmt.Errorf("repository not initialized yet (%v). Run /init first", err)
	}
	defer e.Close()

	red := redact.Redactor{}
	redactResults := func(in []tui.UnifiedResult) []tui.UnifiedResult {
		for i := range in {
			in[i].Title = red.Text(in[i].Title)
			in[i].Detail = red.Text(in[i].Detail)
			in[i].Path = red.Text(in[i].Path)
			in[i].Symbol = red.Text(in[i].Symbol)
		}
		return in
	}

	// If inspecting a specific @file, use mcpserver.GetContextWithLearned directly.
	if filePath != "" {
		out, err := mcpserver.GetContextWithLearned(ctx, e, mcpserver.ContextInput{
			Path:  filePath,
			Query: query,
			Limit: limit,
		}, companions.LearnedOptions{})
		if err != nil {
			return nil, "", err
		}
		var results []tui.UnifiedResult
		for _, st := range out.Steps {
			results = append(results, tui.UnifiedResult{
				Source: "history",
				Kind:   "turn",
				ID:     strconv.FormatInt(st.Step, 10),
				Title:  fmt.Sprintf("#%d [%s] %s", st.Step, tui.NonEmpty(st.Agent, "agent"), strings.ReplaceAll(st.Prompt, "\n", " ")),
				Step:   st.Step,
			})
		}
		for _, mem := range out.Brain.Memories {
			results = append(results, tui.UnifiedResult{
				Source: "memory",
				Kind:   "memory",
				ID:     mem.ID,
				Title:  fmt.Sprintf("[%s] %s", tui.NonEmpty(mem.Scope, "project"), strings.ReplaceAll(mem.Content, "\n", " ")),
			})
		}
		for _, sym := range out.Graph.Symbols {
			results = append(results, tui.UnifiedResult{
				Source: "code",
				Kind:   sym.Kind,
				ID:     sym.ID,
				Title:  fmt.Sprintf("%s:%d %s %s", sym.File, sym.Line, sym.Kind, sym.Name),
				Path:   sym.File,
				Line:   sym.Line,
				Symbol: sym.Name,
			})
		}
		results = redactResults(results)
		return results, formatUnifiedBody(results), nil
	}

	// Parallel search across History + Brain + Graph!
	var (
		wg       sync.WaitGroup
		histHits []historysearch.Hit
		memSrc   search.Source
		codeSrc  search.Source
	)
	wg.Add(3)
	go func() {
		defer wg.Done()
		histHits, _ = historysearch.Search(e.DB.DB, historysearch.Options{
			Query: query, Limit: limit, Fuzzy: true, Imported: true,
		})
	}()
	go func() {
		defer wg.Done()
		memSrc = search.MemorySource(ctx, s.root, query, limit)
	}()
	go func() {
		defer wg.Done()
		codeSrc = search.CodeSource(ctx, s.root, query, limit)
	}()
	wg.Wait()

	var results []tui.UnifiedResult
	for _, h := range histHits {
		results = append(results, tui.UnifiedResult{
			Source: "history",
			Kind:   "turn",
			ID:     strconv.FormatInt(h.Step, 10),
			Title:  fmt.Sprintf("#%d [%s] %s", h.Step, tui.NonEmpty(h.Agent, "agent"), strings.ReplaceAll(h.Prompt, "\n", " ")),
			Detail: h.Snippet,
			Step:   h.Step,
		})
	}
	for _, r := range memSrc.Results {
		results = append(results, tui.UnifiedResult{
			Source: "memory",
			Kind:   r.Kind,
			ID:     r.ID,
			Title:  strings.ReplaceAll(r.Text, "\n", " "),
		})
	}
	for _, r := range codeSrc.Results {
		loc := r.Path
		if loc != "" && r.Line > 0 {
			loc = fmt.Sprintf("%s:%d", r.Path, r.Line)
		}
		title := strings.TrimSpace(loc + " " + r.Kind + " " + r.Text)
		results = append(results, tui.UnifiedResult{
			Source: "code",
			Kind:   r.Kind,
			ID:     r.ID,
			Title:  title,
			Path:   r.Path,
			Line:   r.Line,
			Symbol: r.Text,
		})
	}
	results = redactResults(results)
	return results, formatUnifiedBody(results), nil
}

func formatUnifiedBody(results []tui.UnifiedResult) string {
	if len(results) == 0 {
		return "No matching steps, memories, or symbols found. Try /refresh to update Brain & Graph."
	}
	var b strings.Builder
	for _, r := range results {
		fmt.Fprintf(&b, "  [%-7s] %s\n", r.Source, r.Title)
	}
	return strings.TrimRight(b.String(), "\n")
}

func (s *cliTUIService) QueryBrain(ctx context.Context, query string, limit int) (companions.MemoryContext, error) {
	e, err := engine.Open(s.root)
	if err != nil {
		return companions.MemoryContext{}, err
	}
	defer e.Close()
	out, err := mcpserver.GetContextWithLearned(ctx, e, mcpserver.ContextInput{Query: query, Limit: limit}, companions.LearnedOptions{})
	if err != nil {
		return companions.MemoryContext{}, err
	}
	red := redact.Redactor{}
	for i := range out.Brain.Memories {
		out.Brain.Memories[i].Content = red.Text(out.Brain.Memories[i].Content)
		out.Brain.Memories[i].Scope = red.Text(out.Brain.Memories[i].Scope)
		out.Brain.Memories[i].Source = red.Text(out.Brain.Memories[i].Source)
	}
	return out.Brain, nil
}

func (s *cliTUIService) QueryGraph(ctx context.Context, query string, limit int) (companions.CodeContext, error) {
	e, err := engine.Open(s.root)
	if err != nil {
		return companions.CodeContext{}, err
	}
	defer e.Close()
	out, err := mcpserver.GetContextWithLearned(ctx, e, mcpserver.ContextInput{Query: query, Limit: limit}, companions.LearnedOptions{})
	if err != nil {
		return companions.CodeContext{}, err
	}
	return out.Graph, nil
}

func (s *cliTUIService) PreviewRewind(_ context.Context, seq int64, codeOnly, undo bool) (tui.RewindPreview, error) {
	e, err := engine.Open(s.root)
	if err != nil {
		return tui.RewindPreview{}, err
	}
	defer e.Close()

	approval := &engine.RewindApproval{}
	var files []string
	var operation engine.RewindUndo
	if undo {
		operation, _, files, err = e.UndoRewindApproved(seq, true, approval)
		seq = operation.Step
	} else {
		_, files, err = e.RewindApproved(seq, "", true, approval)
	}
	if err != nil {
		return tui.RewindPreview{}, err
	}
	var b strings.Builder
	if undo {
		if operation.Pending {
			fmt.Fprintf(&b, "Undo interrupted rewind at safety step #%d\n", seq)
		} else {
			fmt.Fprintf(&b, "Undo rewind at safety step #%d\n", seq)
		}
	} else {
		fmt.Fprintf(&b, "Rewind Dry-Run Preview to Step #%d\n", seq)
	}
	if codeOnly {
		b.WriteString("Code-only rewind (--code-only · conversation context preserved)\n")
	}
	planID := ""
	if len(files) == 0 {
		b.WriteString("No working-tree files need to change.\n")
	} else {
		planID = approval.ID
		fmt.Fprintf(&b, "\nFiles affected (%d)\n", len(files))
		for _, f := range files {
			fmt.Fprintf(&b, "  %q\n", f)
		}
	}
	return tui.RewindPreview{
		Seq:      seq,
		CodeOnly: codeOnly,
		Undo:     undo,
		PlanID:   planID,
		Files:    files,
		Text:     b.String(),
	}, nil
}

func (s *cliTUIService) LookupWhy(_ context.Context, position string) (string, error) {
	jsonOutput := false
	root := s.root
	cmd := whyCommand(&root, &jsonOutput)
	cmd.SetArgs([]string{"--messages", "--", position})
	cmd.SilenceErrors = true
	cmd.SilenceUsage = true
	var out bytes.Buffer
	cmd.SetOut(&out)
	if err := cmd.Execute(); err != nil {
		return "", err
	}
	return (redact.Redactor{}).Text(out.String()), nil
}

func (s *cliTUIService) ToggleConfig(ctx context.Context, key string, on bool) error {
	sw, err := findSwitch(key)
	if err != nil {
		return err
	}
	prev := sw.get(s.root)
	if err := sw.set(s.root, on); err != nil {
		return err
	}
	if prev != on {
		if e, err := engine.Open(s.root); err == nil {
			defer e.Close()
			_, _ = oplog.Record(ctx, e.DB.DB, oplog.Input{
				Command:    "config set " + key,
				Kind:       "config",
				Summary:    key + " " + onOff(prev) + " -> " + onOff(on),
				Reversible: true,
				Recipe:     oplog.Recipe{Type: oplog.RecipeConfig, Key: key, Before: onOff(prev)},
			})
		}
	}
	return nil
}

func (s *cliTUIService) SetOTLPEndpoint(ctx context.Context, val string) error {
	prev := traceotel.Endpoint(s.root)
	if err := traceotel.SetEndpoint(s.root, val); err != nil {
		return err
	}
	next := traceotel.Endpoint(s.root)
	if prev != next {
		if e, err := engine.Open(s.root); err == nil {
			defer e.Close()
			_, _ = oplog.Record(ctx, e.DB.DB, oplog.Input{
				Command:    "config set otlp-endpoint",
				Kind:       "config",
				Summary:    "otlp-endpoint " + tui.NonEmpty(prev, "off") + " -> " + tui.NonEmpty(next, "off"),
				Reversible: true,
				Recipe:     oplog.Recipe{Type: oplog.RecipeConfig, Key: "otlp-endpoint", Before: tui.NonEmpty(prev, "off")},
			})
		}
	}
	return nil
}

func (s *cliTUIService) ToggleAgent(ctx context.Context, name string, enable bool) error {
	if !enable {
		return userstate.SetAgentDisabled(name, true)
	}
	if err := userstate.SetAgentDisabled(name, false); err != nil {
		return err
	}
	res := s.runner.RunBinary(ctx, s.root, "", []string{"enable", "--agent", name})
	if res.IsErr {
		return fmt.Errorf("%s", res.Output)
	}
	return nil
}

func (s *cliTUIService) UpdateFindingStatus(ctx context.Context, trailID, findingID, status string) error {
	switch status {
	case "resolved", "dismissed":
	case "addressed":
		return fmt.Errorf("cannot mark finding addressed directly; run `trace trail finding address %s %s --review REPORT.json` after a confirming follow-up review", trailID, findingID)
	default:
		return fmt.Errorf("invalid finding status %q (inline triage supports resolved or dismissed)", status)
	}
	e, err := engine.Open(s.root)
	if err != nil {
		return err
	}
	defer e.Close()
	tx, err := e.DB.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	key := map[string]any{"trail_id": trailID, "finding_id": findingID}
	beforeFinding, err := oplog.SnapshotRow(ctx, tx, "trail_findings", key)
	if err != nil {
		return err
	}
	if !beforeFinding.Exists {
		return fmt.Errorf("finding %s not found in trail %s", findingID, trailID)
	}
	beforeStatus := snapshotStringColumn(beforeFinding, "status")
	if beforeStatus == status {
		return nil
	}
	trailKey := map[string]any{"id": trailID}
	beforeTrail, err := oplog.SnapshotRow(ctx, tx, "trails", trailKey)
	if err != nil {
		return err
	}
	if _, err := tx.Exec("UPDATE trail_findings SET status=? WHERE trail_id=? AND finding_id=?", status, trailID, findingID); err != nil {
		return err
	}
	if _, err := tx.Exec("UPDATE trails SET updated_at=? WHERE id=?", time.Now().UnixMilli(), trailID); err != nil {
		return err
	}
	afterFinding, err := oplog.SnapshotRow(ctx, tx, "trail_findings", key)
	if err != nil {
		return err
	}
	afterTrail, err := oplog.SnapshotRow(ctx, tx, "trails", trailKey)
	if err != nil {
		return err
	}
	action := "resolve"
	if status == "dismissed" {
		action = "dismiss"
	}
	changes := []oplog.RowChange{
		oplog.Change("trail_findings", []string{"trail_id", "finding_id"}, beforeFinding, afterFinding),
	}
	if beforeTrail.Exists || afterTrail.Exists {
		changes = append(changes, oplog.Change("trails", []string{"id"}, beforeTrail, afterTrail))
	}
	if err := recordChanges(ctx, tx, "trail finding "+action, "finding "+findingID+" in "+trailID+": "+beforeStatus+" -> "+status, changes); err != nil {
		return err
	}
	return tx.Commit()
}

func snapshotStringColumn(snap oplog.Snapshot, col string) string {
	for i, name := range snap.Columns {
		if name == col && i < len(snap.Values) {
			switch v := snap.Values[i].(type) {
			case string:
				return v
			case []byte:
				return string(v)
			}
		}
	}
	return ""
}

func (s *cliTUIService) CopyToClipboard(text string) error {
	if isCharDevice(os.Stdout) {
		_, err := osc52.New(text).WriteTo(os.Stdout)
		return err
	}
	return nil
}

func (s *cliTUIService) InteractiveExec(args ...string) tea.Cmd {
	exe, err := os.Executable()
	if err != nil {
		exe = "trace"
	}
	full := []string{}
	if s.root != "" {
		full = append(full, "--repo", s.root)
	}
	full = append(full, args...)
	c := exec.Command(exe, full...)
	if s.root != "" {
		c.Dir = s.root
	}
	label := "trace " + strings.Join(args, " ")
	return tea.ExecProcess(c, func(err error) tea.Msg {
		return tui.ExecDoneMsg{Label: label, Err: err}
	})
}

func loadCLISyncInfo(root string, e *engine.Engine) tui.SyncInfo {
	info := tui.SyncInfo{Paused: userstate.Disabled()}
	if root != "" {
		info.DaemonUp = daemon.IsRunning(repo.TraceDir(root))
	}
	var cfg syncclient.Config
	var err error
	if root != "" {
		cfg, err = readSyncConfig(root)
	} else {
		err = os.ErrNotExist
	}
	if err != nil {
		if path, pErr := userstate.Path("device.json"); pErr == nil {
			if data, rErr := os.ReadFile(path); rErr == nil && json.Unmarshal(data, &cfg) == nil && cfg.Endpoint != "" {
				err = nil
			}
		}
	}
	if err != nil {
		return info
	}
	info.Configured = true
	info.Endpoint = cfg.Endpoint
	info.Remote = cfg.Remote
	info.Mode = cfg.Mode
	info.Device = cfg.Device
	info.AutoSync = cfg.AutoSync && !info.Paused
	info.ExpiresAt = savedConnectionExpiry(cfg)
	info.Expired = info.ExpiresAt > 0 && info.ExpiresAt <= time.Now().UnixMilli()

	if root == "" || e == nil {
		return info
	}
	if h, hErr := syncclient.ReadHealth(repo.TraceDir(root)); hErr == nil && h.ConnectionID == cfg.ConnectionID {
		info.Health = h
	}
	var state syncclient.State
	if data, rErr := os.ReadFile(filepath.Join(repo.TraceDir(root), "sync-state.json")); rErr == nil {
		_ = json.Unmarshal(data, &state)
	}
	expected := cfg.Endpoint + "|" + cfg.Remote + "|" + cfg.Mode + "|v2"
	if cfg.Mode == "personal" {
		expected += "|" + cfg.ConnectionID
	}
	if state.Target != expected {
		state.Cursors = nil
	}
	for _, table := range []string{"sessions", "turns", "keyframes", "ops", "commits", "messages", "comments", "trails", "sync_updates", "context_snapshots"} {
		if table == "context_snapshots" && cfg.Mode != "personal" {
			continue
		}
		query := "SELECT count(*) FROM " + table + " WHERE id>?"
		args := []any{state.Cursors[table]}
		if table == "commits" {
			query = "SELECT count(*) FROM commits"
			args = nil
			if state.Cursors[table] != "" {
				if at, sha, ok := strings.Cut(state.Cursors[table], ":"); ok {
					if millis, pErr := strconv.ParseInt(at, 10, 64); pErr == nil {
						query += " WHERE (at,sha)>(?,?)"
						args = []any{millis, sha}
					}
				}
			}
		}
		var count int64
		if qErr := e.DB.QueryRow(query, args...).Scan(&count); qErr == nil {
			info.Pending += count
		}
	}
	return info
}

func loadCLIStatsInfo(root string, e *engine.Engine) tui.StatsInfo {
	var st tui.StatsInfo
	if e == nil {
		return st
	}
	_ = e.DB.QueryRow("SELECT COUNT(*) FROM turns").Scan(&st.Turns)
	_ = e.DB.QueryRow("SELECT COUNT(*) FROM ops").Scan(&st.Ops)
	_ = e.DB.QueryRow(`SELECT COALESCE(SUM(tokens_in),0),COALESCE(SUM(tokens_out),0),
		COALESCE(SUM(cache_read_tokens),0),COALESCE(SUM(cache_write_tokens),0),
		COALESCE(SUM(reasoning_tokens),0),COALESCE(SUM(cost_usd),0) FROM turns`).
		Scan(&st.TokensIn, &st.TokensOut, &st.CacheReadTokens, &st.CacheWriteTokens, &st.ReasoningTokens, &st.CostUSD)
	if attr, err := attribution.SummarizeLocal(e.DB.DB); err == nil && attr != nil {
		by := make([]tui.AgentAttr, 0, len(attr.ByAgent))
		for _, ag := range attr.ByAgent {
			by = append(by, tui.AgentAttr{
				Agent:        ag.Agent,
				Sessions:     ag.Sessions,
				Turns:        ag.Turns,
				Ops:          ag.Ops,
				FilesTouched: ag.FilesTouched,
				TokensIn:     ag.TokensIn,
				TokensOut:    ag.TokensOut,
			})
		}
		st.Attribution = &tui.Attribution{
			AttributedOps:   attr.AttributedOps,
			UnattributedOps: attr.UnattributedOps,
			AgentFiles:      attr.AgentFiles,
			TotalFiles:      attr.TotalFiles,
			AIPercent:       attr.AIPercent,
			ByAgent:         by,
		}
	}
	// Fast bounded size estimate on snapshot reload (never runs on unchanged 5s watermark ticks).
	td := repo.TraceDir(root)
	for _, name := range []string{"trace.db", "trace.db-wal", "trace.db-shm"} {
		if info, err := os.Stat(filepath.Join(td, name)); err == nil && !info.IsDir() {
			st.StorageBytes += info.Size()
		}
	}
	_ = filepath.WalkDir(filepath.Join(td, "objects"), func(_ string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if info, iErr := d.Info(); iErr == nil {
			st.StorageBytes += info.Size()
		}
		return nil
	})
	return st
}
