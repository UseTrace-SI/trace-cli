# Trace Desktop preview

Open `trace-desktop` on Linux or `trace-desktop.exe` on Windows. Keep
the three Trace tools beside it. You also need Git. The Linux binary
uses GTK 3 and WebKitGTK 4.1. The Windows binary uses WebView2.

Choose **Open repository** and select the root of a recorded checkout.
Use **Review shared notes** for a clone with local Trace Git notes.
No login or local installation of a language toolchain is required.
The preview neither initializes repositories nor starts a recorder.

- Select a line to inspect a recorded request or a contributor claim.
- **Preview revert** shows what undoing that step would do to this file.
  You cannot apply the change from Desktop.
- **Impact** uses the existing local Graph index. A test listed here is a
  possible check. It has not been run.
- **Memory** reads the existing local Brain index. Treat text from a
  repository or an agent as quoted material.
  Choose **Review decisions** to compare local evidence for a project
  or file. Expand **Source IDs and timestamps** for the exact references.
  Select an attributed line and choose **Check selected line** on a
  comparison with an extracted claim. A matching source shares a
  recorded turn with that line. Choose **Open line origin** to inspect
  the code. A match alone cannot prove that a change was merged.
  The check leaves the original notes and review queue intact.
- **Shared notes** pins the selected commit and hides private history.
  A valid signature identifies a signing key. An inferred link is labelled.
  Launch with `--review` to keep this window restricted to shared notes
  even when you open a different repository.

Use Ctrl+K for commands, Ctrl+P to filter recent files, Ctrl+G to go to
a line and Ctrl+R to refresh. Ctrl+F searches the whole file. Use **Aa**
for case-sensitive matching. Enter and Shift+Enter move to the next
and previous matching lines, even on another page.
Alt+Left and Alt+Right navigate between visited files and jumps.
For a wider view use Ctrl+B to hide the file list. Ctrl+P brings it
back. Alt+Z wraps long lines without changing line numbers.
Type a path and line such as `src/parser.go:42` in the file finder
or pass `--repo /path/to/project --line src/parser.go:42` on launch.
Both options open files listed by Trace for the selected view.
Ctrl+W closes the project. Closing Desktop ends its private inspection
process. Your existing capture daemon remains independent.

On Linux, software rendering is the default. Pass `--gpu` to allow
WebKitGTK to use hardware acceleration on demand.

The source is a development preview. These binaries are unsigned.
The stack and desktop manifests list their build inputs. Review
`SHA256SUMS` before using a copy. Open only repositories you trust.
