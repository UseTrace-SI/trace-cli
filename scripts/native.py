#!/usr/bin/env python3
"""Build a self-contained universal Mac app or a native Linux test directory."""
import argparse
import json
import os
from pathlib import Path
import plistlib
import re
import shutil
import subprocess
import tempfile
import zipfile

from package import ROOT, VERSION, check, go, licenses, linked_modules, notices, sha


# The stable build time is part of the CLI's version string. The source commits
# in tools.lock.json identify the actual preview code for each program.
STACK_VERSION = '0.0.4'
BUILD_TIME = '2026-12-29T03:06:07.000Z'
TOOLS = {'trace-cli': 'trace', 'trace-brain': 'trace-brain', 'trace-graph': 'trace-graph'}
PINS = json.loads((ROOT/'tools.lock.json').read_text())
ARCH = {'arm64': 'arm64', 'amd64': 'x86_64'}
APP = 'Trace Desktop.app'
MINIMUM_MACOS = '13.0'
PROGRAMS = ['trace-desktop', *TOOLS.values()]


def run(*cmd, cwd=ROOT, **env):
    subprocess.run(cmd, check=True, cwd=cwd, env={**os.environ, **env})


def sources(base, fetch):
    check(set(PINS) == set(TOOLS), 'Expected exactly the three Trace tool revisions')
    for repo, revision in PINS.items():
        check(re.fullmatch('[a-f0-9]{40}', revision), 'A full commit ID is required')
        directory = base/repo
        if fetch:
            directory.mkdir()
            run('git', 'init', '-q', cwd=directory)
            # Include the ancestral version tag for reproducible Go module metadata.
            tag = 'refs/tags/'+('v1.1.0-solo.4' if repo == 'trace-cli' else 'v0.0.1')
            run('git', 'fetch', '-q', '--no-tags', 'https://github.com/UseTrace-SI/'+repo+'.git',
                revision, tag+':'+tag, cwd=directory, GIT_TERMINAL_PROMPT='0')
            run('git', 'checkout', '-q', '--detach', revision, cwd=directory)
        actual = subprocess.check_output(['git', 'rev-parse', 'HEAD'], cwd=directory, text=True).strip()
        check(actual == revision, 'Unexpected revision for '+repo)
        check((directory/'LICENSE').read_bytes() == (ROOT/'LICENSE').read_bytes(), 'Unexpected license')


def build(system, arch, base, dest):
    target = system+'/'+arch
    dest.mkdir()
    env = dict(GOOS=system, GOARCH=arch, GOWORK='off')
    if system == 'darwin':
        env['MACOSX_DEPLOYMENT_TARGET'] = MINIMUM_MACOS
    run('make', 'build', 'OUT='+str(dest/'gui'), CGO_ENABLED='1', **env)
    exe = dest/'trace-desktop'
    (dest/'gui'/(system+'_'+arch)/exe.name).replace(exe)
    check(exe.is_file(), 'Desktop build missing')
    other = []
    for repo, name in TOOLS.items():
        location = base/repo
        symbol = 'main.version' if name == 'trace' else f'github.com/UseTrace-SI/{repo}/internal/cli.Version'
        flags = f'-s -w -X {symbol}={STACK_VERSION}'
        if name == 'trace':
            flags += f' -X main.commit={PINS[repo]} -X main.date={BUILD_TIME}'
        run('go', 'build', '-trimpath', '-ldflags', flags, '-o', dest/name, './cmd/'+name,
            cwd=location, CGO_ENABLED='0', **env)
        other.extend(linked_modules(dest/name, target, location, PINS[repo]))
    desktop, modules = notices(exe, target)
    tools = ['Trace, Trace Brain and Trace Graph '+STACK_VERSION, *licenses(other)]
    return {
        'DESKTOP_NOTICES': desktop,
        'THIRD_PARTY_NOTICES': '\n\n'.join(tools).encode(),
        'wails': modules['github.com/wailsapp/wails/v2']
    }


def icons(tmp, dest):
    folder = tmp/'Trace.iconset'
    folder.mkdir()
    for size in (16, 32, 128, 256, 512):
        for scale, suffix in ((1, ''), (2, '@2x')):
            pixels = str(size * scale)
            run('sips', '-z', pixels, pixels, ROOT/'frontend/icon.png',
                '--out', folder/f'icon_{size}x{size}{suffix}.png')
    run('iconutil', '-c', 'icns', folder, '-o', dest)


