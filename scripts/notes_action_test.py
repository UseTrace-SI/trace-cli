"""Event selection, delayed notes, trust checks and no-op pushes in notes-carry."""
from pathlib import Path
import importlib.util
import tempfile
import unittest
from unittest.mock import Mock, patch


path = Path(__file__).resolve().parents[1] / 'actions/notes-carry/carry.py'
spec = importlib.util.spec_from_file_location('trace_notes_action', path)
action = importlib.util.module_from_spec(spec)
spec.loader.exec_module(action)

BASE, HEAD, SQUASH, OTHER = ('a' * 40, 'b' * 40, 'c' * 40, 'd' * 40)
PR = action.Pull(19, HEAD, SQUASH)


def transfer(**options):
    return action.Transfer(dict(GITHUB_REPOSITORY='test/fixture', CARRY_BEFORE=BASE,
                                CARRY_AFTER=SQUASH, **options))


class RoutingTest(unittest.TestCase):
    def test_associations_and_boundaries(self):
        row = '19\t' + HEAD + '\t' + SQUASH + '\tmain\n'
        self.assertEqual(action.associations(row * 2, 'main'), {PR})
        self.assertEqual(action.associations(row, 'other'), set())
        for bad in ('1 bad', 'bad\t' + row[3:], '0\t' + row[3:], row.replace(HEAD, 'head')):
            with self.subTest(row=bad), self.assertRaises(action.CarryError):
                action.associations(bad, '')
        for prior, want in [(set(), OTHER), ({PR}, BASE), ({action.Pull(20, BASE, HEAD)}, OTHER)]:
            with self.subTest(associated=bool(prior)):
                self.assertEqual(action.ranges(BASE, [(OTHER, prior), (SQUASH, {PR})]),
                                 [(PR, want + '..' + SQUASH)])
        with self.assertRaises(action.CarryError):
            action.ranges(BASE, [(SQUASH, {PR, action.Pull(20, OTHER, SQUASH)})])

    def test_two_pulls_and_a_direct_push(self):
        pr2 = action.Pull(20, SQUASH, HEAD)
        self.assertEqual(action.ranges(BASE, [(SQUASH, {PR}), (OTHER, set()), (HEAD, {pr2})]),
                         [(PR, BASE + '..' + SQUASH), (pr2, OTHER + '..' + HEAD)])

    def test_fallback_requires_both_target_and_exact_merge(self):
        t = transfer(CARRY_BRANCH="release/v4")
        row = '19\t' + HEAD + '\t' + SQUASH + '\trelease/v4'
        t.command = Mock(side_effect=['', '\n'.join([row, row.replace('release/v4', 'main'),
                                                     row.replace(SQUASH, BASE)])])
        self.assertEqual(t.lookup(SQUASH, fallback=True), {PR})
        self.assertIn('base=release%2Fv4', t.command.call_args.args[2])

    def test_unrelated_events_cannot_publish(self):
        for fields in (dict(CARRY_PR_ACTION='closed', CARRY_PR_MERGED='false'),
                       dict(CARRY_PR_ACTION='opened', CARRY_PR_MERGED='true')):
            t = transfer(GITHUB_EVENT_NAME='pull_request', **fields)
            t.command = Mock(side_effect=AssertionError('unexpected command'))
            self.assertEqual(t.run(), 'no-merge')
        t = transfer()
        for left, right in [(BASE, BASE), ('0' * 40, SQUASH), (BASE, '0' * 40)]:
            t.env.update(CARRY_BEFORE=left, CARRY_AFTER=right)
            self.assertEqual(t.run(), 'no-merge')
        for event in ('pull_request_target', 'workflow_dispatch'):
            with self.assertRaises(action.CarryError):
                transfer(GITHUB_EVENT_NAME=event).run()

    def test_mismatched_checkout_and_non_linear_push(self):
        t = transfer()
        t.git = Mock(return_value=OTHER)
        with self.assertRaisesRegex(action.CarryError, 'exact event'):
            t.targets()
        t.git = Mock(side_effect=[SQUASH, 'false', SQUASH + '\n' + OTHER])
        with self.assertRaisesRegex(action.CarryError, 'first-parent'):
            t.targets()

    @patch.object(action.time, 'sleep')
    def test_late_association(self, pause):
        t = transfer(CARRY_RETRIES='2')
        t.git = Mock(side_effect=[SQUASH, 'false', SQUASH + '\n' + BASE])
        t.lookup = Mock(side_effect=[set(), {PR}])
        self.assertEqual(t.targets(), [(PR, BASE + '..' + SQUASH)])
        pause.assert_called_once_with(2)

    def test_never_promote_unverified(self):
        with self.assertRaises(action.CarryError):
            transfer(CARRY_REQUIRE_SIGNED='true', CARRY_INCLUDE_UNVERIFIED='true')

    def test_command_failure_hides_untrusted_output(self):
        t = transfer()
        process = Mock(returncode=1, stderr=b'do not expose this output')
        with patch.object(action.subprocess, 'run', return_value=process), self.assertRaises(action.CarryError) as err:
            t.git('fetch')
        self.assertNotIn('do not expose', str(err.exception))


