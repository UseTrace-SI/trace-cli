# AGENTS.md — Trace

Trace is a local CLI and daemon that saves a keyframe at each coding-agent turn. Users can
inspect history, rewind, fork, resume, and ask why a line exists. This public repository
contains only the CLI; the companion Cloudflare app lives in a separate private `trace-platform`
repository. Website: usetrace.si. Module: `github.com/UseTrace-SI/trace-cli`.

Work in reviewable phases within the requested scope. Keep the README, `docs/` (in particular `docs/status.md` and `docs/agents.md`) and `CHANGELOG.md` aligned with verified behavior; preserve unrelated user changes unless the user asks to include them. See `CONTRIBUTING.md` for the full list of checks CI runs.

## Commands

```sh
make build      # pure-Go binary at bin/trace
make test       # go test -race -p 1 ./...
make lint       # go vet ./... && staticcheck ./...
make e2e        # ./scripts/e2e.sh
make test-sync  # sync client tests
```

Every phase must end with `make lint test` passing.

## Stack and constraints

- Go 1.26.0+ language version, using the pinned go1.27.4 toolchain. One binary: `trace` (CLI) and `trace daemon` (background process).
- SQLite via `modernc.org/sqlite` (pure Go). **No cgo** in the default build.
  cgo is allowed only behind the `treesitter` build tag.
- Direct dependencies are pinned in `go.mod`, including Cobra, fsnotify, modernc SQLite,
  zstd, the MCP Go SDK, `x/crypto`, and optional Tree-sitter grammars. Ask before adding
  another direct dependency.
- Shell out to the `git` binary for git operations (worktrees, rev-parse). Do not use go-git for writes.

## Hard rules

1. **Never block the agent.** Hook commands (`trace hook ...`) must finish in < 20 ms p95:
   write one JSON line to the daemon socket (or spool file) and exit 0. A hook must never exit
   non-zero or print to stdout in a way that changes agent behaviour.
2. **The Trace runtime never modifies git history by default.** No commits, branches, notes,
   or trailers on the user's branches. Its only Git writes are installing/chaining the
   `post-commit` and `post-rewrite` hooks and `git worktree add` in `fork`. An opt-in git-native mode
   (`trace git-native enable`, which writes the marker `.trace/git-native`) may create and update a dedicated hidden
   branch `trace/checkpoints/v1` and short-lived `trace/shadow/*` branches for rewind; these
   never touch the user's working branch or its history. The opt-in commit trailer
   (`trace config set commit-trailer on`) merges a `prepare-commit-msg` hook that adds
   `Trace-Turn:` trailers; when off it is not installed and messages are never changed.
   Importers (`trace import --from git-ai`) only read other tools' notes and refs.
3. **Never store secrets.** Text (prompts, reasoning, tool calls) passes through `internal/redact`
   before any DB write. Files matching the secret path excludes are never read or stored.
4. **Local by default.** The daemon listens only on a Unix socket with mode 0600. Network
   calls are limited to an explicit update check and user-initiated GitHub login or sync.
5. **History and daemon data stay under `.trace/`**, which `trace init` adds to
   `.git/info/exclude`. Agent configuration and Git hook files are merged in place.
6. **Rewind is always undoable.** Take a safety keyframe before any destructive restore.
7. Merge, never overwrite, user config files (`.claude/settings.local.json`, `.mcp.json`, git hooks).

## Code conventions

- Packages live under `internal/`. Public surface is the CLI only.
- Errors: wrap with `fmt.Errorf("doing x: %w", err)`. No panics outside `main`.
- IDs: ULID strings. Timestamps: Unix milliseconds (int64) in the DB.
- Every package has table-driven unit tests. Recorded agent payloads live in `testdata/`.
- Commands that print user-facing reports support `--json` for machine-readable output.
- Keep functions small; prefer the standard library.
- Log with `log/slog` to `.trace/daemon.log`; never log redacted-out values.

## Definition of done (every phase)

- Acceptance criteria in the phase are met and covered by tests.
- `make lint test` passes on macOS and Linux CI.
- `docs/status.md` and the unreleased section at the top of `CHANGELOG.md` updated with what now works.
  Do not state a feature or agent as verified before it has been verified live.
- No TODOs left without an issue reference.
