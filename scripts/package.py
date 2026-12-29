#!/usr/bin/env python3
"""Package a native window with an already verified local Trace CLI archive."""
import argparse
from datetime import datetime, timezone
import gzip
import hashlib
import io
import json
import os
from pathlib import Path
import re
import stat
import subprocess
import tarfile
import tempfile
import zipfile

ROOT = Path(__file__).resolve().parents[1]
VERSION = (ROOT/'VERSION').read_text().strip()
# The coordinated CLI embeds the stack timestamp in its version string.
# Match these values to stack.json when refreshing tools.lock.json.
STACK_VERSION = '0.0.4'
BUILD_TIME = '2026-12-29T07:33:42.000Z'
if not re.fullmatch(r'\d+\.\d+\.\d+(?:-preview\.\d+)?', VERSION):
    raise SystemExit('Invalid desktop version')
GO_LICENSE = re.compile(r'^(licen[cs]e|notice|copying|unlicense|patents)([._-][A-Za-z0-9._-]*)?$', re.I)


def check(condition, message):
    if not condition:
        raise SystemExit(message)


def sha(data):
    return hashlib.sha256(data).hexdigest()


def go(*args, cwd=ROOT):
    return subprocess.check_output(['go', *args], cwd=cwd, text=True,
                                   env=dict(os.environ, GOPROXY='off')).strip()


def linked_modules(exe, target, root, revision=None):
    build = go('version', '-m', str(exe))
    fields = [line.split() for line in build.splitlines() if line.strip()]
    modules = {f[1]: f[2] for f in fields if f[0] == 'dep'}
    flags = [f[1] for f in fields if f[0] == 'build']
    system, arch = target.split('/')
    check('GOOS='+system in flags and 'GOARCH='+arch in flags, 'Wrong target for '+exe.name)
    if revision:
        check('vcs.revision='+revision in flags and 'vcs.modified=false' in flags,
              'Unverified source for '+exe.name)
    else:
        check('github.com/wailsapp/wails/v2' in modules, 'Missing Wails dependency')
        check(any('production' in f for f in flags), 'A production-tagged build is required')
    dirs = go('list', '-m', '-f', '{{.Path}}\t{{.Version}}\t{{.Dir}}', *sorted(modules), cwd=root)
    records = []
    for line in dirs.splitlines():
        name, version, folder = line.split('\t')
        check(version == modules[name] and folder, 'Unexpected module '+name)
        records.append((name, version, Path(folder)))
    check(len(records) == len(modules), 'Missing Go module directories')
    return records


def licenses(records):
    text = []
    runtime = ('Go', go('env', 'GOVERSION'), Path(go('env', 'GOROOT')))
    for name, version, folder in [runtime] + sorted(set(records)):
        files = [p for p in sorted(folder.iterdir()) if GO_LICENSE.match(p.name)
                 and not p.is_symlink() and p.is_file()]
        check(any(p.name.lower().startswith(('licen', 'copying', 'unlicense')) for p in files),
              'Missing license for '+name)
        text.append('='*72+'\n'+name+' '+version)
        for p in files:
            text.extend([p.name, p.read_text(encoding='utf-8')])
    return text


def notices(exe, target):
    records = linked_modules(exe, target, ROOT)
    modules = {name: version for name, version, _ in records}
    text = ['Trace Desktop '+VERSION, 'Go dependencies and included fonts']
    text.extend(licenses(records))
    for p in sorted((ROOT/'frontend/fonts').glob('*-OFL.txt')):
        text.extend([p.name, p.read_text(encoding='utf-8')])
    return '\n\n'.join(text).encode(), modules


def check_stack(stack):
    check(stack.get('version') == STACK_VERSION, 'Stack version differs from the native build')
    check(stack.get('built_at') == BUILD_TIME, 'Stack timestamp differs from the native build')


def read_cli(archive, digest, system):
    check(sha(archive.read_bytes()) == digest, 'CLI archive checksum mismatch')
    ext = '.exe' if system == 'windows' else ''
    binaries = {name+ext for name in ('trace', 'trace-graph', 'trace-brain')}
    members = binaries | {'stack.json', 'THIRD_PARTY_NOTICES', 'LICENSE'}
    if system == 'windows':
        with zipfile.ZipFile(archive) as z:
            check(sorted(z.namelist()) == sorted(members), 'Unexpected Windows files')
            check(all(i.file_size < 100*1024**2 for i in z.infolist()), 'Oversized member')
            blobs = {name: z.read(name) for name in members}
    else:
        with tarfile.open(archive, 'r:gz') as z:
            check(sorted(z.getnames()) == sorted(members), 'Unexpected CLI files')
            check(all(i.isfile() and i.size < 100*1024**2 for i in z.getmembers()), 'Invalid tar member')
            blobs = {name: z.extractfile(name).read() for name in members}
    check(blobs['LICENSE'] == (ROOT/'LICENSE').read_bytes(), 'Include both licenses if the terms differ')
    return blobs, binaries


