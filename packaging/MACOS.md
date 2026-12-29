# Trace Desktop for Mac

This universal preview runs on Apple Silicon and Intel Macs with macOS
13 or later. It uses the system WebKit and needs Git. The application
includes its own matching Trace CLI, Brain and Graph programs.

Unzip the archive and keep **Trace Desktop.app** intact. Move the entire
app into Applications and open it. This development build has an ad hoc
signature. It has no Apple Developer ID signature or notarization.
macOS may block a downloaded copy. Use a build from reviewed source or
wait for a notarized build if your Mac requires one.

Choose **Open repository** to explore a recorded Git checkout. For a
clone with existing Trace notes, choose **Review shared notes**. Click
a line to see its origin, preview the corresponding change or look for
tests and memories in existing indexes. Preview does not apply changes.

Open **Memory → Review decisions** to compare project or file decisions
against their earlier evidence. Choose a date range and expand **Source
IDs and timestamps** to inspect the references. This view is local and
read-only. Shared notes mode keeps private memories hidden.

| Keys | Action |
|---|---|
| ⌘O or ⌘W | Open or close a repository |
| ⌘P or ⌘G | Filter the file list or jump to a line |
| ⌘F | Find text across the entire file |
| Return or Shift+Return | Go to the next or previous match |
| ⌘1, ⌘2, ⌘3 | Open Origin, Impact or Memory |
| ⌘B or Option+Z | Toggle the sidebar or line wrapping |
| ⌘R | Refresh local history |
| ⌘K | Show commands |
| ⌘Q | Quit the app |

To open an existing checkout in a dedicated shared review window,
launch the app from Terminal.

```sh
open -n "/Applications/Trace Desktop.app" --args --repo /path/to/checkout --review
```

The review flag restricts the entire window to committed notes. Only open
trusted checkouts. Git signature checks identify keys. Inferred links
are labelled separately. The preview never initializes a checkout.
