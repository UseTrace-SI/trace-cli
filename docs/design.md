# Trace Desktop design

## A review session

Start with a repository and a question about a line. The central pane
shows the saved text or the committed file, with an attribution marker
in the gutter. The inspector names the source of a claim and its
confidence. A recorded turn can show the request and a read-only
preview of undoing that step's edits to the file. A shared note can show
the contributor claim, signing state and whether the link was inferred.
A missing match stays unknown.

[Delta's Agent Blame](https://delta.dev/blog/agent-blame) connects a
line to the conversation behind it. Delta records edits and tool calls
with stable identities in DeltaDB. Trace can follow existing turns and
signed Git notes without asking a team to move its Git repositories.
A Trace note deliberately omits private prompts. A valid signature
identifies a key. It cannot establish who wrote a line.

[Zed's GPUI account](https://zed.dev/blog/gpui-own-repository) describes
Delta's native Rust renderer and its WebAssembly version.
[Tern](https://github.com/stencil-hq/tern), from the team behind
[omp](https://omp.sh/), has a custom Rust rendering stack, a session
daemon and a protocol for native surfaces. The part that matters most
for Trace is the session lifetime. Closing a review window must leave
ongoing recordings intact.

## Runtime choices

[Wails](https://github.com/wailsapp/wails) provides window management,
dialogs, menus and a native webview. A small Go module embeds the HTML,
JavaScript, CSS, fonts and mark. This keeps desktop dependencies outside
the core Go tools. The separate CLI handles repository rules, redaction,
line matching, signature checks and revert planning. No hosted service,
browser tab or desktop update check participates in a review.

On Linux the window defaults to software compositing for text, code
and SVG. This reduced startup and memory cost on the virtual test
display. Use `--gpu` to evaluate on-demand acceleration, particularly
when scrolling large views on physical high-resolution displays.
Windows and macOS use the platform webview defaults.

| Action | Reader | Boundary |
| --- | --- | --- |
| Open | `trace dashboard --port 0` | One child for the current repository. Closing it leaves the recorder alone. |
| Notes only | `trace dashboard --port 0 --review` | The dashboard pins a Git commit. Reload to select a newer one. |
| Line history | `/api/line-files` and `/api/lines` | Up to 100 eligible files and 100 lines per page. |
| Find in file | `/api/line-search` | Literal query of 1–2,048 UTF-8 bytes. Returns matching line numbers only. |
| Turn | `/api/brief` | A step on the selected page or in its file history. |
| Revert preview | `/api/line-preview` | The CLI checks the inspected version first. No apply action. |
| Memory | `trace-brain context` | Project database, local keyword search, at most ten results. |
| Decision review | `trace-brain consolidate preview` | One project or file scope at a time, twelve comparisons per page. |
| Check selected line | `trace-brain get`, `/api/brief`, `/api/lines` | An explicit local action checks one selected line against one pair. |
| Impact | `trace-graph tests` | Existing project index. Reports freshness, callers, candidate tests and unknown calls. |

Go starts the tools beside the application or in a directory explicitly
chosen with `--tools`. The webview cannot set the executable directory
or submit arbitrary command lines. Only the native directory chooser
and `--repo` select repositories. Go verifies the launch response and
uses a private client restricted to the child's IPv4 loopback port with
redirect following and proxy lookup disabled. Tokens, cookies, file
versions and the absolute repository directory stay out of binding
arguments and replies.

Each successful project switch retires the previous session. Page IDs
bind previews to a selected file. On a new selection the frontend drops
stale replies, closes any patch and discards previous page state. Read
untrusted history as text. Only open checkouts and locally installed
tools you trust.

Find sends a literal in the `X-Trace-Find` header, encoded as unpadded
base64url to preserve whitespace and Unicode. The query stays out of the
URL. The CLI applies whole-file redaction and display filtering before
matching. The working view checks the displayed revision for both the
search and the subsequent page jump. The shared view stays at the pinned
commit. A stale result cannot silently select a line from a newer file.

## Checking a recorded turn

Desktop retains a copy of the active comparison page in Go. The window
accepts only numeric project, page, review, pair and line selections.
Changing the project, file page or review invalidates the previous
selection. The renderer cannot supply a memory ID or file revision.

A check reopens the same scoped Brain review and compares the current
pair with the displayed one. Only extracted claims without a caution
flag are eligible. Brain checks the import against the local history
database. Imported turns live in the `turns` collection. Only claims
that Brain connects to the selected project can use those records.
Go uses `trace-brain get --metadata-only` for up to two sources and
reads a step brief from the local recorder. It decodes only the
identifiers, paths and flags needed to compare them. No memory body, turn text or session ID is
returned by the check.

An exact attribution, a completed step touching the current path and
one matching imported session and turn are all required. The code
checks the file version and line attribution again before returning.
Only the line's own commit can be displayed. A step's checkout head
can predate the edit. The check does not infer merge status, change a
claim, rewrite a memory or run in the shared view.

## Scope of this preview

- The file browser lists the CLI's recent or noted paths. Find covers
  one complete file at a time. Paths outside the list appear as text
  in Impact.
- Desktop reads existing Brain and Graph indexes. It never downloads
  models, creates an index or runs a test that Graph recommends.
- No hosted sync, account login, repository initialization, terminal,
  training or action to apply a patch is included.
- The preview workflow builds a universal app using the Apple toolchain.
  It checks the extracted app on both Intel and Apple Silicon. The Linux
  jobs use a virtual display on x86-64 and ARM64. Windows still needs
  validation on actual WebView2 hosts.
- Before distribution, verify desktop signing, notarization where
  applicable, native accessibility, upgrades, cold start and idle memory
  on representative machines. The 8 ms Worker budget is unrelated to
  desktop frame time.