class DeliveryTest(unittest.TestCase):
    def setup_action(self, **options):
        t = transfer(**options)
        t.targets = Mock(return_value=[(PR, SQUASH)])
        t.ensure_commit = Mock()
        return t

    @patch.object(action.time, 'sleep')
    def test_repository_without_notes_or_matching_lines(self, pause):
        t = self.setup_action(CARRY_RETRIES='1')
        empty = {'status': 'no-remote-notes'}
        t.notes = Mock(side_effect=[empty, empty])
        self.assertEqual(t.run(), 'no-notes')
        self.assertEqual([c.args for c in t.notes.call_args_list], [('fetch', 'origin')] * 2)
        pause.assert_called_once_with(2)
        for outcome, want, skipped in [('exists', 'already-present', []),
                                       ('reachable', 'no-rewrite', []),
                                       ('merge-commit', 'no-rewrite', []),
                                       ('no-agent-lines', 'no-match', []),
                                       ('no-agent-lines', 'unverified', [dict(reason='unknown-key')])]:
            t = self.setup_action(CARRY_REQUIRE_SIGNED='true')
            t.notes = Mock(side_effect=[{'status': 'created'}, {'commits': [{'status': outcome}],
                                                               'skipped_notes': skipped}])
            self.assertEqual(t.run(), want)
            self.assertEqual(t.summary['pushed'], 'false')
            self.assertEqual(t.notes.call_count, 2)
            self.assertIn('--dry-run', t.notes.call_args_list[-1].args)

    def test_unlisted_or_absent_signer_fails_before_write(self):
        for signing in ['', 'fixture']:
            with self.subTest(configured=bool(signing)):
                t = self.setup_action(CARRY_REQUIRE_SIGNED='true', TRACE_NOTES_SIGNING_KEY=signing)
                t.notes = Mock(side_effect=[{'status': 'created'},
                                            {'commits': [{'commit': SQUASH, 'status': 'would-write'}]}])
                t.git = Mock(return_value='fixture different')
                t.command = Mock(return_value='{"algorithm":"fixture","public_key":"expected"}')
                with self.assertRaises(action.CarryError):
                    t.run()
                self.assertEqual(t.notes.call_count, 2)

    def test_a_missing_verification_cannot_pass(self):
        t = self.setup_action(CARRY_REQUIRE_SIGNED='true')
        t.check_key = Mock(return_value='fixture')
        t.notes = Mock(side_effect=[{'status': 'created'},
                                    {'commits': [dict(commit=SQUASH, status='would-write')]},
                                    {'commits': [dict(commit=SQUASH, status='written', key_id='fixture', lines=3)]},
                                    {'commits': [dict(commit=SQUASH, status='none')]}])
        with self.assertRaisesRegex(action.CarryError, 'did not verify'):
            t.run()
        self.assertEqual(t.summary['pushed'], 'false')

    @patch.object(action.time, 'sleep')
    def test_report_contains_counts_after_push(self, pause):
        with tempfile.TemporaryDirectory() as folder:
            out = Path(folder) / 'out'
            summary = Path(folder) / 'summary'
            t = self.setup_action(CARRY_RETRIES='1', GITHUB_OUTPUT=str(out), GITHUB_STEP_SUMMARY=str(summary))
            t.notes = Mock(side_effect=[{'status': 'no-remote-notes'}, {'status': 'created'},
                                        {'commits': [dict(commit=SQUASH, status='would-write')]},
                                        {'commits': [dict(commit=SQUASH, status='written', lines=2)]},
                                        {'pushed': True}])
            t.report(t.run())
            t.notes.assert_called_with('push', 'origin')
            self.assertIn('status=carried\n', out.read_text())
            self.assertIn('lines-carried=2\n', out.read_text())
            self.assertIn('pushed=true\n', out.read_text())
            self.assertIn('inferred', summary.read_text())
            pause.assert_called_once_with(2)


if __name__ == '__main__':
    unittest.main()
