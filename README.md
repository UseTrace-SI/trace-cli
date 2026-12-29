# Trace Desktop

Inspect a line of code in a recorded Git checkout. Follow a change to its
agent turn, preview what reverting it would change, and check local
memories, callers and candidate tests. Shared review reads committed
Git notes without private turn text. This is a local development preview.

On macOS 13 or later, use the [universal app](packaging/MACOS.md) for
Apple Silicon and Intel. It has an ad hoc signature. The preview has
no Developer ID signature or Apple notarization. Linux builds use GTK 3
and WebKitGTK 4.1 on x86-64 or ARM64.

## Open a repository

Use the unpacked build with `trace`, `trace-brain` and `trace-graph` next
to `trace-desktop`. Start the program and choose **Open repository**,
or launch it from a terminal.

```sh
./trace-desktop --repo /path/to/project
./trace-desktop --repo /path/to/project --line src/parser.go:42
./trace-desktop --repo /path/to/clone --review
```

Use a repository that already has Trace recordings or local Git notes.
The app never initializes a repository. Each launch reads the matching
tools from its installation directory, independent of the shell's Trace
version. Git must be on your PATH. Keep the application outside the
repository being inspected.

The Linux preview uses software rendering by default. Pass `--gpu` to
let WebKitGTK enable hardware acceleration on demand. This setting
applies only to that launch.

With `--line` alone the current directory must be the checkout root.
Use a repository-relative path. The file must appear in the current
Trace file list. In the app, press Ctrl+P, type a filename or
`src/parser.go:42`, and press Enter to open the first match.

Press Ctrl+F to search the entire displayed file, including lines on other
pages. Type a literal phrase, use **Aa** for case-sensitive matching and
press Enter or Shift+Enter to jump between matching lines. The count is
by line. Navigation wraps at either end. Search covers the same redacted
text as the viewer. When the working file changes, refresh before continuing.

**Origin** shows where a selected line came from. A shared note can
show a match to a commit before a merge, a link to a turn based on
timing, or both. Each is labelled as an inference even for a valid
signature. The app can read 0.0.3 recordings without migrating them.
**Preview revert**
checks the entire edit from that step in the selected file. The patch
cannot be applied in this app. **Impact** lists candidate tests from an
existing Graph index. **Memory** searches the existing local Brain index.
Choose **Review decisions** to compare notes side by side. You can also
open **Review memory decisions** from the command palette. Filter by
project or current file, then by the last 7 days, 30 days or all time.
Use the arrow keys in the comparison list and expand **Source IDs and
timestamps** to check when each decision applied and when it was saved.
The review flags possible changes, exceptions, conflicts and matching
notes. **Replacement request** means that a note asks to replace the
earlier tool. The requested tool stays a proposal until there is
separate evidence of a change. It never updates the index or queues
an action. Check the original evidence before acting on any inference.

**Check a decision against code**

Select a line with exact turn attribution and open **Memory → Review
decisions**. If the pair has an eligible extracted claim, choose **Check
selected line**. Desktop compares the recorded session, turn, step and
path. When one source matches, **Open line origin** returns you to the
same line. A commit appears only when Trace has one for that line. There
may be a shared turn even when no commit is available.

A match connects records. Review the code and the destination branch
separately before concluding that the change was implemented or merged.
Manual notes, missing imports, ambiguous matches and interrupted turns
cannot establish the link. A changed file or comparison needs a refresh.
The check runs on demand in the local view and leaves the indexes intact.
The disposable example uses line 1 of `test/delivery.test.ts`. Look for
the Jest and Vitest comparison.

This preview includes Brain's second set of extraction rules. Older
versions could treat “Use X instead of Y for formatting” as proof of
an existing decision. Review ignores those older automatic claims.
Running Brain setup, refresh or `trace-brain facts extract` separately
can retract a mistaken automatic claim. The original note and manual
assertions are preserved.

Choose **Shared notes** to pin the committed view. Refresh to see a new
turn, changed file or newer commit.

Launch with `--review` to restrict the entire window to shared notes,
including after changing folders. Start a new window without that
flag to see local history again.

