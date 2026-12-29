#!/usr/bin/env python3
"""Exercise a native preview on an isolated macOS desktop or Linux Xvfb display."""
import argparse
import json
import os
from pathlib import Path
import subprocess as sp
import tempfile
import time

from fixture import create
from native import APP, hashes, verify_app
from package import VERSION, check, go, sha

MAC_WINDOW = """
import AppKit
import CoreGraphics
let pid = pid_t(CommandLine.arguments[1])!
let windows = CGWindowListCopyWindowInfo([.optionOnScreenOnly, .excludeDesktopElements],
                                         kCGNullWindowID) as? [[String:Any]] ?? []
guard windows.contains(where: {
    ($0[kCGWindowOwnerPID as String] as? Int32) == pid &&
    ($0[kCGWindowLayer as String] as? Int) == 0
}) else { print("No visible application window"); exit(1) }
guard let application = NSRunningApplication(processIdentifier: pid),
      application.terminate() else { print("Could not close window"); exit(1) }
"""


def children(pid):
    result = sp.run(['pgrep', '-P', str(pid)], text=True, capture_output=True)
    check(result.returncode in (0, 1), 'Could not inspect application children')
    return result.stdout.split()


def history_process(pid):
    for child in children(pid):
        command = sp.run(['ps', '-p', child, '-o', 'comm='], capture_output=True, text=True)
        if Path(command.stdout.strip()).name == 'trace':
            return child
    return None


def launch(system, tools, folder):
    project = folder/'fixture'
    create(project, tools, extended=True)
    process = sp.Popen([tools/'trace-desktop', '--repo', project/'parcel-service',
                        '--line', 'test/delivery.test.ts:218'], cwd=folder,
                       env=dict(os.environ, TRACE_OFFLINE='1', TRACE_NO_UPDATE_CHECK='1'))
    try:
        until = time.monotonic()+40
        while True:
            check(process.poll() is None, 'Early application exit')
            child = history_process(process.pid)
            if child:
                break
            check(time.monotonic() < until, 'The webview did not start the local history service')
            time.sleep(.2)
        time.sleep(2)
        check(child == history_process(process.pid), 'History service stopped early')
        if system == 'darwin':
            script = folder/'Window.swift'
            script.write_text(MAC_WINDOW)
            sp.run(['xcrun', 'swift', script, str(process.pid)], check=True, timeout=80)
        else:
            win = sp.check_output(['xdotool', 'search', '--all', '--onlyvisible', '--pid', str(process.pid),
                                   '--name', '^Trace Desktop$'], text=True).splitlines()[0]
            sp.run(['xdotool', 'windowfocus', '--sync', win, 'key', 'ctrl+q'], check=True, timeout=15)
        check(process.wait(timeout=20) == 0, 'Abnormal application exit')
        for _ in range(50):
            if sp.run(['ps', '-p', child], stdout=sp.DEVNULL).returncode == 1:
                break
            time.sleep(.1)
        else:
            raise RuntimeError('The application left its history service running')
    finally:
        if process.poll() is None:
            process.terminate()
            process.wait(timeout=10)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('folder', type=Path, help='output directory from scripts/native.py')
    parser.add_argument('receipt', type=Path)
    args = parser.parse_args()
    system, arch = go('env', 'GOHOSTOS', 'GOHOSTARCH').splitlines()
    result = {'target': system+'/'+arch, 'version': VERSION}
    with tempfile.TemporaryDirectory(prefix='smoke-') as where:
        tmp = Path(where).resolve()
        tools = args.folder.resolve()
        if system == 'darwin':
            zip_path = tools/f'trace-desktop_{VERSION}_darwin_universal.zip'
            result['archive_sha256'] = sha(zip_path.read_bytes())
            sp.run(['ditto', '-x', '-k', zip_path, tmp], check=True)
            verify_app(tmp/APP)
            tools = tmp/APP/'Contents/MacOS'
        expected = f'Trace Desktop {VERSION} ({system}/{arch})'
        actual = sp.check_output([tools/'trace-desktop', '--version'], text=True).strip()
        check(actual == expected, 'Wrong native application version or architecture')
        result['programs'] = hashes(tools)
        sp.run(['make', 'integration', 'TOOLS='+str(tools)], check=True)
        launch(system, tools, tmp)
        check(result['programs'] == hashes(tools), 'An executable changed')
        result.update(integration=True, window_visible=True, dashboard_started=True, clean_close=True)
        args.receipt.parent.mkdir(parents=True, exist_ok=True)
        args.receipt.write_text(json.dumps(result, indent=2)+'\n')
        print(actual, 'passed native window, history and shutdown checks.')


if __name__ == '__main__':
    main()