def sign(path):
    run('codesign', '--force', '--sign', '-', '--timestamp=none', path)


def verify_app(app):
    run('codesign', '--verify', '--strict', '--deep', '--verbose=2', app)
    for name in PROGRAMS:
        executable = app/'Contents/MacOS'/name
        run('lipo', executable, '-verify_arch', 'x86_64', 'arm64')
        run('codesign', '--verify', '--strict', executable)


def macos(tmp, dest, source):
    app = tmp/APP
    binaries, resources = app/'Contents/MacOS', app/'Contents/Resources'
    for folder in (binaries, resources):
        folder.mkdir(parents=True)
    # Compare the two dependency sets before sharing a single set of notices.
    metadata = [build('darwin', arch, source, tmp/arch) for arch in ARCH]
    check(metadata[0] == metadata[1], 'Architectures require separate dependency notices')
    for name in PROGRAMS:
        run('lipo', '-create', *(tmp/arch/name for arch in ARCH), '-output', binaries/name)
        (binaries/name).chmod(0o755)
        if name != 'trace-desktop':
            sign(binaries/name)
    info = {
        'CFBundleIdentifier': 'si.usetrace.desktop',
        'CFBundleName': 'Trace Desktop', 'CFBundleDisplayName': 'Trace Desktop',
        'CFBundleExecutable': 'trace-desktop', 'CFBundleIconFile': 'Trace.icns',
        'CFBundlePackageType': 'APPL', 'CFBundleInfoDictionaryVersion': '6.0',
        'CFBundleVersion': VERSION.partition('-preview.')[2] or VERSION,
        'CFBundleShortVersionString': VERSION.split('-')[0],
        'LSMinimumSystemVersion': MINIMUM_MACOS, 'NSHighResolutionCapable': True,
        'NSPrincipalClass': 'NSApplication', 'NSHumanReadableCopyright': 'Apache License 2.0',
        'LSApplicationCategoryType': 'public.app-category.developer-tools',
    }
    (app/'Contents/Info.plist').write_bytes(plistlib.dumps(info))
    icons(tmp, resources/'Trace.icns')
    shutil.copyfile(ROOT/'LICENSE', resources/'LICENSE')
    shutil.copyfile(ROOT/'packaging/MACOS.md', resources/'START.md')
    for name in ('DESKTOP_NOTICES', 'THIRD_PARTY_NOTICES'):
        (resources/name).write_bytes(metadata[0][name])
    manifest = {
        'version': VERSION, 'target': 'darwin/universal', 'tools': PINS,
        'architectures': list(ARCH.values()), 'channel': 'local-preview',
        'signing': 'ad-hoc', 'minimum_macos': MINIMUM_MACOS, 'wails': metadata[0]['wails'],
        'inputs_sha256': {arch: hashes(tmp/arch) for arch in ARCH},
    }
    (resources/'desktop.json').write_text(json.dumps(manifest, indent=2)+'\n')
    sign(app)
    verify_app(app)
    archive = dest/f'trace-desktop_{VERSION}_darwin_universal.zip'
    with zipfile.ZipFile(archive, 'x', zipfile.ZIP_DEFLATED, compresslevel=9) as z:
        for path in sorted(app.rglob('*')):
            check(not path.is_symlink(), 'Unexpected bundle link')
            if path.is_file():
                z.write(path, path.relative_to(tmp))
    print(sha(archive.read_bytes()), archive.name)


def hashes(folder):
    return {name: sha((folder/name).read_bytes()) for name in PROGRAMS}


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--sources', type=Path, help='existing directory of three pinned checkouts')
    parser.add_argument('--output', type=Path, required=True, help='new directory for this build')
    args = parser.parse_args()
    system, arch = go('env', 'GOHOSTOS', 'GOHOSTARCH').splitlines()
    check(system in {'darwin', 'linux'} and arch in ARCH, 'Unsupported build host')
    dest = args.output.resolve()
    dest.mkdir(parents=True)
    with tempfile.TemporaryDirectory(prefix='trace-build-') as directory:
        tmp = Path(directory).resolve()
        source = args.sources.resolve() if args.sources else tmp
        sources(source, not args.sources)
        if system == 'darwin':
            macos(tmp, dest, source)
        else:
            build('linux', arch, source, tmp/arch)
            for name in PROGRAMS:
                shutil.copy2(tmp/arch/name, dest/name)
            print(json.dumps(hashes(dest), indent=2))


if __name__ == '__main__':
    main()
