package main

import (
	"context"
	"errors"
	"slices"
	"sync"

	"github.com/UseTrace-SI/trace-desktop/internal/inspect"
	wr "github.com/wailsapp/wails/v2/pkg/runtime"
)

// Only these fixed actions are bound to the embedded application. The
// native folder chooser owns the selection. No URLs, scripts or arbitrary
// command arguments are accepted from the renderer.
type App struct {
	ctx                context.Context
	tools              string
	initial            string
	focus              *inspect.Location
	review             bool
	mu                 sync.Mutex
	project, selection int
	active             *inspect.Session
	view               *inspect.View
	decisions          decisionWindow
	cancel             context.CancelFunc
	activeCancel       context.CancelFunc
}

type Workspace struct {
	ID      int               `json:"id"`
	Project inspect.Project   `json:"project"`
	Focus   *inspect.Location `json:"focus,omitempty"`
}
type Page struct {
	ID     int            `json:"id"`
	Source inspect.Source `json:"source"`
}

var errChanged = errors.New("the selection changed. Refresh the open file")

// ReviewOnly is fixed for the lifetime of this process. A native menu
// selection or a renderer request must never override the launch flag.
func (a *App) ReviewOnly() bool { return a.review }

func (a *App) Start() (*Workspace, error) {
	a.mu.Lock()
	path, focus := a.initial, a.focus
	a.initial, a.focus = "", nil
	a.mu.Unlock()
	if path == "" {
		return nil, nil
	}
	ws, err := a.load(path, a.review)
	if err == nil {
		ws.Focus = focus
	}
	return ws, err
}
func (a *App) Choose(review bool) (*Workspace, error) {
	dir, err := wr.OpenDirectoryDialog(a.ctx, wr.OpenDialogOptions{Title: "Choose a Git repository"})
	if err != nil {
		return nil, errors.New("could not open the folder chooser")
	}
	if dir == "" {
		return nil, nil
	}
	return a.load(dir, review)
}
func (a *App) Reload(id int, review bool) (*Workspace, error) {
	s, _, err := a.current(id, 0)
	if err != nil {
		return nil, err
	}
	return a.load(s.Root(), review)
}

