# How Trace works

Trace has three local parts: agent hooks that report what an agent does, a
per-repository daemon that turns those reports into history, and the `trace`
commands that read that history. Everything is stored in the repository's
`.trace/` directory, which Git ignores through `.git/info/exclude`.

```text
agent hook / plugin / transcript reader
        |  one redacted JSON line per callback
        v
Unix socket (mode 0600)  --or-->  .trace/spool.jsonl when the daemon is away
        v
daemon: turns, line-range edits, keyframes
        v
.trace/trace.db (SQLite)  +  .trace/objects/ (zstd-compressed file contents)
        v
trace log / show / why / blame / rewind / fork / resume / mcp
```

A standalone diagram of the runtime and data model is in
[`output/trace-architecture.html`](../output/trace-architecture.html).

## Capture and storage

Agent hooks send one redacted JSON line to a local Unix socket; a line can contain an ordered batch of events from one callback. If the socket is unavailable, the line is appended to `.trace/spool.jsonl`. If the spool lock is busy, the hook publishes a redacted file in `.trace/spool-pending/` without waiting for the lock. The daemon replays both locations; when Unix socket binding is denied, it polls them directly. Older daemons do not read pending files, so restart them after upgrading. While no daemon drains them, the spool and the pending queue are each bounded by 256 MiB (`TRACE_MAX_SPOOL_BYTES` overrides it) and the queue by 4096 files; past that a hook drops its event, counts it in `.trace/spool-dropped` and still exits immediately. `trace doctor` reports recent drops. The socket is mode `0600`; the daemon logs only event metadata and errors.

The daemon removes spooled events only after processing them. If processing an event fails, for example because the disk is nearly full, the daemon keeps running: the spool keeps that event and everything after it, so events already processed, including earlier events of the same batch, are not replayed, and later events wait behind it. The daemon retries after 0.25 and 0.5 seconds; after the third failure it moves the event and the rest of its batch, with the redacted error, to `.trace/quarantine/` and continues with later events. Quarantine keeps the newest 32 frames and prunes frames older than 24 hours; `trace status` and `trace doctor` say how many events were lost that way, and why. If the daemon process crashes, events processed since the spool was last trimmed are delivered again, so delivery is at least once.

Hooks append a redacted frame before returning success, and the daemon ingests it asynchronously. A callback with several events is delivered as a single ordered line; hooks keep the older one-event-per-line format while a daemon from an older version is running. Events that fail on the socket, and the rest of their batch, are spooled behind the existing backlog. This protects against daemon process crashes, not storage failure or sudden machine power loss: local object writes flush contents before atomic publication, but not every parent-directory metadata update is forced to stable storage. Daemons from older versions keep their previous socket behavior until restarted, and can still lose socket events on a process crash before processing or spooling them; restart the daemon after upgrading. Damaged or oversized spool entries are quarantined and do not stop later events.

