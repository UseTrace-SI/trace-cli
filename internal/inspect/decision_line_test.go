package inspect

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDecisionMatchNeedsOneCompleteRecordedSource(t *testing.T) {
	const file = "src/source.ts"
	hash := strings.Repeat("a", 40)
	mem := memorySource{ID: "memory-private", Source: "trace-import", Session: "session-private", Turn: "turn-private"}
	turn := savedTurn{ID: mem.Turn, Step: 5, Paths: []string{file}}
	exact := lineOrigin{Step: 5, Commit: hash}
	type example struct {
		sources [2]memorySource
		session savedSession
	}
	for _, tc := range []struct {
		name string
		edit func(*example)
		side string
	}{
		{"later", func(e *example) {}, "later"},
		{"earlier", func(e *example) { e.sources = [2]memorySource{mem, {}} }, "earlier"},
		{"another session", func(e *example) { e.session.ID = "wrong" }, ""},
		{"another turn", func(e *example) { e.sources[1].Turn = "elsewhere" }, ""},
		{"another step", func(e *example) { e.session.Turns[0].Step++ }, ""},
		{"another file", func(e *example) { e.session.Turns[0].Paths = []string{"old.ts"} }, ""},
		{"manual note", func(e *example) { e.sources[1].Source = "manual" }, ""},
		{"no session", func(e *example) { e.session.ID = ""; e.sources[1].Session = "" }, ""},
		{"no turn ID", func(e *example) { e.session.Turns[0].ID = ""; e.sources[1].Turn = "" }, ""},
		{"interrupted", func(e *example) { e.session.Turns[0].Interrupted = true }, ""},
		{"duplicate step", func(e *example) { e.session.Turns = append(e.session.Turns, turn) }, ""},
		{"two matching sources", func(e *example) { e.sources[0] = mem }, ""},
		{"missing path list", func(e *example) { e.session.Turns[0].Paths = nil }, ""},
		{"no saved step", func(e *example) { e.session.Turns = nil }, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := example{sources: [2]memorySource{{}, mem}, session: savedSession{ID: mem.Session, Turns: []savedTurn{turn}}}
			tc.edit(&e)
			got := decisionMatch(exact, file, 21, e.session, e.sources)
			want := DecisionLine{Status: "no-match"}
			if tc.side != "" {
				want = DecisionLine{Status: "match", Side: tc.side, Path: file, Number: 21, Step: 5, Commit: hash}
			}
			if got != want {
				t.Fatalf("unexpected link %+v", got)
			}
			data, err := json.Marshal(got)
			if err != nil || strings.Contains(string(data), "-private") {
				t.Fatal("private turn data in response")
			}
		})
	}
	for _, commit := range []string{"", strings.Repeat("0", 40), "HEAD", strings.Repeat("a", 39), strings.Repeat("c", 64)} {
		got := decisionMatch(lineOrigin{Step: 5, Commit: commit}, file, 21, savedSession{ID: mem.Session, Turns: []savedTurn{turn}}, [2]memorySource{mem, {}})
		want := ""
		if len(commit) == 64 {
			want = commit
		}
		if got.Status != "match" || got.Commit != want {
			t.Fatalf("unexpected commit %+v", got)
		}
	}
}

func TestTurnScopeNeedsARealImport(t *testing.T) {
	m := memorySource{Scope: "turns", Source: "trace-import", Session: "session", Turn: "turn"}
	if !m.inScope("project") || m.inScope("test/delivery.test.ts") || m.inScope("turns") {
		t.Fatal("a recorded turn can only explain a project claim")
	}
	m.Session = ""
	if m.inScope("project") {
		t.Fatal("accepted an incomplete turn")
	}
	m.Session, m.Source = "session", "manual"
	if m.inScope("project") {
		t.Fatal("moved a manual note to project scope")
	}
	m.Scope = "project"
	if !m.inScope("project") || m.linked() {
		t.Fatal("a manual project note is eligible for comparison only")
	}
}

func TestDecisionLinkRejectsUnboundAndSharedSelections(t *testing.T) {
	s := &Session{}
	v := &View{owner: s, path: "a.txt", lines: map[int]bool{5: true}}
	for _, tc := range []struct {
		v           *View
		line, index int
	}{
		{nil, 5, 0}, {&View{owner: &Session{}}, 5, 0}, {v, 2, 0}, {v, 5, -1}, {v, 5, memoryPageSize},
	} {
		if _, err := s.CheckDecision(tc.v, tc.line, DecisionCheck{Index: tc.index}); !errors.Is(err, errScope) {
			t.Fatalf("scope %v", err)
		}
	}
	if got, err := s.CheckDecision(v, 5, DecisionCheck{}); err != nil || got.Status != "no-line" {
		t.Fatal("matched an uncertain line")
	}
	s.project.Review = true
	if _, err := s.CheckDecision(v, 5, DecisionCheck{}); !errors.Is(err, errReview) {
		t.Fatal("shared view allowed")
	}
}

func TestDecisionLinkRechecksTheReviewAndFile(t *testing.T) {
	fixture, tools := os.Getenv("TRACE_DESKTOP_FIXTURE"), os.Getenv("TRACE_DESKTOP_TOOLS")
	if fixture == "" || tools == "" {
		t.Skip("use make integration for the recorded example")
	}
	s, err := Open(t.Context(), filepath.Join(fixture, "parcel-service"), tools, false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	_, view, err := s.Read("test/delivery.test.ts", 1)
	if err != nil {
		t.Fatal(err)
	}
	review, err := s.ReviewMemory(nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	var imported, proposal DecisionCheck
	for i, pair := range review.Items {
		if pair.Later.Object == "vitest" {
			imported = DecisionCheck{Pair: pair, Index: i}
		}
		if pair.Later.Requested {
			proposal = DecisionCheck{Pair: pair, Index: i}
		}
	}
	if imported.Pair.Later.Origin != "extracted" || !proposal.Pair.Later.Requested {
		t.Fatal("missing sample pair")
	}
	if result, err := s.CheckDecision(view, 1, proposal); err != nil || result.Status != "no-source" {
		t.Fatalf("proposal linked to code: %+v %v", result, err)
	}
	changed := imported
	changed.Pair.Later.Quote += " (edited)"
	if _, err := s.CheckDecision(view, 1, changed); !errors.Is(err, errDecisionChanged) {
		t.Fatalf("edited comparison: %v", err)
	}
	changed = imported
	changed.FileScope = true
	if _, err := s.CheckDecision(view, 1, changed); !errors.Is(err, errDecisionChanged) {
		t.Fatalf("moved scope: %v", err)
	}
	// Simulate stale responses without changing any user file.
	stale := *view
	stale.version = strings.Repeat("f", 64)
	if _, err := s.CheckDecision(&stale, 1, imported); !errors.Is(err, errStale) {
		t.Fatalf("stale file: %v", err)
	}
	stale = *view
	stale.origins = map[int]lineOrigin{1: {Step: 2, Commit: strings.Repeat("e", 40)}}
	if _, err := s.CheckDecision(&stale, 1, imported); !errors.Is(err, errStale) {
		t.Fatalf("changed commit: %v", err)
	}
}
