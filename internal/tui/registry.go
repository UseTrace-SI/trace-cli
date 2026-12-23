package tui

import (
	"fmt"
	"sort"
	"strings"
)

// CommandTier identifies where a palette command originated.
const (
	TierNative    = 1
	TierCobra     = 2
	TierCompanion = 3
)

// CommandSpec describes a single entry in the 3-tier CommandRegistry.
type CommandSpec struct {
	Name     string   // canonical slash name, e.g. "/push" or "/trail create"
	Usage    string   // display usage, e.g. "/why <file:line>"
	Category string   // "hub", "history", "trails", "brain", "graph", "sync", "auth", "system", "cli"
	Desc     string   // concise description
	Keywords []string // extra synonym keywords for zero-memorization search
	Tier     int      // 1=Native, 2=Cobra, 3=Companion
	Badge    string   // e.g. "[form]", "[interactive]", "[not installed]"
	ActionID string   // Tier 1 internal handler key
	CLIPath  []string // Tier 2 Cobra path tokens (e.g. ["policy", "check"])
	Binary   string   // Tier 3 companion binary ("trace-brain" or "trace-graph")
	Args     []string // Tier 3 companion base subcommand args
}

// ContextState informs contextual "Suggested right now" ranking on bare `/`.
type ContextState struct {
	Workspace      Workspace
	Uninitialized  bool
	SyncConfigured bool
	SyncExpired    bool
	PendingSync    int64
	BrainStatus    string
	GraphStatus    string
	OpenFindings   int
	SelectedStep   int64
	SelectedSymbol string
}

// synonymMap maps user intent words to command keywords so users never need
// to memorize exact Trace subcommand names.
var synonymMap = map[string][]string{
	"rollback":  {"rewind", "undo", "op"},
	"revert":    {"rewind", "undo"},
	"restore":   {"rewind", "undo", "op"},
	"callers":   {"impact", "neighbors", "graph"},
	"callees":   {"impact", "neighbors", "graph"},
	"blast":     {"impact", "changes", "graph"},
	"deps":      {"impact", "neighbors", "boundaries"},
	"cost":      {"tokens", "stats", "report"},
	"spend":     {"tokens", "stats"},
	"usage":     {"tokens", "stats", "report"},
	"memory":    {"remember", "brain", "facts"},
	"decision":  {"remember", "brain", "facts"},
	"note":      {"remember", "notes", "brain"},
	"pr":        {"review", "trail", "export-pr"},
	"fix":       {"doctor", "doctor-fix"},
	"health":    {"doctor", "gc", "status"},
	"check":     {"doctor", "policy", "stale", "gate"},
	"launch":    {"run", "resume", "agents"},
	"start":     {"run", "daemon", "init"},
	"chat":      {"run", "resume"},
	"upload":    {"push", "sync"},
	"download":  {"pull", "sync"},
	"blame":     {"explain", "why", "blame"},
	"audit":     {"dead-code", "boundaries", "complexity", "cochange", "policy"},
	"cleanup":   {"gc", "clean", "dead-code"},
	"prune":     {"gc"},
	"worktree":  {"fork", "resume"},
	"branch":    {"fork"},
	"subagent":  {"sessions", "timeline"},
	"waterfall": {"sessions"},
	"web":       {"dashboard"},
	"ui":        {"dashboard", "theme"},
	"signin":    {"login"},
	"signout":   {"logout"},
	"auth":      {"account", "login", "logout", "whoami"},
	"drift":     {"stale", "brain-stale"},
}

// CommandRegistry holds all 3 tiers of discoverable commands.
type CommandRegistry struct {
	native         []CommandSpec
	cobra          []CommandSpec
	companions     []CommandSpec
	brainInstalled bool
	graphInstalled bool
	byName         map[string]CommandSpec
}

// NewCommandRegistry builds Tier 1 (native) + Tier 2 (Cobra) + Tier 3 (companions).
func NewCommandRegistry(cobraCmds []CobraCmdMeta) *CommandRegistry {
	r := &CommandRegistry{
		native: defaultNativeCommands(),
		byName: make(map[string]CommandSpec),
	}
	r.registerCobra(cobraCmds)
	r.SetCompanions(true, true, nil, nil)
	return r
}