The daemon stays resident until stopped, is started again by the next agent session, and rotates its log. Capture streams file chunks, honors `.traceignore`, and checks per-file, per-capture and free-disk budgets (see [privacy](privacy.md#preview-and-project-exclusions)). Companion state is excluded from snapshots.

Trace state must stay local to the checkout. Hooks write only when `.trace` is a real directory, and neither hooks nor the daemon follow a symlink in place of a state file or the socket. The daemon refuses to start if `.trace` is a symlink or Git tracks anything under it, so a cloned repository cannot redirect its writes.

## Keyframes

Each completed turn gets a keyframe: a manifest mapping repository paths to content hashes. Blob bytes are compressed with zstd and stored under `.trace/objects/`. Trace ignores Git metadata, its own data directory, configured secret paths, and user integration files. File changes are also recorded as line-range operations for `why`. If a tool reports an edit without paths, the daemon scans the repository at turn end even if the watcher observed other changes. These scans can take longer in large repositories. A file that is larger than `TRACE_MAX_FILE_BYTES` or that cannot be read is left out: the keyframe is written without it, the change is recorded without contents, and `trace show`, `trace log`, `trace status` and a handoff name the file. Rewinding leaves such a file as it is.

When the daemon starts, it compares the working tree with the last state it recorded, so changes made while it was not running are recorded too, as changes that nobody watched.

## Where a turn begins and ends

A prompt hook starts a turn and a stop hook ends it. Hooks can be lost: an agent is killed, a hook times out, Trace is not running. So the daemon also reads what the agent writes itself, Claude Code's transcript and Codex's session file, and uses it to find a lost prompt, the end of a turn, the tool calls that no hook reported, and the time each command took.

- A tool call without a prompt before it starts a turn; its prompt is taken from the session file, or shown as "(prompt not recorded)".
- A prompt that comes while the session's last turn is still open closes that turn as interrupted, unless the session file shows that the agent finished it.
- A turn that was cancelled, or whose agent was killed, is recorded with the tag `interrupted`, with everything it changed.
- A turn that nothing closes is ended by `trace resume` and `trace session stop`, or by the daemon after 24 hours without a sign of its agent.
- A message sent while the agent works joins the running turn.

What changed during a turn is tied to it only as far as the agent's tool calls account for it; see [who changed a file](attribution-limits.md#who-changed-a-file).

## Attribution across Git rewrites

`trace init` merges a `post-commit` and a `post-rewrite` block into the repository's Git hooks. They read only files in the Git directory (the reflog entry for the new commit, the rebase todo command being executed and `CHERRY_PICK_HEAD`) and the rewritten-commit pairs Git gives `post-rewrite`, and send them to the daemon. Nothing is written to Git: no notes, trailers or branches.

For each commit it observes, the daemon stores in the commit row: the commit's stable patch ID, the commits it rewrote (from an amend, rebase, interactive squash or fixup, cherry-pick, a `git merge --squash` commit that keeps Git's default message, or an earlier observed commit with the same patch ID), and the origin of every line the commit introduced. A line is explained through the commits it was copied from first, then through the edits Trace recorded before the commit, then, only for lines a squash brought in without naming its sources, by exact matches in other observed commits that are part of a run of at least three lines or long and unique. Post-rewrite pairs are also kept locally in `.trace/`.

`trace why` and `trace blame` follow a committed line with `git blame` to the commit that last changed it and use that commit's stored attribution, recomputing it from Git when needed. Uncommitted lines use the recorded edits alone. When recorded history shows a file returning to an exact earlier state, as a checkout, rebase or rewind does, the earlier state explains it. Lines that differ only in formatting (whitespace, indentation, quote style, semicolons, trailing commas or line wrapping) still match, with `normalized` confidence; a line that gained or lost any token does not. Lines that match nothing are reported as uncertain and never inherit an agent.

Commit rows travel with exported bundles, database imports and sync, so another checkout of the repository gives the same answers after importing history, even when the rewritten commits exist only in the first checkout. Post-rewrite pairs travel with bundles and database imports only.

## Agent context

For Claude Code and Antigravity CLI, the daemon reads newly appended assistant records from the session transcript at turn end. Claude Code's Stop hook also supplies the final assistant message when the transcript has not caught up yet. Trace stores redacted thinking or response text, tool names and safe repository paths, and read paths. A saved transcript offset keeps earlier turns out of later keyframes. Token counts are read there too, once for each model request. For Codex, assistant output, reasoning summaries, the model, tokens, finished commands with their times and patched files come from its session file; a subagent's file is recorded as part of the parent's work, without the history that Codex copies into it. Cursor records thinking, responses, and read paths when its Agent CLI emits those hooks. Windsurf Cascade uses workspace hooks to record prompts, successful reads and writes, shell actions, and its response summary; the response closes the Trace turn. Gemini CLI hooks capture prompts, tool edits, and the final response before closing each turn. Copilot CLI hooks capture prompts, edits, reads, shell actions, and turn boundaries; its hook payload does not include the final assistant response. Qwen Code hooks capture submitted prompts, tool actions, and the final assistant message. Factory Droid hooks capture prompts, file and shell tools, and turn boundaries. The Pi and Oh My Pi extensions forward session, prompt, successful tool, and completion events through Trace’s redacting hook path. [Agent integrations](agents.md) lists what each adapter records and its limits.

Newly completed turns include available hook-supplied assistant context in `trace messages`, including Antigravity prompts recovered at turn end; earlier turns are not backfilled. Each recorded edit also stores which actor made it.

## Restore and integrations

Rewind scans the current tree, saves a safety keyframe, then restores the requested manifest using temporary files and atomic renames, after checking that every object it needs is stored. The safety step can restore the state that existed before the rewind. The scan skips ignored and `.traceignore`d files, symlinks and other non-regular files, so a rewind that would replace one of them is refused before anything is saved or written; move the path aside or limit the restore with `--files`. Rewind handles files changing into directories and back, removes empty directories created by earlier restores, preserves ignored files, and records the restored tree as the latest keyframe. Scoped undo (`trace rewind --undo`) recovers an interrupted rewind while preserving unrelated work and refusing overlapping edits; see the [safe restore workflow](cli.md#safe-restore-workflow).

`trace mcp` exposes read-only history tools over standard input/output. It is registered in `.mcp.json` by `trace init` without replacing unrelated server entries; see [MCP server](mcp.md).

## Operation log

Mutating local commands append to an `oplog` table in `.trace/trace.db`: a ULID, time, command, summary, a reversible flag and the tested inverse. The table is not part of the portable history contract, so it is never uploaded by sync or written into bundles. Rows are append-only; an undo is a new row naming the row it undid. Retention keeps the newest 500 rows. `trace undo` and `trace op restore` reapply the inverse, but only after checking that the affected rows still match what the operation left behind. Rewind entries invert through their safety keyframe; file-backed settings (the commit trailer and automatic sync) invert through the same setters that changed them. Commands with no safe inverse (initialization, bundle and database imports, git-ai hint refreshes and remote uploads) are logged as not reversible and are skipped by `trace undo`.

The optional `treesitter` build tag uses Tree-sitter grammars for Go, TypeScript/TSX, Python, and Rust. It records function additions, removals, renames, and changes as structural operations with symbol names. The default binary remains pure Go.