// A failed replacement leaves the last workspace intact. Late replies
// from superseded workspaces cannot attach to the new repository.
func (a *App) load(dir string, review bool) (*Workspace, error) {
	a.mu.Lock()
	if a.cancel != nil {
		a.cancel()
	}
	ctx, cancel := context.WithCancel(a.ctx)
	a.cancel = cancel
	a.mu.Unlock()
	next, err := inspect.Open(ctx, dir, a.tools, a.review || review)
	if err != nil {
		cancel()
		return nil, err
	}
	a.mu.Lock()
	if ctx.Err() != nil {
		a.mu.Unlock()
		next.Close()
		return nil, errChanged
	}
	old, release := a.active, a.activeCancel
	a.cancel = nil
	a.activeCancel = cancel
	a.active = next
	a.project++
	a.view = nil
	a.clearDecisions()
	res := &Workspace{ID: a.project, Project: next.Project()}
	a.mu.Unlock()
	if old != nil {
		release()
		old.Close()
	}
	return res, nil
}
func (a *App) Close() {
	a.mu.Lock()
	if a.cancel != nil {
		a.cancel()
		a.cancel = nil
	}
	old, release := a.active, a.activeCancel
	a.activeCancel = nil
	a.active = nil
	a.view = nil
	a.clearDecisions()
	a.project++
	a.mu.Unlock()
	if old != nil {
		release()
		old.Close()
	}
}
func (a *App) Read(id int, path string, line int) (Page, error) {
	a.mu.Lock()
	if id != a.project || a.active == nil {
		a.mu.Unlock()
		return Page{}, errChanged
	}
	s := a.active
	a.selection++
	index := a.selection
	a.view = nil
	a.clearDecisions()
	a.mu.Unlock()
	src, v, err := s.Read(path, line)
	if err != nil {
		return Page{}, err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if s != a.active || index != a.selection {
		return Page{}, errChanged
	}
	a.view = v
	return Page{ID: index, Source: src}, nil
}

func (a *App) current(project, selection int) (*inspect.Session, *inspect.View, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.currentLocked(project, selection)
}

func (a *App) currentLocked(project, selection int) (*inspect.Session, *inspect.View, error) {
	if a.project != project || a.active == nil || selection != 0 && (a.selection != selection || a.view == nil) {
		return nil, nil, errChanged
	}
	if selection == 0 {
		return a.active, nil, nil
	}
	return a.active, a.view, nil
}
func (a *App) Preview(id, page int, step int64) (inspect.Preview, error) {
	s, v, err := a.current(id, page)
	if err != nil {
		return inspect.Preview{}, err
	}
	return s.Preview(v, step)
}
func (a *App) Handoff(id, page int, step int64) (inspect.Brief, error) {
	s, v, err := a.current(id, page)
	if err != nil {
		return inspect.Brief{}, err
	}
	return s.Brief(v, step)
}
func (a *App) Impact(id, page, line int) (inspect.Impact, error) {
	s, v, err := a.current(id, page)
	if err != nil {
		return inspect.Impact{}, err
	}
	return s.Impact(v, line)
}
func (a *App) Memory(id int, query string) (inspect.Recall, error) {
	s, _, err := a.current(id, 0)
	if err != nil {
		return inspect.Recall{}, err
	}
	return s.Memory(query)
}

// Hold only the last native comparison page. A file or project change, a
// new review, or a refresh invalidates the old selection.
type decisionWindow struct {
	id, page, days, offset int
	items                  []inspect.MemoryPair
}

// Caller holds a.mu.
func (a *App) clearDecisions() {
	a.decisions = decisionWindow{id: a.decisions.id + 1}
}

func (a *App) ReviewMemory(id, page, days, offset int) (inspect.MemoryReview, error) {
	a.mu.Lock()
	s, view, err := a.currentLocked(id, page)
	if err != nil {
		a.mu.Unlock()
		return inspect.MemoryReview{}, err
	}
	a.clearDecisions()
	ticket := a.decisions.id
	a.mu.Unlock()
	review, err := s.ReviewMemory(view, days, offset)
	if err != nil {
		return inspect.MemoryReview{}, err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.active != s || a.decisions.id != ticket {
		return inspect.MemoryReview{}, errChanged
	}
	a.decisions = decisionWindow{id: ticket, page: page, days: days, offset: offset, items: slices.Clone(review.Items)}
	review.ReviewID = ticket
	return review, nil
}

func (a *App) CheckDecision(id, page, review, index, line int) (inspect.DecisionLine, error) {
	a.mu.Lock()
	s, v, err := a.currentLocked(id, page)
	snapshot := a.decisions
	a.mu.Unlock()
	if err != nil || v == nil || snapshot.id != review || (snapshot.page != 0 && snapshot.page != page) ||
		index < 0 || index >= len(snapshot.items) {
		return inspect.DecisionLine{}, errChanged
	}
	result, err := s.CheckDecision(v, line, inspect.DecisionCheck{Pair: snapshot.items[index],
		FileScope: snapshot.page != 0, Days: snapshot.days, Offset: snapshot.offset, Index: index})
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.active != s || a.view != v || a.decisions.id != review {
		return inspect.DecisionLine{}, errChanged
	}
	return result, err
}

// Find returns line numbers only. Recheck the selection after the HTTP
// request, since another project may have replaced it while we waited.
func (a *App) Find(id, page int, query string, matchCase bool) ([]int, error) {
	s, v, err := a.current(id, page)
	if err != nil || v == nil {
		return nil, errChanged
	}
	numbers, err := s.Find(v, query, matchCase)
	if err != nil {
		return nil, err
	}
	if _, _, err := a.current(id, page); err != nil {
		return nil, err
	}
	return numbers, nil
}

// A failed jump keeps the old selection valid, including revert previews.
func (a *App) ReadMatch(id, page, line int) (Page, error) {
	s, v, err := a.current(id, page)
	if err != nil || v == nil {
		return Page{}, errChanged
	}
	source, next, err := s.ReadMatch(v, line)
	if err != nil {
		return Page{}, err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if s != a.active || a.view != v || a.selection != page {
		return Page{}, errChanged
	}
	a.selection++
	a.view = next
	a.clearDecisions()
	return Page{ID: a.selection, Source: source}, nil
}
