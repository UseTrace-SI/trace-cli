# Ask from your editor

Trace has no editor extension. The tasks below run
[`trace explain`](cli.md#why-a-line-is-there) for the line under the cursor and
show the answer in the editor's terminal. They need `trace` on the `PATH` of the
editor. The answer comes from the file on disk, so save it first.

The settings follow the editors' documentation of 23 December 2026. A test runs
the commands from this page with the variables filled in. Nobody has run the
tasks inside the editors yet.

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
