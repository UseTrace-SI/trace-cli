package main

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
)

func TestSearchAcrossPages(t *testing.T) {
	base, tools := os.Getenv("TRACE_DESKTOP_FIXTURE"), os.Getenv("TRACE_DESKTOP_TOOLS")
	if base == "" || tools == "" {
		t.Skip("use make integration for the local fixture")
	}
	for _, repo := range []string{"parcel-service", "notes-only"} {
		t.Run(repo, func(t *testing.T) {
			a := &App{ctx: t.Context(), initial: filepath.Join(base, repo), tools: tools}
			t.Cleanup(a.Close)
			ws, err := a.Start()
			if err != nil || ws.Project.Review != (repo == "notes-only") {
				t.Fatalf("could not open fixture: %v", err)
			}
			page, err := a.Read(ws.ID, "test/delivery.test.ts", 1)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := a.ReviewMemory(ws.ID+1, 0, 0, 0); !errors.Is(err, errChanged) {
				t.Fatalf("stale workspace accepted %v", err)
			}
			if _, err := a.ReviewMemory(ws.ID, page.ID+1, 0, 0); !errors.Is(err, errChanged) {
				t.Fatalf("stale page accepted %v", err)
			}
			review, err := a.ReviewMemory(ws.ID, 0, 30, 0)
			if ws.Project.Review && err == nil || !ws.Project.Review && (err != nil || review.Total != 4) {
				t.Fatalf("unexpected review %v %v", review, err)
			}
			matches, err := a.Find(ws.ID, page.ID, "HOLDOFF", false)
			if err != nil || len(matches) != 3 || matches[0] > 100 || matches[2] <= 200 || matches[1]-matches[0] != 100 || matches[2]-matches[1] != 100 {
				t.Fatalf("search across pages: %v %v", matches, err)
			}
			for _, line := range []int{matches[2], matches[0], matches[1]} {
				page, err = a.ReadMatch(ws.ID, page.ID, line)
				if err != nil {
					t.Fatal(err)
				}
				row := page.Source.Lines[(line-1)%100]
				if row.Number != line || !strings.Contains(row.Text, "holdoff") || ws.Project.Review && (row.Request != "" || row.Step != 0) {
					t.Fatalf("incorrect line at %d", line)
				}
				again, err := a.Find(ws.ID, page.ID, "holdoff", true)
				if err != nil || !slices.Equal(matches, again) {
					t.Fatalf("search on another page changed: %v %v", again, err)
				}
			}
		})
	}
}

func TestEmptyWindow(t *testing.T) {
	a := &App{ctx: t.Context()}
	if ws, err := a.Start(); ws != nil || err != nil {
		t.Fatal("unexpected initial project")
	}
	a.Close()
	if _, err := a.Read(0, "a", 1); !errors.Is(err, errChanged) {
		t.Fatal(err)
	}
	if _, err := a.Memory(0, "x"); !errors.Is(err, errChanged) {
		t.Fatal(err)
	}
	if _, err := a.Reload(0, true); !errors.Is(err, errChanged) {
		t.Fatal(err)
	}
}

func TestReviewOnlyWindow(t *testing.T) {
	base, tools := os.Getenv("TRACE_DESKTOP_FIXTURE"), os.Getenv("TRACE_DESKTOP_TOOLS")
	if base == "" || tools == "" {
		t.Skip("use make integration for the local fixture")
	}
	a := &App{ctx: t.Context(), tools: tools, review: true}
	t.Cleanup(a.Close)
	if !a.ReviewOnly() {
		t.Fatal("flag missing from window")
	}
	if first, err := a.Start(); err != nil || first != nil {
		t.Fatalf("expected folder chooser on startup, got %v, %v", first, err)
	}
	ws, err := a.load(filepath.Join(base, "parcel-service"), false)
	if err != nil || !ws.Project.Review {
		t.Fatalf("initial open did not preserve review mode: %v", err)
	}
	next, err := a.Reload(ws.ID, false)
	if err != nil || !next.Project.Review {
		t.Fatalf("reload did not preserve review mode: %v", err)
	}
	if _, err := a.Memory(next.ID, "retry"); err == nil {
		t.Fatal("private memory available in review mode")
	}
}