func defaultNativeCommands() []CommandSpec {
	return []CommandSpec{
		// Workspaces & View
		{Name: "/hub", Usage: "/hub", Category: "view", Desc: "Open 1 Hub (command center & unified search)", Keywords: []string{"stream", "home", "search"}, Tier: TierNative, ActionID: "ws-hub"},
		{Name: "/stream", Usage: "/stream", Category: "view", Desc: "Return to 1 Hub activity stream", Keywords: []string{"hub"}, Tier: TierNative, ActionID: "ws-hub"},
		{Name: "/timeline", Usage: "/timeline", Category: "view", Desc: "Open 2 Timeline (steps, sessions & oplog)", Keywords: []string{"steps", "history"}, Tier: TierNative, ActionID: "ws-timeline"},
		{Name: "/sessions", Usage: "/sessions", Category: "history", Desc: "Open 2 Timeline -> Sessions & Subagent Tree", Keywords: []string{"tree", "waterfall", "subagent"}, Tier: TierNative, ActionID: "ws-sessions"},
		{Name: "/oplog", Usage: "/oplog", Category: "history", Desc: "Open 2 Timeline -> Oplog & Undo", Keywords: []string{"op", "undo", "rollback"}, Tier: TierNative, ActionID: "ws-oplog"},
		{Name: "/trails", Usage: "/trails", Category: "trails", Desc: "Open 3 Trails & Review workspace", Keywords: []string{"review", "findings", "pr"}, Tier: TierNative, ActionID: "ws-trails"},
		{Name: "/findings", Usage: "/findings", Category: "trails", Desc: "Open 3 Trails -> Findings triage queue", Keywords: []string{"review", "issues", "triage"}, Tier: TierNative, ActionID: "ws-findings"},
		{Name: "/brain", Usage: "/brain [query]", Category: "brain", Desc: "Open 4 Brain or search local memories", Keywords: []string{"memory", "memories", "notes"}, Tier: TierNative, ActionID: "ws-brain"},
		{Name: "/graph", Usage: "/graph [query]", Category: "graph", Desc: "Open 5 Graph or search indexed symbols", Keywords: []string{"symbols", "code", "map"}, Tier: TierNative, ActionID: "ws-graph"},
		{Name: "/sync", Usage: "/sync", Category: "sync", Desc: "Open 6 Sync & Cloud workspace", Keywords: []string{"cloud", "notes", "daemon"}, Tier: TierNative, ActionID: "ws-sync"},
		{Name: "/system", Usage: "/system", Category: "system", Desc: "Open 7 System (agents, config, health & GC)", Keywords: []string{"settings", "config", "doctor"}, Tier: TierNative, ActionID: "ws-system"},
		{Name: "/stats", Usage: "/stats", Category: "system", Desc: "Open 7 System -> AI Attribution & Tokens", Keywords: []string{"attribution", "tokens", "cost"}, Tier: TierNative, ActionID: "ws-stats"},
		{Name: "/sidebar", Usage: "/sidebar", Category: "view", Desc: "Toggle right-side Context sidebar (Ctrl+B)", Keywords: []string{"panel", "context"}, Tier: TierNative, ActionID: "sidebar"},

		// Interactive Launchers (tea.ExecProcess)
		{Name: "/run", Usage: "/run [agent]", Category: "agent", Desc: "Launch a coding agent interactively (trace run)", Keywords: []string{"launch", "start", "chat", "claude", "codex"}, Tier: TierNative, Badge: "[interactive]", ActionID: "run"},
		{Name: "/account", Usage: "/account", Category: "auth", Desc: "Sign in or out, connect this project, sync, open the dashboard", Keywords: []string{"login", "logout", "connect", "platform", "cloud", "profile"}, Tier: TierNative, ActionID: "account"},
		{Name: "/login", Usage: "/login", Category: "auth", Desc: "Sign in to Trace and connect this computer", Keywords: []string{"signin", "auth", "connect"}, Tier: TierNative, ActionID: "login"},
		{Name: "/connect", Usage: "/connect", Category: "auth", Desc: "Connect only this project to your dashboard", Keywords: []string{"platform", "project", "pair"}, Tier: TierNative, ActionID: "connect"},
		{Name: "/dashboard", Usage: "/dashboard", Category: "sync", Desc: "Launch local read-only Trace web dashboard", Keywords: []string{"web", "ui", "browser"}, Tier: TierNative, Badge: "[interactive]", ActionID: "dashboard"},

		// Guided Forms & High-Value Actions
		{Name: "/explain", Usage: "/explain [file:line]", Category: "history", Desc: "Why a line is there: author, request, change, callers, tests, undo", Keywords: []string{"why", "blame", "origin", "github"}, Tier: TierNative, Badge: "[form]", ActionID: "explain"},
		{Name: "/why", Usage: "/why [file:line]", Category: "history", Desc: "Which turn wrote a line, with its messages", Keywords: []string{"blame", "provenance", "origin"}, Tier: TierNative, Badge: "[form]", ActionID: "why"},
		{Name: "/impact", Usage: "/impact [symbol]", Category: "graph", Desc: "Inspect symbol callers, callees & blast radius", Keywords: []string{"callers", "callees", "blast", "deps"}, Tier: TierNative, Badge: "[form]", ActionID: "impact"},
		{Name: "/remember", Usage: "/remember [note]", Category: "brain", Desc: "Save a redacted local memory in Trace Brain", Keywords: []string{"memory", "decision", "note"}, Tier: TierNative, Badge: "[form]", ActionID: "remember"},
		{Name: "/review", Usage: "/review", Category: "trails", Desc: "Run guided multi-agent independent code review", Keywords: []string{"pr", "findings", "judge", "audit"}, Tier: TierNative, Badge: "[form]", ActionID: "review"},
		{Name: "/resume", Usage: "/resume [step|session]", Category: "history", Desc: "Continue a recorded session with redacted handoff", Keywords: []string{"continue", "handoff", "launch"}, Tier: TierNative, Badge: "[form]", ActionID: "resume"},
		{Name: "/trail create", Usage: "/trail create", Category: "trails", Desc: "Create a named trail over recorded history", Keywords: []string{"new", "pr", "feature"}, Tier: TierNative, Badge: "[form]", ActionID: "trail-create"},
		{Name: "/trail review", Usage: "/trail review [id]", Category: "trails", Desc: "Attach multi-agent review findings to active trail", Keywords: []string{"pr", "findings"}, Tier: TierNative, ActionID: "trail-review"},
		{Name: "/trail gate", Usage: "/trail gate [id]", Category: "trails", Desc: "Check release gate & open findings on active trail", Keywords: []string{"check", "ci", "merge"}, Tier: TierNative, ActionID: "trail-gate"},
		{Name: "/trail stack", Usage: "/trail stack [id]", Category: "trails", Desc: "Inspect commit stack for active trail", Keywords: []string{"pr", "commits"}, Tier: TierNative, ActionID: "trail-stack"},
		{Name: "/push", Usage: "/push", Category: "sync", Desc: "Refresh context and upload local history now", Keywords: []string{"upload", "sync"}, Tier: TierNative, ActionID: "push"},
		{Name: "/pull", Usage: "/pull [dir]", Category: "sync", Desc: "Recover synced history into a fresh checkout", Keywords: []string{"download", "recover", "clone"}, Tier: TierNative, Badge: "[form]", ActionID: "pull"},
		{Name: "/rewind", Usage: "/rewind [step]", Category: "history", Desc: "Preview safe dry-run rewind (requires --expect-plan)", Keywords: []string{"rollback", "revert", "restore"}, Tier: TierNative, Badge: "[form]", ActionID: "rewind"},
		{Name: "/rewind-code", Usage: "/rewind-code [step]", Category: "history", Desc: "Preview decoupled code-only rewind (preserves chat)", Keywords: []string{"rollback", "code"}, Tier: TierNative, ActionID: "rewind-code"},
		{Name: "/rewind-undo", Usage: "/rewind-undo [step]", Category: "history", Desc: "Preview undo for a completed or interrupted rewind", Keywords: []string{"rollback", "undo"}, Tier: TierNative, ActionID: "rewind-undo"},
		{Name: "/fork", Usage: "/fork [step]", Category: "history", Desc: "Branch a saved step into a separate Git worktree", Keywords: []string{"worktree", "branch"}, Tier: TierNative, Badge: "[form]", ActionID: "fork"},
		{Name: "/undo", Usage: "/undo", Category: "history", Desc: "Preview & undo the last reversible local operation", Keywords: []string{"rollback", "revert", "oplog"}, Tier: TierNative, ActionID: "undo"},
		{Name: "/diff", Usage: "/diff", Category: "history", Desc: "Open full colorized diff of selected step", Keywords: []string{"patch", "changes"}, Tier: TierNative, ActionID: "diff"},
		{Name: "/show", Usage: "/show [step]", Category: "history", Desc: "Show prompt, reasoning, symbols & diff for a step", Keywords: []string{"inspect", "step"}, Tier: TierNative, ActionID: "show"},
		{Name: "/export-pr", Usage: "/export-pr", Category: "history", Desc: "Generate redacted GitHub PR Markdown summary", Keywords: []string{"pr", "markdown", "export"}, Tier: TierNative, ActionID: "export-pr"},
		{Name: "/copy", Usage: "/copy", Category: "view", Desc: "Copy active workspace content, card, or output", Keywords: []string{"clipboard", "yank"}, Tier: TierNative, ActionID: "copy"},
		{Name: "/filter", Usage: "/filter <text>", Category: "view", Desc: "Filter active Timeline, Brain, or Graph list", Keywords: []string{"search", "narrow"}, Tier: TierNative, ActionID: "filter"},
		{Name: "/clear", Usage: "/clear", Category: "view", Desc: "Clear active filter, stream, and notifications", Keywords: []string{"reset"}, Tier: TierNative, ActionID: "clear"},

		// Sync, Auth & Notes
		{Name: "/sync-preview", Usage: "/sync-preview", Category: "sync", Desc: "Preview upload scope & redaction (dry-run)", Keywords: []string{"dry-run", "audit"}, Tier: TierNative, ActionID: "sync-preview"},
		{Name: "/auto-sync", Usage: "/auto-sync on|off", Category: "sync", Desc: "Enable or disable background uploads for this repo", Keywords: []string{"background"}, Tier: TierNative, ActionID: "auto-sync"},
		{Name: "/whoami", Usage: "/whoami", Category: "auth", Desc: "Verify live connection, device, and token expiry", Keywords: []string{"auth", "status", "account"}, Tier: TierNative, ActionID: "whoami"},
		{Name: "/logout", Usage: "/logout", Category: "auth", Desc: "Sign out and revoke this computer's access", Keywords: []string{"signout", "disconnect"}, Tier: TierNative, ActionID: "logout"},
		{Name: "/notes", Usage: "/notes [write|push|verify]", Category: "sync", Desc: "Write, push, or verify Git attribution notes", Keywords: []string{"git", "attribution"}, Tier: TierNative, ActionID: "notes"},
		{Name: "/daemon", Usage: "/daemon [start|stop|status]", Category: "system", Desc: "Start, stop, or inspect the local Trace daemon", Keywords: []string{"service", "background"}, Tier: TierNative, ActionID: "daemon"},

		// System, Attribution & Health
		{Name: "/init", Usage: "/init", Category: "system", Desc: "Initialize Trace in this repository", Keywords: []string{"setup", "start"}, Tier: TierNative, ActionID: "init"},
		{Name: "/setup", Usage: "/setup", Category: "system", Desc: "Enable automatic recording across repositories", Keywords: []string{"install", "hooks"}, Tier: TierNative, ActionID: "setup"},
		{Name: "/enable", Usage: "/enable [agent]", Category: "system", Desc: "Enable Trace recording and automatic sync", Keywords: []string{"hooks", "resume"}, Tier: TierNative, ActionID: "enable"},
		{Name: "/disable", Usage: "/disable [agent]", Category: "system", Desc: "Pause Trace recording and automatic uploads", Keywords: []string{"pause", "stop"}, Tier: TierNative, ActionID: "disable"},
		{Name: "/agents", Usage: "/agents", Category: "system", Desc: "Open 7 System -> Agents & Config", Keywords: []string{"integrations", "claude", "codex", "cursor"}, Tier: TierNative, ActionID: "ws-system"},
		{Name: "/config", Usage: "/config", Category: "system", Desc: "Edit repo switches & OTLP endpoint interactively", Keywords: []string{"settings", "otlp", "trailer"}, Tier: TierNative, ActionID: "ws-system"},
		{Name: "/refresh", Usage: "/refresh", Category: "system", Desc: "Re-index Brain memories and Graph symbols", Keywords: []string{"reindex", "companions"}, Tier: TierNative, ActionID: "refresh"},
		{Name: "/doctor", Usage: "/doctor", Category: "system", Desc: "Diagnose hooks, daemon, spool, and redaction", Keywords: []string{"health", "check", "diagnose"}, Tier: TierNative, ActionID: "doctor"},
		{Name: "/doctor-fix", Usage: "/doctor-fix", Category: "system", Desc: "Run `trace doctor --fix` to repair local state", Keywords: []string{"fix", "repair", "health"}, Tier: TierNative, ActionID: "doctor-fix"},
		{Name: "/gc", Usage: "/gc", Category: "system", Desc: "Preview & clean expired local history (dry-run first)", Keywords: []string{"cleanup", "prune", "storage"}, Tier: TierNative, ActionID: "gc"},
		{Name: "/stats-ai", Usage: "/stats-ai", Category: "system", Desc: "Print detailed per-agent AI attribution report", Keywords: []string{"attribution", "report"}, Tier: TierNative, ActionID: "stats-ai"},
		{Name: "/tokens", Usage: "/tokens", Category: "system", Desc: "Analyze token usage & cost across sessions", Keywords: []string{"cost", "spend", "usage"}, Tier: TierNative, ActionID: "tokens"},
		{Name: "/update-check", Usage: "/update-check", Category: "system", Desc: "Check for newer Trace releases", Keywords: []string{"upgrade", "version"}, Tier: TierNative, ActionID: "update-check"},
		{Name: "/theme", Usage: "/theme [dark|light|mono]", Category: "system", Desc: "Switch terminal color theme (or press t)", Keywords: []string{"colors", "dark", "light", "mono"}, Tier: TierNative, ActionID: "theme"},
		{Name: "/help", Usage: "/help", Category: "system", Desc: "Show keyboard shortcuts and omnibar grammar", Keywords: []string{"shortcuts", "keys"}, Tier: TierNative, ActionID: "help"},
		{Name: "/quit", Usage: "/quit", Category: "system", Desc: "Exit Trace TUI", Keywords: []string{"exit"}, Tier: TierNative, ActionID: "quit"},

		// Legacy aliases preserved for backward compatibility
		{Name: "/brain-facts", Usage: "/brain-facts", Category: "brain", Desc: "List active temporal facts in Trace Brain", Keywords: []string{"facts", "memory"}, Tier: TierNative, ActionID: "brain-facts"},
		{Name: "/brain-stale", Usage: "/brain-stale", Category: "brain", Desc: "Cross-check Brain facts against Graph for drift", Keywords: []string{"drift", "stale"}, Tier: TierNative, ActionID: "brain-stale"},
		{Name: "/brain-export", Usage: "/brain-export", Category: "brain", Desc: "Export redacted Brain memories as Markdown", Keywords: []string{"export", "obsidian"}, Tier: TierNative, ActionID: "brain-export"},
		{Name: "/graph-report", Usage: "/graph-report", Category: "graph", Desc: "Build self-contained offline HTML architecture report", Keywords: []string{"html", "report"}, Tier: TierNative, ActionID: "graph-report"},
	}
}

