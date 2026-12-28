# Trace Line History for VS Code

Put the cursor on a saved line and choose **Trace: Inspect Working Line**.
The panel opens beside your code. It shows the recorded agent, step,
request and confidence when available. A line outside a recorded turn,
a baseline line and an unknown origin have separate explanations.

## Install from source

This is an optional preview for desktop VS Code 1.96 or newer. Use a
Trace CLI built from the same revision. The public 0.0.3 CLI predates
line history. No extension or CLI is installed by building the other.

From the root of `trace-cli`, with Go, Node.js 22 or newer and Git installed,
run the following on macOS or Linux. On Windows, build `bin/trace.exe`.

```sh
go build -o bin/trace ./cmd/trace
cd editors/vscode
npx --yes --package @vscode/vsce@4.1.1 vsce package --no-dependencies
code --install-extension trace-line-history-0.1.0.vsix
```

You can also use **Extensions: Install from VSIX**. In User Settings, set
**Trace History: Executable** to the absolute path of the trusted binary.
If left empty, Trace searches the extension host's `PATH`, ignoring relative
entries and binaries in the workspace. Reload the window after changing
`PATH`. Open the repository root in a trusted workspace. A parent folder
containing several repositories works too.

## Inspect the working file

1. Save the file and place the cursor on a line touched in a recorded turn.
2. Run **Trace: Inspect Working Line** from the Command Palette, editor
   title or context menu. Check the displayed source and confidence.
3. **Show handoff** reads the selected step's context. Review its text
   before sharing. **Preview revert** checks the entire edit that step
   made to this file. A conflict blocks the preview. No changes are applied.
4. Select an earlier file edit to compare it, then **Back to line** to
   return. The list contains up to 20 recent edits. **Refresh** reads the
   same line number again. Run the inspect command to follow a new cursor.

The CLI must have recorded a change to this file. Only regular UTF-8
text files up to 1 MiB are eligible. Exclusions still apply. Use the CLI
for rename operations, multi-file changes, applying a revert and undoing it.

## Review a teammate's claim

Run **Trace: Review Committed Line** on a file covered by local Trace
notes. The panel reads the same line number in the commit at launch.
Check the displayed text if local edits moved a line. This mode shows
the contributor claim, signature state and any carry across a merge.
A valid signature identifies a signing key. It cannot prove who typed a
line. A missing claim leaves the origin unknown.

Fetch shared notes explicitly in the terminal with `trace notes fetch`
if your project publishes them. Refresh after fetching. A clone with
notes and no local recorder opens shared review automatically. This view
excludes personal requests, handoffs and revert controls.

## Privacy and troubleshooting

The extension starts the CLI's read-only dashboard on a random loopback
port and stops it on close, refresh or five minutes of inactivity. The
extension host keeps the private launcher URL and cookie out of the panel.
The extension has no telemetry, external requests, automatic fetch, agent
invocation or write action. Treat recorded text as untrusted. The panel
can show private source, requests and handoff text. Close it before sharing
your screen. An unsaved working file requires saving and refreshing.

Use **Trace: Close Line History** to end the inspection. If the CLI cannot
start, verify `trace dashboard --help` lists both `--line` and `--review`.
The terminal tasks in [Editors](../../docs/editors.md) work without a VSIX.

## Test

Run from this directory with Node.js and Python 3.9 or newer. The second
command creates disposable Git repositories and simulates Claude Code
events. It checks real CLI responses, stale and blocked previews, adjacent
human edits and notes in a separate clone.

```sh
npm test
python3 -B test/run.py --trace ../../bin/trace
```

Add `--code /absolute/path/to/the/desktop/executable` for the extension
host tests with a display. The runner opens only its generated workspace
in an isolated profile with no external extensions. It disables the trust
prompt for that one test invocation. The extension requires trust during
normal use.
