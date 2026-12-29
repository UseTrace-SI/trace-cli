# Quickstart

This guide takes you from an installed `trace` to your first recorded agent
turn, a line explanation and a safe rewind. It needs macOS or Linux, Git and a
coding agent. The examples use Claude Code and Codex. No account is needed.

If `trace version` does not work yet, follow [install](install.md) first.

## 1. Start recording a repository

In the Git repository you want to record:

```sh
trace init                 # Claude Code
trace init --agent codex   # or Codex
trace status
```

`trace init` creates `.trace/`, adds it to Git's local `info/exclude`,
installs the agent's project integration, registers the read-only
[MCP server](mcp.md) in `.mcp.json`, merges Trace's `post-commit` and
`post-rewrite` Git hooks and starts the local daemon. It prints
`Trace initialized. claude-code turns will be recorded here.`

Without `--agent`, `trace init` selects Claude Code. Repeat `trace init`, or
use `trace agent add NAME`, to record more than one agent in the same
repository. [Agent integrations](agents.md) lists every `--agent` name.
Claude Code, Codex, Factory Droid, OpenCode (per repository) and Antigravity
CLI have [verified Linux capture](status.md#agent-integrations). The remaining
integrations are in Preview.

`trace init` writes two files in the repository root that Git does not ignore
by default: `.mcp.json` and, for Claude Code, `.claude/settings.local.json`.
Both contain absolute paths of your machine. Decide whether to commit them
before running `git add -A`.

Now work with your agent as usual. Each completed turn becomes a numbered
step.

## 2. Inspect a turn

```sh
trace log
trace show 1
```

`log` lists the steps with their time, agent, number of changed files and
prompt. `show` displays the prompt, the recorded reasoning or response, the
tools used and the file diff. The amount of context depends on what the agent
makes available to Trace.

`trace search WORDS` finds turns by text, `trace messages --step 1` prints the
recorded conversation of a step, and `trace tui` opens the
[terminal UI](tui.md).

## 3. Explain a line

```sh
trace why path/to/file.go:12
trace blame path/to/file.go
```

`why` names the step, agent and prompt behind one line. `blame` does the same
for every line of a file and marks lines you edited yourself as `human`. The
answer follows the line through later edits, commits, amends, rebases,
squashes and formatter runs; [attribution and its limits](attribution-limits.md)
explains the reported confidence.

## 4. Rewind, and undo the rewind

```sh
trace rewind 2 --dry-run
trace rewind 2
trace rewind --undo --dry-run
trace rewind --undo
```

Preview first. A real rewind saves a safety step and prints the command to
undo the restore. `trace rewind --undo --dry-run` finds the latest rewind even
after an interruption. `trace rewind --undo` restores its changes while
preserving edits to unrelated files. Rewind changes working files only: the
Git branch, commits and staged index stay as they are. See the
[safe restore workflow](cli.md#safe-restore-workflow).

## 5. Fork a step or hand it to another agent

With the 0.0.4 source preview, inspect the handoff first. These commands
leave the current files and open requests alone.

```sh
trace brief --step 2
trace dashboard --port 0
```

Open the printed local URL, choose a turn and select **Preview brief**.
Review for private information before copying. Press Ctrl+C to stop the
server. Agents can call [`get_brief`](mcp.md#read-a-handoff) directly.

For a regression, choose **Trace a line**. Select the affected line and
check the evidence before opening its step. **Preview revert** shows
what removing that step's change to this file would do. See
[line history and shared review](cli.md#line-history).

The commands below **create a worktree or restore files**. Use only the
one that matches how you want to continue.

```sh
trace fork 2 --no-launch
trace resume 2 --agent codex --no-launch
```

`fork` creates a separate Git worktree at that step, beside the repository.
`resume` rewinds the current checkout and writes a redacted handoff of the
session's goal, turns, changed files and open items to `.trace/context.md`.
Omit `--no-launch` to start the selected agent with that handoff; the agent's
own program must be installed. Agents that can be started this way are
`claude-code`, `codex`, `cursor` and `agy`. See
[cross-agent resume](cli.md#cross-agent-resume).

## Record every repository

Instead of initializing repositories one by one, install user-level hooks
once:

```sh
trace setup                  # Claude Code and Codex
trace setup --agent codex    # one agent
trace setup --remove         # remove the user-level hooks again
```

Review and trust the Codex hooks using `/hooks`. Start the agent from a Git
repository; Trace starts its local daemon and creates `.trace/` automatically.
The first baseline is created asynchronously, so edits made immediately after
the session starts may precede it. Run `trace status --json` to get the
repository name and path.

A repository recorded only this way has no Trace Git hooks and no `.mcp.json`
entry. Run `trace init` there to get attribution that follows Git rewrites and
the MCP tools.

`trace enable` is the same idea for every supported agent installed on the
machine:

```sh
trace agents --json          # discover integrations for automation
trace enable --all           # enable supported agents detected here
trace enable --agent codex   # choose one agent, remembered across projects
trace disable --agent codex  # pause recording for one agent
trace disable                # pause recording and automatic uploads
trace enable                 # resume, preserving login and history
```

`trace enable` detects supported installed CLI and desktop integrations, or
resumes the saved selection. Complete the reported hook trust, restart or
extension activation steps, then work in Git projects normally. This is all
you need for local-only recording; no login is involved. Integrations
that are marked Preview are still Preview; desktop apps without an integration
are not captured, and SDK bridges still need registration in the application.

## Optional: your hosted dashboard

Everything above is local. To browse history in your private hosted dashboard
and recover it on another machine, sign this computer in:

```sh
trace login
trace enable
```

Enter the short code printed by `trace login` on the website it opens. Approval
connects this computer to your Trace account, and history and derived context
then sync automatically. Use `trace login --no-browser` on a remote machine and
enter its code in a browser on another device. Sign in separately for each OS
user and computer. Existing project-only connections and per-project pauses
take precedence over the computer-wide login.

```sh
trace sync                  # optional immediate upload in a project
trace sync status           # inspect pending rows and last upload
trace sync disable-auto     # keep this project local
trace sync enable-auto      # resume automatic uploads for this project
```

To connect one repository only, run this in the initialized repository:

```sh
trace connect --preview            # what would be uploaded; nothing is sent
trace connect --remote you/project
```

Approve the device under the account that should own its history. The project
name can match a GitHub repository or use your own `you/project` label. GitHub
access is not required. Existing history and future turns upload automatically.
Refresh the hosted timeline to see new sessions. The project context view shows
the latest derived memories and code index with capture/index times. Manual notes
stay on this machine.

For a remote terminal, use `trace connect --no-browser` and open the approval URL
on your signed-in device. Disconnect a CLI in the dashboard to revoke its access.
Connections expire after 90 days; reconnect to renew.

Personal history is encrypted by the server so it can be displayed after login.
Legacy client-encrypted Pro sync remains available with `trace login --mode pro`;
its payloads remain opaque to the dashboard. See [sync](sync.md) for those modes
and recovery, and [privacy](privacy.md) for what an upload contains.

## Next steps

- [CLI reference](cli.md): every command.
- [Agent integrations](agents.md): setup and limits per agent.
- [Brain and Graph companions](companions.md): memory and code context for
  your agents.
- [Troubleshooting](troubleshooting.md): `trace doctor` and common failures.