func TestWindowLifecycle(t *testing.T) {
	base, tools := os.Getenv("TRACE_DESKTOP_FIXTURE"), os.Getenv("TRACE_DESKTOP_TOOLS")
	if base == "" || tools == "" {
		t.Skip("use make integration for the local fixture")
	}
	a := &App{ctx: t.Context(), initial: filepath.Join(base, "parcel-service"), tools: tools}
	t.Cleanup(a.Close)
	ws, err := a.Start()
	if err != nil {
		t.Fatal(err)
	}
	page, err := a.Read(ws.ID, "src/delivery.ts", 8)
	if err != nil {
		t.Fatal(err)
	}
	if lines, err := a.Find(ws.ID, page.ID, "delay", false); err != nil || len(lines) < 2 {
		t.Fatalf("window search: %v %v", lines, err)
	}
	if _, err := a.Find(ws.ID, 0, "x", false); !errors.Is(err, errChanged) {
		t.Fatal("accepted empty selection")
	}
	if _, err := a.ReadMatch(ws.ID, page.ID, 99999); err == nil {
		t.Fatal("accepted out-of-range search match")
	}
	old := page
	page, err = a.ReadMatch(ws.ID, old.ID, 5)
	if err != nil || page.ID == old.ID {
		t.Fatal("valid match was not opened")
	}
	if _, err := a.Find(ws.ID, old.ID, "x", false); !errors.Is(err, errChanged) {
		t.Fatal("accepted search on retired page")
	}
	if _, err := a.ReadMatch(ws.ID, old.ID, 8); !errors.Is(err, errChanged) {
		t.Fatal("accepted jump from retired page")
	}
	if _, err := a.Handoff(ws.ID, page.ID, 3); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Preview(ws.ID, 0, 3); err == nil {
		t.Fatal("preview accepted empty selection")
	}
	if _, err := a.Impact(ws.ID, page.ID, 8); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Memory(ws.ID, "retryDelay"); err != nil {
		t.Fatal(err)
	}
	if _, err := a.load(t.TempDir(), false); err == nil {
		t.Fatal("opened a non-repository")
	}
	if _, err := a.Preview(ws.ID, page.ID, 3); err != nil {
		t.Fatalf("failed open lost prior selection: %v", err)
	}
	other, err := a.Read(ws.ID, "src/transport.ts", 1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Handoff(ws.ID, page.ID, 3); !errors.Is(err, errChanged) {
		t.Fatal("used stale selection")
	}
	next, err := a.Reload(ws.ID, true)
	if err != nil || next.ID == ws.ID || !next.Project.Review {
		t.Fatalf("shared review failed: %v", err)
	}
	if _, err := a.Preview(ws.ID, other.ID, 1); !errors.Is(err, errChanged) {
		t.Fatal("used stale session")
	}
	if _, err := a.Memory(next.ID, "retry"); err == nil {
		t.Fatal("private data available in review")
	}
	var group sync.WaitGroup
	for i := 0; i < 3; i++ {
		group.Go(func() { _, _ = a.Read(next.ID, "src/delivery.ts", 8) })
	}
	group.Go(a.Close)
	group.Wait()
	if _, err := a.Read(next.ID, "src/delivery.ts", 8); !errors.Is(err, errChanged) {
		t.Fatal("session survived close")
	}
}

func TestRecordedDecisionLine(t *testing.T) {
	base, tools := os.Getenv("TRACE_DESKTOP_FIXTURE"), os.Getenv("TRACE_DESKTOP_TOOLS")
	if base == "" || tools == "" {
		t.Skip("use make integration for the local fixture")
	}
	root := filepath.Join(base, "parcel-service")
	a := &App{ctx: t.Context(), initial: root, tools: tools}
	t.Cleanup(a.Close)
	ws, err := a.Start()
	if err != nil {
		t.Fatal(err)
	}
	const file = "test/delivery.test.ts"
	page, err := a.Read(ws.ID, file, 1)
	if err != nil {
		t.Fatal(err)
	}
	load := func() (int, int) {
		view, err := a.ReviewMemory(ws.ID, 0, 0, 0)
		if err != nil {
			t.Fatal(err)
		}
		index := -1
		for i, p := range view.Items {
			if p.Earlier.Object == "jest" && p.Later.Object == "vitest" {
				index = i
			}
		}
		if index < 0 || view.ReviewID <= 0 {
			t.Fatalf("missing recorded comparison: %+v", view.Items)
		}
		// Changing the renderer's copy cannot alter the native selection.
		view.Items[index].Later.MemoryID = "unrelated"
		return view.ReviewID, index
	}
	ticket, index := load()
	link, err := a.CheckDecision(ws.ID, page.ID, ticket, index, 1)
	row := page.Source.Lines[0]
	if err != nil || link.Status != "match" || link.Side != "later" || link.Commit == "" ||
		link.Commit != row.Commit || link.Path != file || link.Number != 1 || link.Step != 2 ||
		!strings.Contains(row.Text, "vitest") {
		t.Fatalf("expected the recorded Vitest import, got %+v (%v), line %+v", link, err, row)
	}
	t.Logf("Matched the Vitest change at %s:%d, step %d, commit %s", link.Path, link.Number, link.Step, link.Commit)
	for _, args := range [][5]int{
		{ws.ID + 1, page.ID, ticket, index, 1}, {ws.ID, page.ID + 1, ticket, index, 1}, {ws.ID, 0, ticket, index, 1},
		{ws.ID, page.ID, ticket, -1, 1}, {ws.ID, page.ID, ticket, 999, 1}, {ws.ID, page.ID, ticket, index, 0},
	} {
		if _, err := a.CheckDecision(args[0], args[1], args[2], args[3], args[4]); err == nil {
			t.Fatalf("accepted wrong selection %v", args)
		}
	}
	next, nextIndex := load()
	if _, err := a.CheckDecision(ws.ID, page.ID, ticket, index, 1); !errors.Is(err, errChanged) {
		t.Fatal("retired result accepted")
	}
	other, err := a.Read(ws.ID, "src/delivery.ts", 8)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.CheckDecision(ws.ID, other.ID, next, nextIndex, 8); !errors.Is(err, errChanged) {
		t.Fatal("retired file accepted")
	}
	next, nextIndex = load()
	wrong, err := a.CheckDecision(ws.ID, other.ID, next, nextIndex, 8)
	if err != nil || wrong.Status != "no-match" || wrong.Commit != "" {
		t.Fatalf("unrelated file %+v %v", wrong, err)
	}
	human, err := a.CheckDecision(ws.ID, other.ID, next, nextIndex, 4)
	if err != nil || human.Status != "no-line" {
		t.Fatalf("human line %+v %v", human, err)
	}
	shared, err := a.Reload(ws.ID, true)
	if err != nil || !shared.Project.Review {
		t.Fatal("shared reload", err)
	}
	if _, err := a.CheckDecision(ws.ID, other.ID, next, nextIndex, 8); !errors.Is(err, errChanged) {
		t.Fatal("accepted an old private result")
	}
	if _, err := a.ReviewMemory(shared.ID, 0, 0, 0); err == nil {
		t.Fatal("memory visible in shared view")
	}
}