func (r *CommandRegistry) registerCobra(cmds []CobraCmdMeta) {
	seen := make(map[string]bool, len(r.native))
	for _, n := range r.native {
		seen[strings.ToLower(n.Name)] = true
	}
	r.cobra = nil
	for _, c := range cmds {
		path := strings.TrimSpace(c.Path)
		if path == "" {
			continue
		}
		slashName := "/" + path
		low := strings.ToLower(slashName)
		if seen[low] {
			continue
		}
		seen[low] = true
		usage := "/" + path
		if fields := strings.Fields(c.Use); len(fields) > 1 {
			usage = "/" + path + " " + strings.Join(fields[1:], " ")
		}
		desc := strings.TrimSpace(c.Short)
		if desc == "" {
			desc = "Run `trace " + path + "`"
		}
		r.cobra = append(r.cobra, CommandSpec{
			Name:     slashName,
			Usage:    usage,
			Category: "cli",
			Desc:     desc,
			Tier:     TierCobra,
			CLIPath:  strings.Fields(path),
		})
	}
	r.rebuildIndex()
}

// SetCompanions updates Tier 3 companion commands and availability badges after
// lazy capability probing.
func (r *CommandRegistry) SetCompanions(brainInstalled, graphInstalled bool, extraBrain, extraGraph []CompanionTool) {
	r.brainInstalled = brainInstalled
	r.graphInstalled = graphInstalled

	brainBadge := ""
	if !brainInstalled {
		brainBadge = "[not installed]"
	}
	graphBadge := ""
	if !graphInstalled {
		graphBadge = "[not installed]"
	}

	builtIn := []CommandSpec{
		// Brain companion tools
		{Name: "/brain remember", Usage: "/brain remember [note]", Category: "brain", Desc: "Save a redacted manual memory in Trace Brain", Keywords: []string{"memory", "note", "decision"}, Tier: TierCompanion, Badge: brainBadge, Binary: "trace-brain", Args: []string{"remember"}, ActionID: "remember"},
		{Name: "/brain facts", Usage: "/brain facts", Category: "brain", Desc: "List active temporal facts in Trace Brain", Keywords: []string{"facts", "memory"}, Tier: TierCompanion, Badge: brainBadge, Binary: "trace-brain", Args: []string{"facts", "list"}},
		{Name: "/brain stale", Usage: "/brain stale", Category: "brain", Desc: "Cross-check Brain facts against Graph for drift", Keywords: []string{"drift", "check", "facts"}, Tier: TierCompanion, Badge: brainBadge, Binary: "trace-brain", Args: []string{"facts", "check-stale"}},
		{Name: "/brain consolidate", Usage: "/brain consolidate [review|scan|apply|reject|undo]", Category: "brain", Desc: "Review or apply Brain memory consolidation proposals", Keywords: []string{"merge", "dedupe", "queue"}, Tier: TierCompanion, Badge: brainBadge, Binary: "trace-brain", Args: []string{"consolidate"}, ActionID: "brain-consolidate"},
		{Name: "/brain patterns", Usage: "/brain patterns", Category: "brain", Desc: "Show learned recurring coding patterns from Brain", Keywords: []string{"conventions", "habits"}, Tier: TierCompanion, Badge: brainBadge, Binary: "trace-brain", Args: []string{"patterns"}},
		{Name: "/brain export", Usage: "/brain export", Category: "brain", Desc: "Export redacted Brain memories & facts as Markdown", Keywords: []string{"obsidian", "markdown"}, Tier: TierCompanion, Badge: brainBadge, Binary: "trace-brain", Args: []string{"export", "--format", "md"}},

		// Graph companion tools
		{Name: "/graph impact", Usage: "/graph impact [symbol]", Category: "graph", Desc: "Compute transitive caller/callee blast radius", Keywords: []string{"callers", "callees", "blast"}, Tier: TierCompanion, Badge: graphBadge, Binary: "trace-graph", Args: []string{"impact"}, ActionID: "impact"},
		{Name: "/graph neighbors", Usage: "/graph neighbors <symbol>", Category: "graph", Desc: "Inspect direct callers and callees of a symbol", Keywords: []string{"callers", "deps", "edges"}, Tier: TierCompanion, Badge: graphBadge, Binary: "trace-graph", Args: []string{"neighbors"}},
		{Name: "/graph def", Usage: "/graph def <symbol>", Category: "graph", Desc: "Locate exact definition of a code symbol", Keywords: []string{"definition", "goto"}, Tier: TierCompanion, Badge: graphBadge, Binary: "trace-graph", Args: []string{"def"}},
		{Name: "/graph changes", Usage: "/graph changes", Category: "graph", Desc: "Analyze diff symbol changes and blast radius", Keywords: []string{"diff", "blast", "compare"}, Tier: TierCompanion, Badge: graphBadge, Binary: "trace-graph", Args: []string{"inspect", "changes"}},
		{Name: "/graph dead-code", Usage: "/graph dead-code", Category: "graph", Desc: "Find unreferenced / dead symbols across the repo", Keywords: []string{"unused", "cleanup", "audit"}, Tier: TierCompanion, Badge: graphBadge, Binary: "trace-graph", Args: []string{"inspect", "dead-code"}},
		{Name: "/graph boundaries", Usage: "/graph boundaries", Category: "graph", Desc: "Audit cross-module boundary imports & coupling", Keywords: []string{"architecture", "deps", "audit"}, Tier: TierCompanion, Badge: graphBadge, Binary: "trace-graph", Args: []string{"inspect", "boundaries"}},
		{Name: "/graph complexity", Usage: "/graph complexity", Category: "graph", Desc: "Report high-complexity functions and hotspots", Keywords: []string{"hotspots", "audit"}, Tier: TierCompanion, Badge: graphBadge, Binary: "trace-graph", Args: []string{"inspect", "complexity"}},
		{Name: "/graph cochange", Usage: "/graph cochange", Category: "graph", Desc: "Show files and symbols that frequently change together", Keywords: []string{"coupling", "audit"}, Tier: TierCompanion, Badge: graphBadge, Binary: "trace-graph", Args: []string{"cochange"}},
		{Name: "/graph refresh", Usage: "/graph refresh", Category: "graph", Desc: "Re-index repository symbols and call graph", Keywords: []string{"reindex"}, Tier: TierCompanion, Badge: graphBadge, Binary: "trace-graph", Args: []string{"refresh"}},
		{Name: "/graph report", Usage: "/graph report [html|md]", Category: "graph", Desc: "Generate offline HTML or Markdown architecture report", Keywords: []string{"html", "markdown"}, Tier: TierCompanion, Badge: graphBadge, Binary: "trace-graph", Args: []string{"report", "--format", "html"}, ActionID: "graph-report"},
	}

	seen := make(map[string]bool, len(builtIn))
	for _, b := range builtIn {
		seen[strings.ToLower(b.Name)] = true
	}
	appendExtra := func(tools []CompanionTool, badge string) {
		for _, t := range tools {
			low := strings.ToLower(t.Name)
			if seen[low] {
				continue
			}
			seen[low] = true
			builtIn = append(builtIn, CommandSpec{
				Name:     t.Name,
				Usage:    t.Usage,
				Category: t.Category,
				Desc:     t.Desc,
				Tier:     TierCompanion,
				Badge:    badge,
				Binary:   t.Binary,
				Args:     t.Args,
			})
		}
	}
	appendExtra(extraBrain, brainBadge)
	appendExtra(extraGraph, graphBadge)

	r.companions = builtIn
	r.rebuildIndex()
}