| Shortcut | Action |
| --- | --- |
| Ctrl+K | Show commands |
| Ctrl+O, Ctrl+W | Open or close a repository |
| Ctrl+P, Ctrl+G | Filter recent files or go to a line |
| Ctrl+B | Show or hide the file list. Ctrl+P always reopens it. |
| Alt+Z | Toggle soft wrapping without changing source line numbers |
| Ctrl+F | Find text throughout this file |
| Enter or F3, Shift+Enter or Shift+F3 | Next or previous matching line while Find is open |
| Ctrl+1, 2, 3 | Switch to Origin, Impact or Memory |
| Alt+Left, Alt+Right | Navigate between visited files and jumps |
| Ctrl+R | Refresh the current view |

On macOS use Command in place of Ctrl. The browser shows up to 100
recently edited or noted files, subject to Trace's path exclusions.

## Build from source

This module uses Go 1.26 with the Go 1.27.5 toolchain and Wails v2.
The frontend is embedded. No Node installation is needed to build or
run the app. On Linux install a C compiler, `pkg-config`, GTK 3 and
WebKitGTK 4.1 development packages. Debian-family package names include
`libgtk-3-dev` and `libwebkit2gtk-4.1-dev`. On Windows the application
uses WebView2. See [Wails](https://github.com/wailsapp/wails) for platform
prerequisites.

```sh
go mod download
make build
make run TOOLS=/absolute/path/to/matched/bin
```

The CLI needs the line history dashboard from
[trace-cli #66](https://github.com/UseTrace-SI/trace-cli/pull/66).
[tools.lock.json](tools.lock.json) records the three tested revisions.
Use a trusted tool directory. Supplying `--tools` selects programs to
execute on your machine.

## Verify

```sh
make check
make integration TOOLS=/absolute/path/to/matched/bin
make ui-test
```

Checks require Python 3 and Node 22 or newer. Integration uses a new
temporary Git repository and simulated Claude Code hooks. It runs the
three real Trace tools, compares the checkout, index and Git refs before
and after inspection and removes only the test directory. It uses no
provider or GitHub account. The UI test uses an isolated Chrome profile
and a simulated desktop bridge. Set `CHROME_BIN` if your browser is in
a different location. Its development dependencies live in `test/ui`.

To explore a disposable example, choose a new directory in a private
location. It will contain the fixture, a test identity and a separate
notes-only clone. Never publish the example folder.

```sh
python3 -B scripts/fixture.py /tmp/trace-example --tools /absolute/path/to/matched/bin
./dist/linux_amd64/trace-desktop --tools /absolute/path/to/matched/bin --repo /tmp/trace-example/parcel-service
```

## Package

On a Mac with Xcode command line tools, run the following commands to
build a universal app, check its signatures, and exercise a test checkout
in a real window. This fetches only the three public tool revisions in
`tools.lock.json` and their version tags. Add `--sources /path/to/parent`
to use clean, pre-existing checkouts.

```sh
go mod download
python3 -B scripts/native.py --output dist/mac
python3 -B scripts/native_smoke.py dist/mac dist/mac-check.json
```

On Linux the same builder creates four executables for the host architecture.
Use a new output directory for each build. Run the smoke test on an
isolated display with Xvfb, xauth, xdotool and dbus-run-session.

```sh
python3 -B scripts/native.py --output dist/native
xvfb-run -a -s "-screen 0 1480x960x24 -nolisten tcp" dbus-run-session -- \
  python3 -B scripts/native_smoke.py dist/native dist/linux-check.json
```

Use the matching local stack archive and its independently verified
digest. For Linux, add `--deb` to also create a Debian preview. Packaging
verifies the archive members, source revisions, stack version, timestamp,
target and module licenses.

When refreshing the pinned tools, copy `version` and `built_at` from
the coordinated build's `stack.json` into `STACK_VERSION` and `BUILD_TIME`
in `scripts/package.py`. Native builds use the same values. A different
timestamp changes the CLI binary even when the commit is identical.

```sh
python3 -B scripts/package.py --desktop dist/linux_amd64/trace-desktop \
  --bundle "$ARCHIVE" --sha256 "$EXPECTED_SHA256" --output dist/packages
```

See [design and limits](docs/design.md) and [the packaged guide](packaging/START.md).
Desktop source follows the [Apache 2.0 license](LICENSE). The bundled
fonts include their own license files under `frontend/fonts`.
