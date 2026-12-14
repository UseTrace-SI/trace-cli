#!/usr/bin/env python3
"""Stage the qualified hosted bundle for GitHub publication without rebuilding."""
import argparse
import hashlib
import json
import pathlib
import re
import shutil
import tarfile
import tempfile
import urllib.request
import zipfile

ORIGIN = 'https://usetrace.si'
# The hosted origin's bot protection answered urllib's default "Python-urllib/3.x"
# agent with HTTP 403 (curl, an empty agent and a descriptive agent were accepted),
# so identify this tooling.
USER_AGENT = 'trace-cli-release/1 (+https://github.com/UseTrace-SI/trace-cli)'
# Cloudflare Workers serves these downloads as individual static assets.
MAX_RELEASE_ARCHIVE_BYTES = 25 * 1024 * 1024
REPOS = {'trace-cli', 'trace-brain', 'trace-graph', 'trace-platform'}
# The platform's bundle contract (trace-platform scripts/release-archive.mjs):
# the three programs, the embedded manifest and the licence notices.
BUNDLE_MEMBERS = {'trace', 'trace-brain', 'trace-graph', 'stack.json', 'LICENSE', 'THIRD_PARTY_NOTICES'}
WINDOWS_BUNDLE_MEMBERS = {'trace.exe', 'trace-brain.exe', 'trace-graph.exe', 'stack.json', 'LICENSE', 'THIRD_PARTY_NOTICES'}


class NoRedirect(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, *args, **kwargs):
        return None