func (r *CommandRegistry) rebuildIndex() {
	r.byName = make(map[string]CommandSpec, len(r.native)+len(r.cobra)+len(r.companions))
	// Lower priority first so Tier 1 wins on collisions.
	for _, c := range r.cobra {
		r.byName[strings.ToLower(c.Name)] = c
	}
	for _, c := range r.companions {
		r.byName[strings.ToLower(c.Name)] = c
	}
	for _, c := range r.native {
		r.byName[strings.ToLower(c.Name)] = c
	}
}

// All returns all registered commands across all 3 tiers.
func (r *CommandRegistry) All() []CommandSpec {
	out := make([]CommandSpec, 0, len(r.native)+len(r.cobra)+len(r.companions))
	out = append(out, r.native...)
	out = append(out, r.companions...)
	out = append(out, r.cobra...)
	return out
}

// Lookup finds a command by exact slash name (case-insensitive).
func (r *CommandRegistry) Lookup(name string) (CommandSpec, bool) {
	if !strings.HasPrefix(name, "/") {
		name = "/" + name
	}
	c, ok := r.byName[strings.ToLower(strings.TrimSpace(name))]
	return c, ok
}

// Suggested returns the top 3-5 context-aware "Suggested right now" actions based
// on live repository, sync, companion, and workspace selection state.
func (r *CommandRegistry) Suggested(ctx ContextState) []CommandSpec {
	var names []string
	add := func(n string) {
		for _, existing := range names {
			if existing == n {
				return
			}
		}
		names = append(names, n)
	}

	if ctx.Uninitialized {
		add("/init")
		add("/setup")
		add("/login")
		add("/agents")
		add("/doctor")
	} else {
		if ctx.SyncConfigured && ctx.SyncExpired {
			add("/login")
			add("/whoami")
		}
		if ctx.SyncConfigured && ctx.PendingSync > 0 {
			add("/push")
			add("/sync-preview")
		}
		if ctx.BrainStatus == "needs_refresh" || ctx.GraphStatus == "needs_refresh" ||
			ctx.BrainStatus == "missing_index" || ctx.GraphStatus == "missing_index" {
			add("/refresh")
		}
		if ctx.OpenFindings > 0 {
			add("/findings")
			add("/trail gate")
		}

		switch ctx.Workspace {
		case WsTimeline:
			if ctx.SelectedStep > 0 {
				add("/diff")
				add("/rewind")
				add("/resume")
				add("/fork")
				add("/explain")
			} else {
				add("/run")
				add("/sessions")
				add("/oplog")
			}
		case WsTrails:
			if ctx.OpenFindings > 0 {
				add("/trail review")
				add("/trail gate")
			}
			add("/review")
			add("/trail create")
		case WsBrain:
			add("/remember")
			add("/brain stale")
			add("/brain consolidate")
		case WsGraph:
			if ctx.SelectedSymbol != "" {
				add("/impact")
				add("/graph neighbors")
				add("/graph def")
			}
			add("/graph changes")
			add("/graph dead-code")
		case WsSync:
			if !ctx.SyncConfigured {
				add("/login")
			} else {
				add("/push")
				add("/sync-preview")
			}
			add("/notes")
			add("/dashboard")
		case WsSystem:
			add("/doctor-fix")
			add("/gc")
			add("/tokens")
		default: // Hub
			add("/account")
			add("/run")
			add("/review")
			add("/explain")
			add("/remember")
			add("/impact")
		}
	}

	var out []CommandSpec
	for _, n := range names {
		if len(out) >= 5 {
			break
		}
		if spec, ok := r.Lookup(n); ok {
			if ctx.Workspace == WsTimeline && ctx.SelectedStep > 0 && (spec.Name == "/diff" || spec.Name == "/rewind" || spec.Name == "/resume" || spec.Name == "/fork") {
				spec.Desc = fmt.Sprintf("%s (step #%d)", spec.Desc, ctx.SelectedStep)
			}
			out = append(out, spec)
		}
	}
	return out
}

