#!/usr/bin/env python3
"""Exercise line history, handoff, preview and signed review on synthetic data.

Defaults to simulated Claude Code hooks. With --live-agent, use a signed-in CLI
on one synthetic file. No repository data, prompts or responses in the receipt.
"""
import argparse
import hashlib
import json
import os
from pathlib import Path
import platform
import subprocess
import tempfile
import time

FILE = 'delivery.py'
ORIGINAL = 'RETRIES = 2\nTIMEOUT = 15\n\n\ndef limits():\n    return RETRIES, TIMEOUT\n'
AGENT = ORIGINAL.replace('RETRIES = 2', 'RETRIES = 8')
MIXED = AGENT.replace('TIMEOUT = 15', 'TIMEOUT = 45')
FORMATTED = MIXED.replace('RETRIES = 8', 'RETRIES  = 8')
REQUEST = ('Raise the retry limit from 2 to 8 in delivery.py. Edit only delivery.py. Change the first line '
           'from "RETRIES = 2" to "RETRIES = 8". Leave every other byte unchanged. '
           'Use only your built-in file edit tool. Do not run commands, commit, use the network, '
           'read credentials or touch any other file. Reply done.')


def wait(check, seconds=25):
    until = time.monotonic() + seconds
    while time.monotonic() < until:
        if check():
            return True
        time.sleep(.15)
    return False


def require(test, message):
    if not test:
        raise RuntimeError(message)


def write(path, text):
    path.write_bytes(text.encode('utf-8'))


