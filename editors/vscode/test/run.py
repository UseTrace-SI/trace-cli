"""Test the editor client against a built Trace CLI on disposable data."""
import argparse
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile

HERE = Path(__file__).resolve().parent
CLI = HERE.parents[2]
sys.path.insert(0, str(CLI / 'scripts'))
from check_line_history import Trial  # noqa: E402


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--trace', type=Path, required=True)
    parser.add_argument('--code', type=Path, help='Optional path to the VS Code desktop executable.')
    args = parser.parse_args()
    with tempfile.TemporaryDirectory(prefix='tr-ed-') as folder:
        trial = Trial(folder, args.trace)
        trial.prepare()
        trial.local_squash()
        # Keep a second recorder with no overlapping formatting edit.
        adjacent = trial.base / 'adjacent'
        adjacent.mkdir()
        clean = Trial(adjacent, args.trace)
        clean.prepare(format_line=False)
        env = trial.env()
        subprocess.run(['node', HERE / 'integration.js', trial.trace, clean.author, trial.reader, trial.author],
                       env=env, check=True, timeout=120)
        if args.code:
            # Launch only the generated fixture, with clean user data and no
            # external extensions. Use the desktop binary, not the CLI shim.
            for key in ('DISPLAY', 'XAUTHORITY', 'XDG_RUNTIME_DIR', 'WAYLAND_DISPLAY'):
                if key in os.environ:
                    env[key] = os.environ[key]
            workspace = trial.base / 'example.code-workspace'
            config = trial.base / 'user' / 'User'
            config.mkdir(parents=True)
            (config / 'settings.json').write_text(json.dumps({
                'telemetry.telemetryLevel': 'off', 'git.enabled': False, 'extensions.autoCheckUpdates': False,
                'extensions.autoUpdate': False, 'workbench.startupEditor': 'none'
            }), encoding='utf-8')
            workspace.write_text(json.dumps({
                'folders': [{'path': str(clean.author), 'name': 'Author'},
                            {'path': str(trial.reader), 'name': 'Reviewer'},
                            {'path': str(trial.author), 'name': 'Formatted'}]
            }), encoding='utf-8')
            subprocess.run([args.code.resolve(), '--user-data-dir=' + str(trial.base / 'user'),
                            '--extensions-dir=' + str(trial.base / 'extensions'),
                            '--extensionDevelopmentPath=' + str(HERE.parent),
                            '--extensionTestsPath=' + str(HERE / 'host.js'),
                            # Only the synthetic workspace and this disposable profile.
                            '--disable-workspace-trust', '--disable-gpu', '--disable-updates',
                            '--skip-welcome', '--skip-release-notes',
                            workspace], env=env, check=True, timeout=120)
        trial.finish('passed')


if __name__ == '__main__':
    main()