// Match returns ranked commands for a slash query (empty query returns Suggested
// followed by the remaining commands in deterministic order).
func (r *CommandRegistry) Match(rawQuery string, ctx ContextState) (suggested []CommandSpec, matches []CommandSpec) {
	q := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(rawQuery, "/")))
	all := r.All()
	if q == "" {
		sug := r.Suggested(ctx)
		sugSet := make(map[string]bool, len(sug))
		for _, s := range sug {
			sugSet[strings.ToLower(s.Name)] = true
		}
		rest := make([]CommandSpec, 0, len(all))
		for _, c := range all {
			if !sugSet[strings.ToLower(c.Name)] {
				rest = append(rest, c)
			}
		}
		return sug, rest
	}

	// Build expanded query terms from synonym table.
	tokens := strings.Fields(q)
	first := tokens[0]
	syns := synonymMap[first]

	type scored struct {
		spec  CommandSpec
		score int
	}
	var results []scored
	for _, c := range all {
		s := scoreCommand(c, q, first, syns)
		if s > 0 {
			results = append(results, scored{spec: c, score: s})
		}
	}
	sort.SliceStable(results, func(i, j int) bool {
		if results[i].score != results[j].score {
			return results[i].score > results[j].score
		}
		if results[i].spec.Tier != results[j].spec.Tier {
			return results[i].spec.Tier < results[j].spec.Tier
		}
		if results[i].spec.Tier == TierNative {
			return false // preserve curated Tier 1 priority order (e.g. /push before /pull)
		}
		return results[i].spec.Name < results[j].spec.Name
	})

	out := make([]CommandSpec, len(results))
	for i, r := range results {
		out[i] = r.spec
	}
	return nil, out
}

