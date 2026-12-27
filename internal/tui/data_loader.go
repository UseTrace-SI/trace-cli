package tui

import (
	"context"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

const (
	// DefaultStepLimit bounds initial keyframe loads so large repos open instantaneously.
	DefaultStepLimit = 200
	// TickInterval drives smooth spinner animation.
	TickInterval = 120 * time.Millisecond
	// PollEveryTicks checks the lightweight watermark roughly every 5 seconds.
	PollEveryTicks = 42
)

// WatermarkChanged reports whether any tracked repository/SQLite/companion/daemon
// watermark field has changed since the last full snapshot load.
func WatermarkChanged(prev, next Watermark) bool {
	return prev != next
}

// tickCmd schedules the next periodic tick.
func tickCmd() tea.Cmd {
	return tea.Tick(TickInterval, func(t time.Time) tea.Msg {
		return TickMsg(t)
	})
}

// loadSnapshotCmd runs either an unconditional full snapshot (force=true) or an
// incremental watermark poll (force=false) that skips heavy queries when nothing changed.
func loadSnapshotCmd(svc Service, reqID uint64, prev Watermark, stepLimit int, background, force bool) tea.Cmd {
	if svc == nil {
		return nil
	}
	if stepLimit <= 0 {
		stepLimit = DefaultStepLimit
	}
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		wm, err := svc.LoadWatermark(ctx)
		if err != nil {
			return SnapshotMsg{ReqID: reqID, Background: background, Err: err}
		}
		if !force && !WatermarkChanged(prev, wm) {
			return SnapshotMsg{
				ReqID:      reqID,
				Background: background,
				Changed:    false,
				Watermark:  wm,
			}
		}
		snap, err := svc.LoadSnapshot(ctx, stepLimit)
		if err != nil {
			return SnapshotMsg{ReqID: reqID, Background: background, Watermark: wm, Err: err}
		}
		return SnapshotMsg{
			ReqID:      reqID,
			Background: background,
			Changed:    true,
			Watermark:  wm,
			Snapshot:   snap,
		}
	}
}

func loadMoreStepsCmd(svc Service, reqID uint64, limit, offset int) tea.Cmd {
	if svc == nil {
		return nil
	}
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		steps, hasMore, err := svc.LoadSteps(ctx, limit, offset)
		return MoreStepsMsg{ReqID: reqID, Steps: steps, HasMore: hasMore, Err: err}
	}
}

func loadRepoFilesCmd(svc Service, reqID uint64) tea.Cmd {
	if svc == nil {
		return nil
	}
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		files, _ := svc.LoadRepoFiles(ctx)
		return RepoFilesMsg{ReqID: reqID, Files: files}
	}
}

func loadStepDetailCmd(svc Service, reqID uint64, seq int64) tea.Cmd {
	if svc == nil {
		return nil
	}
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		detail, err := svc.LoadStepDetail(ctx, seq)
		return StepDetailMsg{ReqID: reqID, Seq: seq, Detail: detail, Err: err}
	}
}

func loadFullDiffCmd(svc Service, reqID uint64, seq int64) tea.Cmd {
	if svc == nil {
		return nil
	}
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		text, err := svc.LoadStepDiff(ctx, seq)
		return FullDiffMsg{ReqID: reqID, Seq: seq, Text: text, Err: err}
	}
}

func loadRewindPreviewCmd(svc Service, reqID uint64, seq int64, codeOnly, undo bool) tea.Cmd {
	if svc == nil {
		return nil
	}
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		preview, err := svc.PreviewRewind(ctx, seq, codeOnly, undo)
		return RewindPreviewMsg{
			ReqID:    reqID,
			Seq:      seq,
			CodeOnly: codeOnly,
			Undo:     undo,
			Preview:  preview,
			Err:      err,
		}
	}
}

func loadWhyCmd(svc Service, reqID uint64, pos string, intoHub bool) tea.Cmd {
	if svc == nil {
		return nil
	}
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		text, err := svc.LookupWhy(ctx, pos)
		return WhyResultMsg{ReqID: reqID, Position: pos, Text: text, IntoHub: intoHub, Err: err}
	}
}

func loadSessionsCmd(svc Service, reqID uint64) tea.Cmd {
	if svc == nil {
		return nil
	}
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		trees, err := svc.LoadSessions(ctx, 50)
		return SessionsLoadedMsg{ReqID: reqID, Trees: trees, Err: err}
	}
}

func loadOplogCmd(svc Service, reqID uint64) tea.Cmd {
	if svc == nil {
		return nil
	}
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		entries, err := svc.LoadOplog(ctx, 50)
		return OplogLoadedMsg{ReqID: reqID, Entries: entries, Err: err}
	}
}

func loadTrailsCmd(svc Service, reqID uint64) tea.Cmd {
	if svc == nil {
		return nil
	}
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		trails, findings, evals, err := svc.LoadTrails(ctx)
		return TrailsLoadedMsg{ReqID: reqID, Trails: trails, Findings: findings, Evals: evals, Err: err}
	}
}

func loadSystemCmd(svc Service, reqID uint64) tea.Cmd {
	if svc == nil {
		return nil
	}
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		agents, switches, otlp, checks, err := svc.LoadSystem(ctx)
		notesOn := false
		for _, sw := range switches {
			if sw.Key == "notes" {
				notesOn = sw.Value
			}
		}
		return SystemLoadedMsg{
			ReqID:        reqID,
			Agents:       agents,
			Switches:     switches,
			OTLPEndpoint: otlp,
			Doctor:       checks,
			NotesEnabled: notesOn,
			Err:          err,
		}
	}
}

func loadBrainCmd(svc Service, reqID uint64, query string) tea.Cmd {
	if svc == nil {
		return nil
	}
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		out, err := svc.QueryBrain(ctx, query, 30)
		return BrainContextMsg{ReqID: reqID, Ctx: out, Err: err}
	}
}

func loadGraphCmd(svc Service, reqID uint64, query string) tea.Cmd {
	if svc == nil {
		return nil
	}
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		out, err := svc.QueryGraph(ctx, query, 40)
		return GraphContextMsg{ReqID: reqID, Ctx: out, Err: err}
	}
}

func searchUnifiedCmd(svc Service, reqID uint64, query, filePath string) tea.Cmd {
	if svc == nil {
		return nil
	}
	return func() tea.Msg {
		start := time.Now()
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		defer cancel()
		results, notice, err := svc.SearchUnified(ctx, query, filePath, 15)
		elapsed := time.Since(start).Milliseconds()
		var histN, memN, codeN int
		for _, r := range results {
			switch r.Source {
			case "history":
				histN++
			case "memory":
				memN++
			case "code":
				codeN++
			}
		}
		meta := formatSearchMeta(histN, memN, codeN, elapsed)
		return SearchResultsMsg{
			ReqID:    reqID,
			Query:    query,
			FilePath: filePath,
			Results:  results,
			Notice:   notice,
			Meta:     meta,
			Err:      err,
		}
	}
}

func probeCompanionCapsCmd(svc Service, reqID uint64) tea.Cmd {
	if svc == nil || svc.Runner() == nil {
		return nil
	}
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		runner := svc.Runner()
		root := svc.RepoRoot()
		brainOK, brainTools := runner.ProbeCapabilities(ctx, root, "trace-brain")
		graphOK, graphTools := runner.ProbeCapabilities(ctx, root, "trace-graph")
		return CompanionCapsMsg{
			ReqID:          reqID,
			BrainInstalled: brainOK,
			GraphInstalled: graphOK,
			BrainTools:     brainTools,
			GraphTools:     graphTools,
		}
	}
}