class Trial:
    def __init__(self, directory, trace, live=None):
        self.base = Path(directory).resolve()
        self.author = self.base / 'parcel checkout'
        self.reader = self.base / 'review'
        self.trace = Path(trace).resolve()
        self.live = live
        self.agent = live or 'claude-code'
        self.report = {
            'agent': self.agent, 'events': 'live' if live else 'simulated',
            'platform': platform.system(), 'machine': platform.machine(),
            'trace_sha256': hashlib.sha256(self.trace.read_bytes()).hexdigest(),
            'checks': [], 'started_at': int(time.time() * 1000),
        }
        self.author.mkdir()
        self.path = self.author / FILE

    def env(self, reader=False):
        home = self.base / ('reader-home' if reader else 'writer-home')
        home.mkdir(exist_ok=True)
        # Live adapters need the agent's normal sign-in and session location.
        # Trace always gets a disposable identity, even for a live run.
        env = dict(os.environ) if self.live and not reader else {
            key: os.environ[key] for key in ('SystemRoot', 'SYSTEMROOT', 'COMSPEC', 'PATHEXT', 'TMP', 'TEMP',
                                             'TMPDIR', 'WINDIR', 'LANG') if key in os.environ}
        if not (self.live and not reader):
            env.update(HOME=str(home), USERPROFILE=str(home), APPDATA=str(home / 'AppData'),
                       LOCALAPPDATA=str(home / 'LocalAppData'))
        for name in list(env):
            if name.startswith(('GIT_', 'TRACE_', 'VAULTLY_')):
                env.pop(name)
        env.update(PATH=str(self.trace.parent) + os.pathsep + os.environ['PATH'],
                   TRACE_HOME=str(home / 'trace'), TRACE_NO_UPDATE_CHECK='1', TRACE_COMPANIONS='0',
                   TRACE_OFFLINE='1', GIT_CONFIG_NOSYSTEM='1', GIT_CONFIG_GLOBAL=os.devnull,
                   GIT_ALLOW_PROTOCOL='file', GIT_TERMINAL_PROMPT='0',
                   GIT_AUTHOR_NAME='Trace Fixture', GIT_COMMITTER_NAME='Trace Fixture',
                   GIT_AUTHOR_EMAIL='fixture@example.invalid', GIT_COMMITTER_EMAIL='fixture@example.invalid')
        return env

    def run(self, *args, cwd=None, data=None, reader=False):
        run = subprocess.run(args, cwd=cwd or self.author, env=self.env(reader),
                             input=data, capture_output=True, text=True, timeout=60)
        if run.returncode:
            raise RuntimeError(f'{Path(args[0]).name} {args[1]} exited {run.returncode}')
        return run.stdout

    def check(self, label, ok):
        require(ok, label)
        self.report['checks'].append(label)

    def hook(self, event, **fields):
        payload = dict(session_id='line-history-acceptance', hook_event_name=event,
                       cwd=str(self.author), **fields)
        self.run(self.trace, 'hook', self.agent, event, data=json.dumps(payload) + '\n')

    def record(self):
        if not self.live:
            self.hook('SessionStart')
            self.hook('UserPromptSubmit', prompt=REQUEST)
            # Hooks may return as soon as their events are spooled. Simulate
            # a tool call inside the turn, not while the prompt is in transit.
            self.check('pending handoff shows the active turn', wait(lambda: any(
                row.get('agent') == self.agent and row.get('request', '').startswith(REQUEST[:25])
                for row in json.loads(self.run(self.trace, 'brief', '--json'))['unfinished'])))
            write(self.path, AGENT)
            self.hook('PostToolUse', tool_name='Write', tool_input={'file_path': str(self.path)})
            self.hook('Stop', last_assistant_message='Done')
            self.hook('SessionEnd')
        else:
            if self.agent == 'claude-code':
                cmd = ['claude', '-p', '--permission-mode', 'acceptEdits', '--max-budget-usd', '1',
                       '--settings', str(self.author / '.claude/settings.local.json'), '--output-format', 'json', REQUEST]
            else:
                self.check('Codex reader started', wait(lambda: (self.author / '.trace/codex-offsets.json').is_file(), 40))
                cmd = ['codex', 'exec', '--json', '--sandbox', 'workspace-write', REQUEST]
            self.report['agent_version'] = self.run(cmd[0], '--version').strip().splitlines()[0][:100]
            result = subprocess.run(cmd, env=self.env(), cwd=self.author, stdin=subprocess.DEVNULL,
                                    capture_output=True, timeout=180)
            if result.returncode:
                # Record a coarse reason only. A provider can echo private text in errors.
                output = (result.stdout + result.stderr).lower()
                for kind, pattern in [('login unavailable', b'not logged in'), ('quota', b'usage limit'),
                                      ('login required', b'authentication'), ('service connection', b'connection failed'),
                                      ('workspace permission', b'permission denied')]:
                    if pattern in output:
                        self.report['provider_status'] = kind
                        break
            self.check('provider finished', result.returncode == 0)
        self.check('only requested source bytes changed', self.path.read_bytes() == AGENT.encode()
                   and self.run('git', 'diff', '--name-only', 'HEAD').splitlines() == [FILE])
        self.check('agent turn recorded', wait(lambda: any(
            e.get('step') == 1 and e.get('agent') == self.agent
            for e in json.loads(self.run(self.trace, 'log', '--json')))))
        first = self.blame(self.author)[0]
        self.check('agent line matches before the outside edit',
                   first.get('agent') == self.agent and first.get('step') == 1
                   and first.get('confidence') == 'exact' and bool(first.get('turn_id')))
        self.turn = first['turn_id']

    def check_committed_lines(self, label, confidence):
        # Git returns before the recorder has necessarily processed its
        # post-commit event. Wait for both lines from this specific checkout.
        head = self.run('git', 'rev-parse', 'HEAD').strip()

        def matches():
            first, second, *_ = self.blame(self.author)
            return (first.get('commit') == head and first.get('agent') == self.agent
                    and first.get('step') == 1 and first.get('turn_id') == self.turn
                    and first.get('confidence') == confidence and second.get('agent') == 'human'
                    and not second.get('step') and not second.get('turn_id'))

        self.check(label, wait(matches))

    def prepare(self, evidence=None, *, format_line=True):
        self.run('git', 'init', '-qb', 'main')
        self.run('git', 'config', 'core.autocrlf', 'false')
        write(self.path, ORIGINAL)
        write(self.author / '.gitignore', '.mcp.json\n.claude/\n.codex/\n')
        write(self.author / '.trace-keys', self.run(self.trace, 'keys', 'export'))
        self.run('git', 'add', FILE, '.gitignore', '.trace-keys')
        self.run('git', 'commit', '-qm', 'Create isolated line history fixture')
        self.run('git', 'switch', '-qc', 'delivery')
        self.run(self.trace, 'init', '--agent', self.agent)
        try:
            self.record()
            write(self.path, MIXED)
            self.check('adjacent outside edit recorded', wait(lambda: self.blame(self.author)[1].get('agent') == 'human'))
            self.run('git', 'add', FILE)
            self.run('git', 'commit', '-qm', 'Change retries and timeout in adjacent lines')
            self.check_committed_lines('agent and outside edit distinguished', 'exact')
            brief = json.loads(self.run(self.trace, 'brief', '--step', '1', '--json'))
            self.check('handoff identifies file', FILE in json.dumps(brief))
            before = self.path.read_bytes()
            staged = self.run('git', 'ls-files', '--stage')
            preview = json.loads(self.run(self.trace, '--json', 'revert', '1', '--file=' + FILE, '--preview'))
            self.check('preview preserves later work', preview['status'] == 'clean'
                       and '-RETRIES = 8' in preview['patch'] and '+RETRIES = 2' in preview['patch']
                       and '-TIMEOUT' not in preview['patch'])
            self.check('preview leaves file and index unchanged', before == self.path.read_bytes()
                       and self.run('git', 'ls-files', '--stage') == staged)
            if evidence:
                self.run(self.trace, 'evidence', 'request-changes', '--reason', 'Check the retry limit')
                text = self.run(self.trace, 'evidence', 'export', '--rev', 'main..HEAD')
                self.check('signed example omits request', '"decision"' in text and REQUEST[:25] not in text)
                with Path(evidence).open('xb') as out:
                    out.write(text.encode('utf-8'))
            if format_line:
                write(self.path, FORMATTED)
                self.run('git', 'add', FILE)
                self.run('git', 'commit', '-qm', 'Format the edited line')
                self.check_committed_lines('formatting retains the turn', 'normalized')
            self.run(self.trace, 'notes', 'write', '--rev', 'main..delivery')
            for rev in (['HEAD', 'HEAD^'] if format_line else ['HEAD']):
                note = self.run(self.trace, 'notes', 'show', rev)
                self.check('note omits request at ' + rev, bool(note) and REQUEST[:25] not in note)
        finally:
            self.run(self.trace, 'daemon', 'stop')
            require(wait(lambda: not (self.author / '.trace/daemon.pid').exists(), 25), 'recorder did not stop')

    def blame(self, folder):
        return json.loads(self.run(self.trace, 'blame', FILE, '--json', cwd=folder,
                                   reader=folder == self.reader))['lines']

    def local_squash(self):
        merge = self.base / 'merge'
        self.run('git', 'clone', '-q', '--no-local', '-b', 'main', str(self.author), str(merge))
        self.run('git', 'merge', '--squash', 'origin/delivery', cwd=merge)
        self.run('git', 'commit', '-qm', 'Simulate a squash without the recorder', cwd=merge)
        self.run('git', 'clone', '-q', '--no-local', str(merge), str(self.reader))
        self.review_merge(merge, 'origin/delivery')

    def review_merge(self, merge, branch):
        def fetch_notes(folder, source):
            self.run('git', 'fetch', '-q', str(source), 'refs/notes/trace:refs/notes/trace', cwd=folder)
        fetch_notes(merge, self.author)
        fetch_notes(self.reader, merge)
        prior = self.blame(self.reader)
        self.check('branch notes alone leave new lines unknown', all(row['agent'] == 'unknown' for row in prior))
        carry = (self.trace, 'notes', 'carry', '--from', branch, '--to', 'HEAD', '--json')
        tip = self.run('git', 'rev-parse', 'refs/notes/trace', cwd=merge)
        plan = json.loads(self.run(*carry, '--dry-run', cwd=merge))['commits'][0]
        self.check('carry preview leaves note refs alone', plan['status'] == 'would-write' and plan['lines'] == 2
                   and tip == self.run('git', 'rev-parse', 'refs/notes/trace', cwd=merge))
        written = json.loads(self.run(*carry, cwd=merge))['commits'][0]
        self.check('carried both claims', written['status'] == 'written' and written['sources'] == plan['sources'])
        fetch_notes(self.reader, merge)
        self.run(self.trace, 'notes', 'verify', '--rev', 'HEAD', '--strict', cwd=self.reader, reader=True)
        first, second, *other = self.blame(self.reader)
        self.check('signed claims identify separate contributors', all(
            row.get('imported', {}).get('signature') == 'valid' and row['imported']['contributor'] == who
            for who, row in [('ai', first), ('human', second)]))
        self.check('one turn, no personal prompts', first.get('turn_id') == self.turn and not second.get('turn_id')
                   and all(not row.get('prompt') and not row.get('step') for row in [first, second, *other]))
        self.check('untouched lines remain unknown', len(other) == 4 and all(not row.get('imported') for row in other))
        self.check('reader has no local recorder', not (self.reader / '.trace/trace.db').exists())

    def finish(self, status, receipt=None):
        self.report.update(status=status, finished_at=int(time.time() * 1000))
        body = json.dumps(self.report, indent=2) + '\n'
        if receipt:
            with Path(receipt).open('x', encoding='utf-8') as out:
                out.write(body)
        print(body, end='')


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--trace', required=True, type=Path)
    parser.add_argument('--live-agent', choices=['claude-code', 'codex'],
                        help='Use one real signed-in agent on synthetic code. Provider charges may apply.')
    parser.add_argument('--receipt', type=Path)
    parser.add_argument('--evidence-out', type=Path)
    parser.add_argument('--dashboard', choices=['working', 'review'],
                        help='Keep the simulated example open on loopback until Ctrl+C.')
    args = parser.parse_args()
    if args.dashboard and args.live_agent:
        parser.error('Use simulated hooks for the interactive example.')
    for dest in (args.receipt, args.evidence_out):
        if dest and (dest.exists() or dest.is_symlink()):
            parser.error('Choose a new output path.')
    if args.receipt and args.evidence_out and args.receipt.resolve() == args.evidence_out.resolve():
        parser.error('Choose distinct output paths.')
    with tempfile.TemporaryDirectory(prefix='trace-line-') as folder:
        trial = Trial(folder, args.trace, args.live_agent)
        try:
            trial.prepare(args.evidence_out, format_line=args.dashboard != 'working')
            trial.local_squash()
        except (OSError, RuntimeError, subprocess.SubprocessError, KeyError, ValueError, IndexError) as err:
            trial.report['failure'] = str(err) if isinstance(err, RuntimeError) else type(err).__name__
            trial.finish('failed', args.receipt)
            return 1
        trial.finish('passed', args.receipt)
        if args.dashboard:
            reader = args.dashboard == 'review'
            command = [trial.trace, 'dashboard', '--port', '0', '--line', FILE + ':1']
            if reader:
                command.append('--review')
            print('Open the private URL below. Press Ctrl+C to close the example.', flush=True)
            with subprocess.Popen(command, cwd=trial.reader if reader else trial.author,
                                  env=trial.env(reader)) as process:
                try:
                    return process.wait()
                except KeyboardInterrupt:
                    if process.poll() is None:
                        process.terminate()
                    try:
                        process.wait(timeout=10)
                    except subprocess.TimeoutExpired:
                        process.kill()
    return 0


if __name__ == '__main__':
    raise SystemExit(main())
