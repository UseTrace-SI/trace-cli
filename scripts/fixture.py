#!/usr/bin/env python3
"""Create a new disposable Git checkout with simulated turns for local tests.

No model runs and no network connection is needed. Supply a nonexistent
directory. It holds a repository, a second notes-only clone and a private
test identity. Never publish the identity or the checkout.
"""
import argparse
import json
import os
from pathlib import Path
import subprocess
import time


def wait(check):
    start = time.monotonic()
    while time.monotonic() - start < 40:
        if check():
            return
        time.sleep(0.2)
    raise RuntimeError("The local recorder did not finish in time")


ORIGINAL = '''import { send } from './transport'
import type { Parcel, Receipt } from './types'

const MAX_ATTEMPTS = 2
const BASE_DELAY_MS = 250

export function retryDelay(attempt: number): number {
  return BASE_DELAY_MS
}

export async function deliver(parcel: Parcel): Promise<Receipt> {
  for (let attempt = 0; attempt < MAX_ATTEMPTS; attempt++) {
    const result = await send(parcel)

    if (result.ok) {
      return result.receipt
    }

    if (!result.retryable) break
    await wait(retryDelay(attempt))
  }

  throw new Error('Delivery failed')
}

function wait(delay: number) {
  return new Promise(resolve => setTimeout(resolve, delay))
}
'''
TEST = '''import { test, expect } from 'vitest'
import { retryDelay } from '../src/delivery'

test('first retry uses the initial delay', () => {
  expect(retryDelay(0)).toBe(250)
})
'''
TYPES = '''export type Parcel = {
  id: string
  destination: string
}

export type Receipt = {
  trackingId: string
}
'''
TRANSPORT = '''import type { Parcel } from './types'

export async function send(parcel: Parcel) {
  const response = await fetch('/api/parcels', {
    method: 'POST',
    body: JSON.stringify(parcel)
  })

  return {
    ok: response.ok,
    retryable: response.status >= 500,
    receipt: response.ok ? await response.json() : undefined
  }
}
'''


def search_cases():
    """Three explicit matches spanning three attribution pages."""
    rows = ["", "export const carrierSchedule = ["]
    for seq in range(1, 221):
        code = "holdoff" if seq in (6, 106, 206) else "ready"
        rows.append(f"  {{ sequence: {seq}, state: '{code}' }},")
    rows.extend(["] as const", ""])
    return "\n".join(rows)


