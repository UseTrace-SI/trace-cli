#!/usr/bin/env python3
"""Create disposable simulated history, test the desktop bridge and clean up."""
import argparse
import os
from pathlib import Path
import subprocess
import tempfile
from fixture import create

root = Path(__file__).resolve().parents[1]
parser = argparse.ArgumentParser(description=__doc__)
parser.add_argument('--tools', type=Path, required=True)
args = parser.parse_args()
tools = args.tools.resolve()
with tempfile.TemporaryDirectory(prefix='trace-desktop-') as directory:
    base = Path(directory)/'two views'
    create(base, tools, extended=True)
    repository = base/'parcel-service'

    def snapshot():
        files = ['src/delivery.ts', 'src/transport.ts', 'src/types.ts', 'test/delivery.test.ts',
                 '.trace/brain/memory.db']
        source = [(repository/path).read_bytes() for path in files]
        index = subprocess.check_output(['git', 'ls-files', '--stage'], cwd=repository)
        refs = subprocess.check_output(['git', 'show-ref'], cwd=repository)
        return source, index, refs

    before = snapshot()
    subprocess.run(['go', 'test', '-buildvcs=false', '-race', '-count=1', '-v', './...'],
                   cwd=root, check=True,
                   env=dict(os.environ, TRACE_DESKTOP_FIXTURE=str(base),
                            TRACE_DESKTOP_TOOLS=str(tools)))
    if snapshot() != before or (base/'notes-only'/'.trace/trace.db').exists():
        raise SystemExit('Inspection changed checkout state')
    print('Source, Brain database, index and refs unchanged. Notes review stayed recorder-free.')
