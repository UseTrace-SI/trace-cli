#!/usr/bin/env python3
"""python3 scripts/record_acceptance_test.py"""
import json
import unittest

from record_acceptance import REQUIRED, merge, record


def receipt(**changes):
    value = {
        'agent': 'codex', 'agent_version': 'codex-cli 0.178.0', 'capture_mode': 'rollout', 'status': 'passed',
        'os': 'linux', 'finished_at': 1766300000000, 'trace_binary_sha256': 'a' * 64, 'stack_version': '0.0.3',
        'sources': {'trace-cli': 'b' * 40}, 'checks': {name: True for name in REQUIRED},
    }
    value.update(changes)
    return json.dumps(value).encode()


class RecordTests(unittest.TestCase):
    def test_passed(self):
        got = record(receipt())
        self.assertEqual(('codex', '0.178.0', 'linux', 'passed'), (got['agent'], got['agent_version'], got['os'], got['status']))
        self.assertEqual(('0.0.3', 'b' * 40), (got['trace_version'], got['trace_commit']))
        self.assertNotIn('failed_checks', got)

    def test_pass_needs_every_check(self):
        for checks in ({}, {name: True for name in REQUIRED[1:]}, {**{name: True for name in REQUIRED}, 'keyframe_recorded': False}):
            with self.assertRaises(ValueError):
                record(receipt(checks=checks))

    def test_failure_is_kept_with_its_reasons(self):
        got = record(receipt(status='failed', checks={**{name: True for name in REQUIRED}, 'keyframe_recorded': False}))
        self.assertEqual(('failed', ['keyframe_recorded']), (got['status'], got['failed_checks']))

    def test_refused(self):
        for changes in ({'status': 'unverified'}, {'os': 'plan9'}, {'os': None}, {'agent_version': 'unknown'}, {'trace_binary_sha256': ''}):
            with self.assertRaises(ValueError, msg=changes):
                record(receipt(**changes))
        with self.assertRaises(ValueError):
            record(receipt(), 'macos')

    def test_a_receipt_counts_once(self):
        one, two = record(receipt()), record(receipt(finished_at=1766400000000))
        self.assertEqual([one, two], merge([one], [two, one]))


if __name__ == '__main__':
    unittest.main()