def create(where, tools, extended=False):
    where = where.resolve()
    where.mkdir(mode=0o700)
    home = where / 'test-home'
    home.mkdir(mode=0o700)
    repo = where / 'parcel-service'
    repo.mkdir()
    (repo / 'src').mkdir()
    (repo / 'test').mkdir()
    env = {k: os.environ[k] for k in ('PATH', 'LANG', 'TMPDIR', 'TEMP', 'TMP', 'WINDIR',
                                      'SystemRoot', 'COMSPEC', 'PATHEXT') if k in os.environ}
    env.update(HOME=str(home), USERPROFILE=str(home), APPDATA=str(home / 'AppData'),
               LOCALAPPDATA=str(home / 'LocalAppData'), TRACE_HOME=str(home / 'trace'),
               TRACE_NO_UPDATE_CHECK='1', TRACE_OFFLINE='1', TRACE_COMPANIONS='0',
               GIT_CONFIG_NOSYSTEM='1', GIT_CONFIG_GLOBAL=os.devnull,
               GIT_TERMINAL_PROMPT='0', GIT_ALLOW_PROTOCOL='file',
               GIT_AUTHOR_NAME='Trace Fixture', GIT_COMMITTER_NAME='Trace Fixture',
               GIT_AUTHOR_EMAIL='test@example.invalid', GIT_COMMITTER_EMAIL='test@example.invalid')
    env['PATH'] = str(tools) + os.pathsep + env['PATH']

    def run(*args, data='', cwd=repo):
        cmd = list(args)
        if args[0] != 'git':
            cmd[0] = str(tools / (args[0]+('.exe' if os.name == 'nt' else '')))
        p = subprocess.run(cmd, cwd=cwd, env=env, text=True, input=data, capture_output=True, timeout=60)
        if p.returncode:
            raise RuntimeError(f"{args[0]} {args[1]} failed with status {p.returncode}")
        return p.stdout

    def write(name, text):
        (repo / name).write_bytes(text.encode())

    def hook(event, **fields):
        payload = dict(session_id='desktop-fixture', hook_event_name=event, cwd=str(repo), **fields)
        run('trace', 'hook', 'claude-code', event, data=json.dumps(payload)+'\n')

    def turn(step, prompt, reply, changes):
        hook('UserPromptSubmit', prompt=prompt)
        wait(lambda: any(row.get('request', '').startswith(prompt[:20])
                         for row in json.loads(run('trace', 'brief', '--json'))['unfinished']))
        for path, text in changes.items():
            write(path, text)
            hook('PostToolUse', tool_name='Write', tool_input={'file_path': str(repo/path)})
        hook('Stop', last_assistant_message=reply)
        wait(lambda: any(row.get('step') == step and row.get('agent') == 'claude-code'
                         for row in json.loads(run('trace', 'log', '--json'))))

    run('git', 'init', '-qb', 'main')
    write('.gitignore', '.mcp.json\n.claude/\n.trace/\n.trace-brain/\n.trace-graph/\n')
    write('.trace-keys', run('trace', 'keys', 'export'))
    write('src/delivery.ts', ORIGINAL)
    write('src/transport.ts', TRANSPORT)
    write('src/types.ts', TYPES)
    write('test/delivery.test.ts', TEST.replace("from 'vitest'", "from '@jest/globals'"))
    run('git', 'add', '.gitignore', '.trace-keys', 'src', 'test')
    run('git', 'commit', '-qm', 'Start a local parcel service')
    run('git', 'switch', '-qc', 'feat/retry-policy')
    run('trace', 'init', '--agent', 'claude-code')
    run('trace-brain', '--db', '.trace/brain/memory.db', 'remember', 'We use Jest for tests.')
    try:
        hook('SessionStart')
        turn(1, 'Retry rate-limited deliveries and record the optional tracking carrier.',
             'HTTP 429 is now retryable. Receipts can include the carrier.', {
                 'src/transport.ts': TRANSPORT.replace('response.status >= 500',
                                                      'response.status === 429 || response.status >= 500'),
                 'src/types.ts': TYPES.replace('  trackingId:', '  carrier?: string\n  trackingId:')})
        turn(2, 'Switch the delivery tests to Vitest and cover the third retry.',
             'We use Vitest for tests. Added a test for the third delay.', {
                 'test/delivery.test.ts': TEST + "\ntest('third retry waits one second', () => {\n  expect(retryDelay(2)).toBe(1000)\n})\n"
                 + (search_cases() if extended else "")})
        updated = ORIGINAL.replace('  return BASE_DELAY_MS\n',
                                   '  const delay = BASE_DELAY_MS * 2 ** attempt\n  return Math.min(delay, 8_000)\n')
        turn(3, 'Use exponential backoff for failed deliveries and cap each delay at 8 seconds.',
             'The first delay stays at 250 ms. Each subsequent delay doubles up to 8 seconds.',
             {'src/delivery.ts': updated})
        hook('SessionEnd')
        # A separate human edit should survive a preview of the previous turn.
        write('src/delivery.ts', updated.replace('MAX_ATTEMPTS = 2', 'MAX_ATTEMPTS = 6'))
        def mixed():
            lines = json.loads(run('trace', 'blame', 'src/delivery.ts', '--json'))['lines']
            return lines[3].get('agent') == 'human' and lines[7].get('step') == 3
        wait(mixed)
        run('git', 'add', 'src', 'test')
        run('git', 'commit', '-qm', 'Add capped retries for rate-limited parcel requests')
        wait(lambda: bool(json.loads(run('trace', 'blame', 'src/delivery.ts', '--json'))['lines'][7].get('commit')))
        # The line used in the decision example really changes in this
        # commit. Its attribution and import history must agree with Git.
        test_file = 'test/delivery.test.ts'
        expected = run('git', 'rev-parse', 'HEAD').strip()
        if (run('git', 'show', 'HEAD:'+test_file).splitlines()[0] != TEST.splitlines()[0]
                or "from '@jest/globals'" not in run('git', 'show', 'HEAD^:'+test_file).splitlines()[0]):
            raise RuntimeError('Test import change missing from Git')
        def recorded_test_line():
            row = json.loads(run('trace', 'blame', test_file, '--json'))['lines'][0]
            return row.get('step') == 2 and row.get('confidence') == 'exact' and row.get('commit') == expected
        wait(recorded_test_line)
        run('trace', 'notes', 'write', '--rev', 'main..HEAD')
    finally:
        run('trace', 'daemon', 'stop')
        wait(lambda: not (repo/'.trace/daemon.pid').exists())
    run('trace-brain', '--db', '.trace/brain/memory.db', 'remember', '--scope', 'src/delivery.ts',
        'The retry delay doubles from 250 ms. Cap backoff at 8 seconds so requests fit inside the carrier timeout.')
    run('trace-brain', '--db', '.trace/brain/memory.db', 'remember', '--scope', 'src/transport.ts',
        'Retry HTTP 429 and temporary server errors. Permanent client errors must fail immediately.')
    # Import the actual recorded switch. The other pairs are standalone
    # notes, including a proposal and an exception with no code link.
    run('trace-brain', '--db', '.trace/brain/memory.db', 'refresh',
        '--trace-db', str(repo/'.trace/trace.db'))
    for decision in (
        'We use Redis for caching.',
        'We use Valkey for caching.',
        'Our code formatter is Black.',
        'Please use Ruff instead of Black for code formatting.',
        'We use PostgreSQL for storage.',
        'We use SQLite for storage. Only for local tests with a disposable database.',
    ):
        run('trace-brain', '--db', '.trace/brain/memory.db', 'remember', decision)
    run('trace-graph', 'analyze')
    clone = where / 'notes-only'
    run('git', 'clone', '--no-local', '-q', str(repo), str(clone))
    run('git', 'fetch', '-q', 'origin', 'refs/notes/trace:refs/notes/trace', cwd=clone)
    print('Created simulated local history and a separate notes-only checkout.')


if __name__ == '__main__':
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('directory', type=Path)
    parser.add_argument('--tools', type=Path, required=True)
    parser.add_argument('--extended', action='store_true', help='include a three-page search fixture')
    opts = parser.parse_args()
    create(opts.directory, opts.tools.resolve(), extended=opts.extended)
