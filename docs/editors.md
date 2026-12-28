# Ask from your editor

In the 0.0.4 source preview, the optional [Trace Line History extension](../editors/vscode/README.md)
opens a read-only panel in VS Code. Save the file, put the cursor on
a line and run **Trace: Inspect Working Line**. Choose **Trace: Review
Committed Line** to read a teammate's claims from local Git notes.

You can also use terminal tasks without installing an extension. They run
[`trace explain`](cli.md#why-a-line-is-there) for the line under the cursor and
show the answer in the editor's terminal. They need `trace` on the `PATH` of the
editor. The answer comes from the file on disk, so save it first.

The settings follow the editors' documentation of 23 December 2026. A test runs
the commands from this page with the variables filled in.

## VS Code

Run **Tasks: Open User Tasks** from the Command Palette and add the task. In
`.vscode/tasks.json` it works for one repository.

```json
{
  "version": "2.0.0",
  "tasks": [
    {
      "label": "Trace: explain this line",
      "type": "process",
      "command": "trace",
      "args": ["explain", "${file}:${lineNumber}"],
      "options": { "cwd": "${fileDirname}" },
      "presentation": { "reveal": "always", "clear": true },
      "problemMatcher": []
    }
  ]
}
```

**Tasks: Run Task** starts it. For a key, add this to `keybindings.json` and
choose one that is free:

```json
{
  "key": "ctrl+alt+y",
  "command": "workbench.action.tasks.runTask",
  "args": "Trace: explain this line",
  "when": "editorTextFocus"
}
```

### Open the local dashboard at the cursor

For the 0.0.4 source preview, open the repository root as the workspace
folder. The optional [dashboard tasks](dashboard-tasks.json) run Trace
directly with the [relative file and cursor line](https://code.visualstudio.com/docs/reference/variables-reference).
Add the two entries to your existing [VS Code tasks](https://code.visualstudio.com/docs/debugtest/tasks)
or use the file as `.vscode/tasks.json` in a project without one. Keep
the repository root as the task's working directory. Select **Run Task**
and choose one of the following.

- **Trace: inspect this working line** opens [line history](cli.md#line-history).
  Save the file first. Choose a file changed in a recorded turn.
- **Trace: review this committed line** opens shared attribution. It uses
  the same line number in the launch commit. If local edits moved the
  line, verify the displayed code before relying on the claim.

Open the private localhost URL in the task terminal. Stop the task with
Ctrl+C when finished. Both dashboard tasks were run in VS Code 1.151.1
on Linux with a checkout containing spaces in its name. The task tests
checked the working directory, relative path, line number and review flag.

## Cursor

Cursor is based on VS Code and can import its settings and keyboard shortcuts.
Its documentation does not mention tasks, so check that the task above starts
there.

## Zed

Run **zed: open tasks** and add the task. **zed: open project tasks** adds it for
one project.

```json
[
  {
    "label": "Trace: explain this line",
    "command": "trace",
    "args": ["explain", "$ZED_FILE:$ZED_ROW"],
    "cwd": "$ZED_DIRNAME",
    "reveal": "always"
  }
]
```

**task: spawn** starts it. For a key, add this to `keymap.json`:

```json
[
  {
    "context": "Workspace",
    "bindings": {
      "ctrl-alt-y": ["task::Spawn", { "task_name": "Trace: explain this line" }]
    }
  }
]
```

## Agents in the editor

An agent that uses Trace's [MCP server](mcp.md) can call `explain_line` before
it changes a line. To record what an agent does in Zed or a JetBrains IDE, see
[ACP](acp.md).
