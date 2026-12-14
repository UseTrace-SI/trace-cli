#!/usr/bin/env python3
"""Record a short Trace session for the README image.

An agent turn is replayed through the real `trace hook claude-code` path (the
same way scripts/attribution_bench.py does); a person then edits the file and
the commit is amended. The commands shown are then run for real and their
output is written to transcript.txt, which render_svg.py draws:

  python3 scripts/readme-image/demo.py bin/trace scripts /tmp/demo/transcript.txt
  python3 scripts/readme-image/render_svg.py /tmp/demo/transcript.txt docs/images/trace-demo.svg

The demo repository is made next to the transcript.
"""
import os
import shlex
import subprocess
import sys
import tempfile

sys.path.insert(0, sys.argv[2])
from attribution_bench import Repo  # noqa: E402

trace = sys.argv[1]
out_path = sys.argv[3]
base = tempfile.mkdtemp(prefix="trace-demo-", dir=os.path.dirname(os.path.abspath(out_path)))
r = Repo(trace, base, "shop")
r.write("cart.py", ["# Shopping cart"])
r.git("add", ".")
r.git("commit", "-q", "-m", "start")
r.init()
r.agent_turn("cart.py", ["# Shopping cart", "def total(items):", "    return sum(i.price * i.qty for i in items)"],
             "Add a total() helper to the cart that respects quantities")
r.git("commit", "-q", "-am", "Add total")
r.human_edit("cart.py", r.read("cart.py") + ["", "TAX_RATE = 0.2  # set by finance"])
r.git("commit", "-q", "--amend", "-am", "Add total and tax rate")

shown = [
    ["git", "log", "--oneline"],
    ["trace", "blame", "cart.py"],
    ["trace", "why", "cart.py:3"],
]
lines = []
env = r.env()
env["NO_COLOR"] = "1"
env["COLUMNS"] = "100"
env["TRACE_NO_UPDATE_CHECK"] = "1"
env["GIT_PAGER"] = "cat"
env["PAGER"] = "cat"
for cmd in shown:
    lines.append("$ " + " ".join(cmd))
    argv = [trace] + cmd[1:] if cmd[0] == "trace" else cmd
    # Run in a pseudo-terminal, as a person would see it.
    res = subprocess.run(["script", "-qec", shlex.join(argv), "/dev/null"], cwd=r.dir, env=env,
                         capture_output=True, text=True, check=True)
    lines.extend(line.rstrip("\r") for line in res.stdout.replace("\r\n", "\n").rstrip("\n").split("\n"))
    lines.append("")
r.stop()
with open(out_path, "w") as f:
    f.write("\n".join(lines).rstrip() + "\n")
print(base)