func scoreCommand(c CommandSpec, q, first string, syns []string) int {
	bare := strings.TrimPrefix(strings.ToLower(c.Name), "/")
	desc := strings.ToLower(c.Desc)
	cat := strings.ToLower(c.Category)

	score := 0
	switch {
	case bare == q:
		score = 1000
	case strings.HasPrefix(bare, q):
		score = 800 - len(bare)
	case strings.HasPrefix(bare, first):
		score = 650 - len(bare)
	case strings.Contains(bare, q):
		score = 500
	case strings.Contains(bare, first):
		score = 420
	}

	// Keyword & synonym hits.
	for _, kw := range c.Keywords {
		kwLow := strings.ToLower(kw)
		if kwLow == q || kwLow == first {
			score = max(score, 560)
		} else if strings.HasPrefix(kwLow, first) {
			score = max(score, 460)
		} else if strings.Contains(kwLow, first) {
			score = max(score, 340)
		}
	}
	for _, syn := range syns {
		if bare == syn || strings.HasPrefix(bare, syn) {
			score = max(score, 540)
		} else if strings.Contains(bare, syn) {
			score = max(score, 440)
		} else {
			for _, kw := range c.Keywords {
				if strings.EqualFold(kw, syn) {
					score = max(score, 420)
				}
			}
		}
	}

	if score == 0 {
		if strings.Contains(desc, q) || strings.Contains(cat, q) {
			score = 260
		} else if fuzzySubseq(first, bare) {
			score = 220 - (len(bare) - len(first))
			if score < 100 {
				score = 100
			}
		}
	}

	if score > 0 {
		switch c.Tier {
		case TierNative:
			score += 40
		case TierCompanion:
			score += 20
		}
	}
	return score
}

// fuzzySubseq reports whether needle is an ordered subsequence of haystack.
func fuzzySubseq(needle, haystack string) bool {
	if needle == "" {
		return true
	}
	nr := []rune(needle)
	ni := 0
	for _, hr := range haystack {
		if hr == nr[ni] {
			ni++
			if ni == len(nr) {
				return true
			}
		}
	}
	return false
}
