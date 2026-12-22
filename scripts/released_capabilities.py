#!/usr/bin/env python3
"""Record what a published binary can do, once per release.

    python3 scripts/released_capabilities.py path/to/released/trace

It asks the binary itself (`trace version --json`) and adds what changed since
the release before it to internal/cli/testdata/released.json. The capability
file in docs/ takes the "since" of every command and flag from there.
"""
import json
import os
import pathlib
import re
import subprocess
import sys
import tempfile

FILE = pathlib.Path(__file__).resolve().parent.parent / 'internal' / 'cli' / 'testdata' / 'released.json'


def main():
    if len(sys.argv) != 2:
        raise SystemExit(__doc__)
    with tempfile.TemporaryDirectory() as home:
        env = {'PATH': os.defpath, 'HOME': home, 'TRACE_HOME': home + '/trace', 'TRACE_COMPANIONS': '0'}
        binary = pathlib.Path(sys.argv[1]).resolve()
        manifest = json.loads(subprocess.run([str(binary), 'version', '--json'], env=env, cwd=home, capture_output=True, check=True).stdout)
    version, commit = manifest['version'], manifest['commit']
    if not re.fullmatch(r'\d+\.\d+\.\d+', version) or not re.fullmatch(r'[0-9a-f]{40}', commit):
        raise SystemExit(f'not a release build: {version} ({commit})')
    releases = json.loads(FILE.read_text()) if FILE.exists() else []
    if any(item['version'] == version for item in releases):
        raise SystemExit(f'{version} is already recorded')
    known = set()
    for item in releases:
        known = (known | set(item['added'])) - set(item['removed'])
    now = set(manifest['capabilities'])
    releases.append({'version': version, 'commit': commit, 'added': sorted(now - known), 'removed': sorted(known - now)})
    FILE.parent.mkdir(exist_ok=True)
    FILE.write_text(json.dumps(releases, indent=1) + '\n')
    print(f'{version}: {len(now)} capabilities, {len(now - known)} new, {len(known - now)} removed')


if __name__ == '__main__':
    main()
