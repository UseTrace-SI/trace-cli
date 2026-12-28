"""Exercise the asynchronous boundaries of the line history fixture."""
import json
from pathlib import Path
import tempfile
import unittest
from unittest.mock import Mock, patch

from check_line_history import FILE, ORIGINAL, REQUEST, Trial, write


def lines(commit="current"):
    return [dict(commit=commit, agent="claude-code", step=1, confidence="exact", turn_id="one"),
            dict(agent="human")]


class RecordingTests(unittest.TestCase):
    def setUp(self):
        folder = tempfile.TemporaryDirectory()
        self.addCleanup(folder.cleanup)
        self.trial = Trial(folder.name, Path(__file__))
        self.trial.turn = "one"

    @patch("check_line_history.time.sleep")
    def test_edit_waits_for_the_matching_unfinished_request(self, _sleep):
        trial = self.trial
        trial.hook = Mock()
        write(trial.path, ORIGINAL)
        pending = iter([[], [dict(agent=trial.agent, request="Another task")],
                        [dict(agent=trial.agent, request=REQUEST)]])

        def run(*args):
            if args[1] == "brief":
                self.assertEqual(trial.path.read_bytes(), ORIGINAL.encode())
                return json.dumps({"unfinished": next(pending)})
            if args[1] == "diff":
                return FILE
            if args[1] == "log":
                return json.dumps([dict(step=1, agent=trial.agent)])
            self.fail("unexpected command")

        trial.run = run
        trial.blame = Mock(return_value=lines())
        trial.record()
        self.assertEqual(list(pending), [])
        self.assertEqual(trial.hook.call_args_list[2].args[0], "PostToolUse")

    @patch("check_line_history.time.sleep")
    def test_previous_commit_cannot_satisfy_the_check(self, _sleep):
        self.trial.run = Mock(return_value="current\n")
        self.trial.blame = Mock(side_effect=[lines("previous"), lines()])
        self.trial.check_committed_lines("mixed", "exact")
        self.assertEqual(self.trial.blame.call_count, 2)

    @patch("check_line_history.wait", lambda predicate: predicate())
    def test_a_wrong_or_missing_attribution_still_fails(self):
        self.trial.run = Mock(return_value="current\n")
        for pos, change in [(0, {"confidence":"inferred"}), (0, {"turn_id":"other"}),
                            (1, {"turn_id":"one"}), (1, {"agent":"unknown"})]:
            with self.subTest(change=change):
                observed = lines()
                observed[pos].update(change)
                self.trial.blame = Mock(return_value=observed)
                with self.assertRaisesRegex(RuntimeError, "mixed"):
                    self.trial.check_committed_lines("mixed", "exact")


if __name__ == "__main__":
    unittest.main()
