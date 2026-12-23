package tui

import (
	"strings"
	"testing"
)

func TestCommandRegistryThreeTiersAndBadges(t *testing.T) {
	t.Parallel()

	cobraMeta := []CobraCmdMeta{
		{Path: "policy check", Use: "check [flags]", Short: "Check commits against .trace-policy"},
		{Path: "handoff", Use: "handoff [step]", Short: "Export a portable handoff bundle"},
		{Path: "push", Use: "push", Short: "Should not override Tier 1 /push"},
	}
	reg := NewCommandRegistry(cobraMeta)

	// Tier 1 wins over duplicate Cobra name.
	if sp, ok := reg.Lookup("/push"); !ok || sp.Tier != TierNative {
		t.Fatalf("expected Tier 1 /push, got %+v ok=%v", sp, ok)
	}
	// Tier 2 auto-discovered Cobra commands exist with real Short descriptions.
	if sp, ok := reg.Lookup("/policy check"); !ok || sp.Tier != TierCobra || !strings.Contains(sp.Desc, ".trace-policy") {
		t.Fatalf("expected Tier 2 /policy check, got %+v ok=%v", sp, ok)
	}
	if sp, ok := reg.Lookup("/handoff"); !ok || sp.Tier != TierCobra {
		t.Fatalf("expected Tier 2 /handoff, got %+v ok=%v", sp, ok)
	}

	// Tier 3 companion availability badges update dynamically.
	reg.SetCompanions(false, true, nil, []CompanionTool{
		{Binary: "trace-graph", Name: "/graph cycles", Usage: "/graph cycles", Category: "graph", Desc: "Find import cycles", Args: []string{"cycles"}},
	})
	if sp, ok := reg.Lookup("/brain stale"); !ok || sp.Badge != "[not installed]" {
		t.Fatalf("expected [not installed] badge on missing trace-brain tool, got %+v", sp)
	}
	if sp, ok := reg.Lookup("/graph dead-code"); !ok || sp.Badge != "" {
		t.Fatalf("expected installed trace-graph tool with empty badge, got %+v", sp)
	}
	if sp, ok := reg.Lookup("/graph cycles"); !ok || sp.Tier != TierCompanion {
		t.Fatalf("expected dynamically probed /graph cycles, got %+v", sp)
	}
}

func TestCommandRegistryFuzzyAndSynonymRanking(t *testing.T) {
	t.Parallel()

	reg := NewCommandRegistry([]CobraCmdMeta{
		{Path: "policy check", Use: "check", Short: "Check .trace-policy rules"},
	})
	ctx := ContextState{Workspace: WsHub}

	cases := []struct {
		query     string
		wantAnyOf []string
	}{
		{"rollback", []string{"/rewind", "/undo"}},
		{"callers", []string{"/impact", "/graph neighbors"}},
		{"cost", []string{"/tokens", "/stats"}},
		{"memory", []string{"/remember", "/brain"}},
		{"pr", []string{"/review", "/export-pr", "/trail create"}},
		{"fix", []string{"/doctor-fix", "/doctor"}},
		{"rwd", []string{"/rewind"}},
	}

	for _, tc := range cases {
		_, matches := reg.Match(tc.query, ctx)
		if len(matches) == 0 {
			t.Fatalf("query %q returned 0 matches", tc.query)
		}
		top := make([]string, 0, min(5, len(matches)))
		for i := 0; i < min(5, len(matches)); i++ {
			top = append(top, matches[i].Name)
		}
		found := false
		for _, want := range tc.wantAnyOf {
			for _, got := range top {
				if got == want {
					found = true
					break
				}
			}
		}
		if !found {
			t.Fatalf("query %q top matches %v did not include any of %v", tc.query, top, tc.wantAnyOf)
		}
	}
}

func TestCommandRegistryContextualSuggested(t *testing.T) {
	t.Parallel()

	reg := NewCommandRegistry(nil)

	t.Run("uninitialized", func(t *testing.T) {
		t.Parallel()
		sug := reg.Suggested(ContextState{Uninitialized: true})
		if len(sug) < 2 || sug[0].Name != "/init" || sug[1].Name != "/setup" {
			t.Fatalf("uninitialized suggestions = %+v", sug)
		}
	})

	t.Run("expired sync", func(t *testing.T) {
		t.Parallel()
		sug := reg.Suggested(ContextState{SyncConfigured: true, SyncExpired: true})
		if len(sug) == 0 || sug[0].Name != "/login" {
			t.Fatalf("expired sync suggestions = %+v", sug)
		}
	})

	t.Run("pending rows", func(t *testing.T) {
		t.Parallel()
		sug := reg.Suggested(ContextState{SyncConfigured: true, PendingSync: 7})
		if len(sug) < 2 || sug[0].Name != "/push" || sug[1].Name != "/sync-preview" {
			t.Fatalf("pending sync suggestions = %+v", sug)
		}
	})

	t.Run("stale companion", func(t *testing.T) {
		t.Parallel()
		sug := reg.Suggested(ContextState{BrainStatus: "needs_refresh"})
		if len(sug) == 0 || sug[0].Name != "/refresh" {
			t.Fatalf("stale companion suggestions = %+v", sug)
		}
	})

	t.Run("timeline step selected", func(t *testing.T) {
		t.Parallel()
		sug := reg.Suggested(ContextState{Workspace: WsTimeline, SelectedStep: 42})
		names := map[string]bool{}
		for _, s := range sug {
			names[s.Name] = true
		}
		for _, want := range []string{"/diff", "/rewind", "/resume", "/fork", "/explain"} {
			if !names[want] {
				t.Fatalf("timeline suggestions missing %q: %+v", want, sug)
			}
		}
	})

	t.Run("graph symbol selected", func(t *testing.T) {
		t.Parallel()
		sug := reg.Suggested(ContextState{Workspace: WsGraph, SelectedSymbol: "HandleAuth"})
		names := map[string]bool{}
		for _, s := range sug {
			names[s.Name] = true
		}
		for _, want := range []string{"/impact", "/graph neighbors", "/graph def"} {
			if !names[want] {
				t.Fatalf("graph suggestions missing %q: %+v", want, sug)
			}
		}
	})

	t.Run("trails open findings", func(t *testing.T) {
		t.Parallel()
		sug := reg.Suggested(ContextState{Workspace: WsTrails, OpenFindings: 3})
		names := map[string]bool{}
		for _, s := range sug {
			names[s.Name] = true
		}
		if !names["/trail gate"] || !names["/trail review"] {
			t.Fatalf("trails open findings suggestions = %+v", sug)
		}
	})
}
