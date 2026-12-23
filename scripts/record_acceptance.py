#!/usr/bin/env python3
"""Add live acceptance receipts to internal/capability/acceptance.json.

The capability manifest calls an integration verified only when this file has
a passing record for it, and only live_acceptance.py receipts become records.
A receipt itself stays private: a record keeps the agent, its version, the
system, the result, the Trace commit and the receipt's SHA-256.

    python3 scripts/record_acceptance.py RECEIPT.json...
    python3 scripts/record_acceptance.py --os linux OLD_RECEIPT.json

--os is needed only for receipts from before the runner recorded the system.
"""
import argparse
import datetime
import hashlib
import json
import pathlib
import re

FILE = pathlib.Path(__file__).resolve().parent.parent / 'internal' / 'capability' / 'acceptance.json'
SYSTEMS = ('linux', 'macos', 'windows')
STATUSES = ('passed', 'failed', 'blocked')
# What the runner checks. A receipt without all of these cannot pass.
REQUIRED = ('agent_exited_successfully', 'expected_file_bytes', 'completed_turn_recorded', 'keyframe_recorded')


def clean_version(text):
    """'2.1.355 (Claude Code)' and 'codex-cli 0.178.0' become the number."""
    match = re.search(r'\d+(?:\.\d+)+(?:[-+][0-9A-Za-z.-]+)?', text or '')
    if not match:
        raise ValueError(f'no version number in {text!r}')
    return match.group(0)


def record(raw, system=None):
    receipt = json.loads(raw)
    status = receipt.get('status')
    if status not in STATUSES:
        raise ValueError(f'status {status!r} is not a result')
    found = receipt.get('os') or system
    if receipt.get('os') and system and receipt['os'] != system:
        raise ValueError(f"receipt says {receipt['os']}, not {system}")
    if found not in SYSTEMS:
        raise ValueError('the receipt does not name its system; pass --os')
    checks = receipt.get('checks') or {}
    failed = sorted(name for name, ok in checks.items() if ok is not True)
    missing = [name for name in REQUIRED if name not in checks]
    if status == 'passed' and (failed or missing):
        raise ValueError(f'a passed receipt has open checks: {failed + missing}')
    finished = int(receipt['finished_at'])
    digest = receipt.get('trace_binary_sha256', '')
    if not re.fullmatch(r'[0-9a-f]{64}', digest):
        raise ValueError('the receipt names no Trace binary')
    result = {
        'agent': receipt['agent'],
        'agent_version': clean_version(receipt.get('agent_version')),
        'os': found,
        'status': status,
        'capture': receipt.get('capture_mode', ''),
        'finished_at': datetime.datetime.fromtimestamp(finished / 1000, datetime.timezone.utc).strftime('%Y-%m-%dT%H:%M:%SZ'),
        'trace_version': receipt.get('stack_version', ''),
        'trace_commit': (receipt.get('sources') or {}).get('trace-cli', ''),
        'trace_binary_sha256': digest,
        'receipt_sha256': hashlib.sha256(raw).hexdigest(),
    }
    if status != 'passed':
        result['failed_checks'] = failed + missing
    return result


def merge(records, new):
    seen = {item['receipt_sha256'] for item in records}
    merged = records + [item for item in new if item['receipt_sha256'] not in seen]
    return sorted(merged, key=lambda item: (item['agent'], item['os'], item['finished_at'], item['receipt_sha256']))


def main():
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument('--os', choices=SYSTEMS, dest='system')
    parser.add_argument('receipts', nargs='+', type=pathlib.Path)
    args = parser.parse_args()
    new = []
    for path in args.receipts:
        try:
            new.append(record(path.read_bytes(), args.system))
        except (ValueError, KeyError) as error:
            parser.error(f'{path}: {error}')
    data = json.loads(FILE.read_text()) if FILE.exists() else {'format': 1, 'records': []}
    before = len(data['records'])
    data['records'] = merge(data['records'], new)
    FILE.write_text(json.dumps(data, indent=2) + '\n')
    print(f"{len(data['records']) - before} added, {len(data['records'])} records in {FILE.name}")


if __name__ == '__main__':
    main()
