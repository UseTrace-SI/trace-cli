"""Check error classification without a real login or a passing receipt."""
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest

SCRIPT = Path(__file__).with_name("live_acceptance.py").resolve()


class LoginDiagnostics(unittest.TestCase):
    def test_client_login_errors(self):
        for agent, exe in [("factory", "droid"), ("agy", "agy")]:
            with self.subTest(agent=agent), tempfile.TemporaryDirectory() as directory:
                root = Path(directory)
                trace = root / "trace"
                trace.write_text("""#!/usr/bin/env python3
from pathlib import Path
import sqlite3
import sys
repo = Path(sys.argv[2]) / '.trace'
repo.mkdir()
with sqlite3.connect(repo / 'trace.db') as db:
    db.executescript('CREATE TABLE turns(ended_at); CREATE TABLE keyframes(seq);')
""")
                trace.chmod(0o700)
                client = root / exe
                client.write_text("""#!/bin/sh
case "$1" in
    --version) echo 1.2.3 ;;
    login) echo 'Not signed in (private-counterexample)'; exit 1 ;;
    exec) echo 'Please log in (private-counterexample)' >&2; exit 1 ;;
    *) exit 42 ;;
esac
""")
                client.chmod(0o700)
                receipt = root / "receipt.json"
                env = dict(os.environ, PATH=str(root) + os.pathsep + os.environ['PATH'])
                proc = subprocess.run([sys.executable, SCRIPT, "--trace", trace, "--agent", agent,
                                       "--receipt", receipt, "--timeout", "5"], capture_output=True,
                                      cwd=root, env=env, timeout=30)
                self.assertEqual(proc.returncode, 1)
                self.assertNotIn(b"private-counterexample", proc.stdout + proc.stderr + receipt.read_bytes())
                result = json.loads(receipt.read_text())
                self.assertEqual(result["status"], "blocked")
                self.assertEqual(result["reason"], "login_required")
                self.assertEqual(len(result["checks"]), 4)
                self.assertFalse(any(result["checks"].values()))


if __name__ == "__main__":
    unittest.main()