def portable(dest, members, binaries, epoch, windows):
    if windows:
        with zipfile.ZipFile(dest, 'w', compression=zipfile.ZIP_DEFLATED, compresslevel=9) as z:
            for name, data in sorted(members.items()):
                entry = zipfile.ZipInfo('trace-desktop/'+name, datetime.fromtimestamp(epoch, timezone.utc).timetuple()[:6])
                entry.create_system = 3
                entry.external_attr = (stat.S_IFREG | (0o755 if name in binaries else 0o644)) << 16
                z.writestr(entry, data, compress_type=zipfile.ZIP_DEFLATED, compresslevel=9)
        with zipfile.ZipFile(dest) as z:
            check(all(z.read('trace-desktop/'+n) == data for n, data in members.items()), 'ZIP mismatch')
    else:
        with dest.open('wb') as out, gzip.GzipFile(filename='', fileobj=out, mode='wb', mtime=epoch) as gz:
            with tarfile.open(mode='w|', fileobj=gz) as tar:
                for name, data in sorted(members.items()):
                    entry = tarfile.TarInfo('trace-desktop/'+name)
                    entry.mode = 0o755 if name in binaries else 0o644
                    entry.size, entry.mtime = len(data), epoch
                    tar.addfile(entry, io.BytesIO(data))
        with tarfile.open(dest, 'r:gz') as tar:
            check(all(tar.extractfile('trace-desktop/'+n).read() == data for n, data in members.items()), 'Tar mismatch')


def deb(dest, members, binaries, epoch, arch):
    with tempfile.TemporaryDirectory(prefix='trace-desktop-') as directory:
        root = Path(directory)
        def add(name, data, mode=0o644):
            path = root/name
            path.parent.mkdir(parents=True, exist_ok=True)
            path.write_bytes(data)
            path.chmod(mode)
        for name, data in members.items():
            add('opt/trace-desktop/'+name, data, 0o755 if name in binaries else 0o644)
        add('usr/share/applications/trace-desktop.desktop', (ROOT/'packaging/trace-desktop.desktop').read_bytes())
        add('usr/share/icons/hicolor/256x256/apps/trace-desktop.png', members['icon.png'])
        add('usr/share/doc/trace-desktop/copyright',
            b'\n'.join(members[f] for f in ('LICENSE','DESKTOP_NOTICES','THIRD_PARTY_NOTICES')))
        control = f"""Package: trace-desktop
Version: {VERSION.replace('-', '~')}
Architecture: {arch}
Section: devel
Priority: optional
Maintainer: Trace Desktop local preview <root@localhost>
Depends: git, libc6 (>= 2.34), libgtk-3-0 | libgtk-3-0t64, libwebkit2gtk-4.1-0
Description: Local line attribution and impact review for Trace
 Inspect saved agent turns or shared Git notes. Includes matching CLI tools.
"""
        add('DEBIAN/control', control.encode())
        for path in root.rglob('*'):
            if path.is_dir():
                path.chmod(0o755)
        root.chmod(0o755)
        subprocess.run(['dpkg-deb', '--root-owner-group', '-Zxz', '-z4', '--build', root, dest],
                       env=dict(os.environ, SOURCE_DATE_EPOCH=str(epoch)), check=True)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--desktop', required=True, type=Path)
    parser.add_argument('--bundle', required=True, type=Path)
    parser.add_argument('--sha256', required=True, help='expected checksum of the coordinated CLI archive')
    parser.add_argument('--output', type=Path, default=ROOT/'dist')
    parser.add_argument('--deb', action='store_true')
    args = parser.parse_args()
    exe, archive = args.desktop.resolve(), args.bundle.resolve()
    system = 'windows' if archive.name.endswith('.zip') else 'linux'
    blobs, binaries = read_cli(archive, args.sha256, system)
    stack = json.loads(blobs['stack.json'])
    check_stack(stack)
    target = stack['target']
    osname, arch = target.split('/')
    check(osname == system and arch in ('amd64', 'arm64'), 'Unsupported archive')
    check(system == 'linux' or not args.deb, 'Debian packages require a Linux target')
    pins = json.loads((ROOT/'tools.lock.json').read_text())
    for name, revision in pins.items():
        source = stack['sources'][name]
        check(source['commit'] == revision and not source['dirty'], 'CLI revision mismatch for '+name)
    binary = 'trace-desktop'+('.exe' if system == 'windows' else '')
    blobs[binary] = exe.read_bytes()
    binaries.add(binary)
    blobs['icon.png'] = (ROOT/'frontend/icon.png').read_bytes()
    blobs['START.md'] = (ROOT/'packaging/START.md').read_bytes()
    blobs['DESKTOP_NOTICES'], modules = notices(exe, target)
    manifest = {'version': VERSION, 'target': target, 'channel': 'local-preview',
                'tools': pins, 'bundle_sha256': args.sha256,
                'wails': modules['github.com/wailsapp/wails/v2']}
    blobs['desktop.json'] = (json.dumps(manifest, indent=2)+'\n').encode()
    blobs['SHA256SUMS'] = ''.join(sha(data)+'  '+name+'\n' for name,data in sorted(blobs.items())).encode()
    dest = args.output.resolve()
    dest.mkdir(parents=True, exist_ok=True)
    base = 'trace-desktop_'+VERSION+'_'+system+'_'+arch
    epoch = int(datetime.fromisoformat(stack['built_at'].replace('Z', '+00:00')).timestamp())
    with tempfile.TemporaryDirectory(dir=dest) as stage:
        tmp = Path(stage)
        portable(tmp/(base+('.zip' if system == 'windows' else '.tar.gz')), blobs, binaries, epoch, system == 'windows')
        if args.deb:
            deb(tmp/(base+'.deb'), blobs, binaries, epoch, arch)
        for path in sorted(tmp.iterdir()):
            print(sha(path.read_bytes()), path.name)
            path.replace(dest/path.name)


if __name__ == '__main__':
    main()