def prepare(version, output, origin=ORIGIN):
    if not re.fullmatch(r'[0-9]+\.[0-9]+\.[0-9]+(?:-[0-9A-Za-z.-]+)?', version):
        raise ValueError('invalid release version')
    output = pathlib.Path(output)
    if output.exists():
        raise ValueError('output already exists; refusing to overwrite artifacts')
    opener = urllib.request.build_opener(NoRedirect)
    opener.addheaders = [('User-Agent', USER_AGENT)]

    def fetch(path, limit):
        with opener.open(origin + path, timeout=90) as response:
            if response.status != 200:
                raise ValueError('unexpected response status')
            value = response.read(limit + 1)
            if len(value) > limit:
                raise ValueError('download exceeds size budget')
            return value

    raw_stack = fetch('/stack.json', 65536)
    stack = json.loads(raw_stack)
    if stack.get('version') != version or stack.get('sync_protocol') != 2 or stack.get('companion_protocol') != 1:
        raise ValueError('hosted version or protocol mismatch')
    if set(stack.get('sources', {})) != REPOS:
        raise ValueError('incomplete source manifest')
    if not re.fullmatch(r'go[0-9]+\.[0-9]+\.[0-9]+', stack.get('go_toolchain', '')):
        raise ValueError('invalid compiler provenance')
    for name, source in stack['sources'].items():
        if source.get('dirty') is not False or not re.fullmatch(r'[a-f0-9]{40}', source.get('commit', '')):
            raise ValueError('unqualified source manifest')
        if name != 'trace-platform' and source.get('toolchain') != stack.get('go_toolchain'):
            raise ValueError('compiler provenance mismatch')
    unix_names = {f'trace_{version}_{os}_{arch}.tar.gz' for os in ('darwin', 'linux') for arch in ('arm64', 'amd64')}
    windows_names = {f'trace_{version}_windows_{arch}.zip' for arch in ('arm64', 'amd64')}
    artifacts = stack.get('artifacts', [])
    artifact_names = [a.get('name') for a in artifacts]
    if len(artifact_names) != len(set(artifact_names)):
        raise ValueError('incomplete target set')
    names = set(artifact_names)
    if names not in (unix_names, unix_names | windows_names):
        raise ValueError('incomplete target set')
    prefix = '/downloads/v' + version + '/'
    raw_checksums = fetch(prefix + 'checksums.txt', 8192)
    checksums = {}
    for line in raw_checksums.decode().splitlines():
        fields = line.split()
        if len(fields) != 2 or not re.fullmatch(r'[a-fA-F0-9]{64}', fields[0]):
            raise ValueError('invalid or ambiguous checksum inventory')
        filename = fields[1][1:] if fields[1].startswith('*') else fields[1]
        if filename not in names or filename in checksums:
            raise ValueError('invalid or ambiguous checksum inventory')
        checksums[filename] = fields[0].lower()
    if set(checksums) != names:
        raise ValueError('missing release checksum')
    output.parent.mkdir(parents=True, exist_ok=True)
    temporary = pathlib.Path(tempfile.mkdtemp(prefix='.coordinated-', dir=output.parent))
    try:
        for artifact in artifacts:
            name, size = artifact['name'], artifact.get('bytes')
            if type(size) is not int or not 0 < size <= MAX_RELEASE_ARCHIVE_BYTES:
                raise ValueError('invalid archive size')
            value = fetch(prefix + name, size)
            if len(value) != size or hashlib.sha256(value).hexdigest() != checksums[name]:
                raise ValueError('archive integrity mismatch')
            path = temporary / name
            path.write_bytes(value)
            if name.endswith('.zip'):
                with zipfile.ZipFile(path, 'r') as archive:
                    infos = archive.infolist()
                    if len(infos) != len(WINDOWS_BUNDLE_MEMBERS):
                        raise ValueError('unsafe or incomplete coordinated archive')
                    total = 0
                    seen = set()
                    for info in infos:
                        if info.is_dir() or not 0 <= info.file_size <= 64 * 1024 * 1024 or info.filename not in WINDOWS_BUNDLE_MEMBERS or info.filename in seen:
                            raise ValueError('unsafe or incomplete coordinated archive')
                        seen.add(info.filename)
                        total += info.file_size
                        if total > 128 * 1024 * 1024:
                            raise ValueError('oversized expanded archive')
                    if seen != WINDOWS_BUNDLE_MEMBERS:
                        raise ValueError('unsafe or incomplete coordinated archive')
                    if archive.getinfo('stack.json').file_size > 65536:
                        raise ValueError('oversized embedded manifest')
                    embedded = json.loads(archive.read('stack.json'))
                    if any(embedded.get(key) != stack.get(key) for key in ('version', 'sources', 'sync_protocol', 'companion_protocol', 'go_toolchain')):
                        raise ValueError('embedded source manifest mismatch')
            else:
                with tarfile.open(path, 'r:gz') as archive:
                    members = []
                    for member in archive:
                        if len(members) == len(BUNDLE_MEMBERS) or not member.isfile() or not 0 <= member.size <= 64 * 1024 * 1024 or member.name not in BUNDLE_MEMBERS:
                            raise ValueError('unsafe or incomplete coordinated archive')
                        members.append(member)
                        if sum(m.size for m in members) > 128 * 1024 * 1024:
                            raise ValueError('oversized expanded archive')
                    if len(members) != len(BUNDLE_MEMBERS) or {m.name for m in members} != BUNDLE_MEMBERS:
                        raise ValueError('unsafe or incomplete coordinated archive')
                    if archive.getmember('stack.json').size > 65536:
                        raise ValueError('oversized embedded manifest')
                    embedded = json.load(archive.extractfile('stack.json'))
                    if any(embedded.get(key) != stack.get(key) for key in ('version', 'sources', 'sync_protocol', 'companion_protocol', 'go_toolchain')):
                        raise ValueError('embedded source manifest mismatch')
        (temporary / 'stack.json').write_bytes(raw_stack)
        (temporary / 'checksums.txt').write_bytes(raw_checksums)
        (temporary / 'source-cli.txt').write_text(stack['sources']['trace-cli']['commit'] + '\n')
        temporary.rename(output)
    finally:
        if temporary.exists():
            shutil.rmtree(temporary)
    return stack


if __name__ == '__main__':
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--version', required=True)
    parser.add_argument('--out', required=True)
    args = parser.parse_args()
    stack = prepare(args.version.removeprefix('v'), args.out)
    print(f'Verified and staged all {len(stack["artifacts"])} coordinated release archives.')
