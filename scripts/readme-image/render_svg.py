#!/usr/bin/env python3
"""Draw a terminal transcript as a static SVG: python3 render_svg.py IN OUT."""
import re
import sys
from xml.sax.saxutils import escape as xml_escape


def escape(text):
    """Escape for XML, with no-break spaces so renderers keep the alignment."""
    return xml_escape(text).replace(" ", "\u00a0")

# Colour SGR codes, and the background-colour (OSC 11) and cursor-position
# (CSI 6n) queries a program sends to a terminal.
CONTROL = re.compile(r"\x1b\[[0-9;?]*[A-Za-z]|\x1b\][^\x07\x1b]*(\x07|\x1b\\)")

lines = [CONTROL.sub("", line) for line in open(sys.argv[1], encoding="utf-8").read().rstrip("\n").split("\n")]
font, step, char, pad, bar = 14, 20, 8.7, 18, 30
width = int(max(len(line) for line in lines) * char + 2 * pad)
height = len(lines) * step + 2 * pad + bar
out = [
    f'<svg xmlns="http://www.w3.org/2000/svg" width="{width}" height="{height}" viewBox="0 0 {width} {height}" role="img" aria-label="A terminal running trace blame and trace why">',
    f'<rect width="{width}" height="{height}" rx="8" fill="#1e1e2e"/>',
    '<circle cx="18" cy="15" r="5.5" fill="#f38ba8"/><circle cx="36" cy="15" r="5.5" fill="#f9e2af"/><circle cx="54" cy="15" r="5.5" fill="#a6e3a1"/>',
    f'<g font-family="ui-monospace, SFMono-Regular, Menlo, Consolas, monospace" font-size="{font}" xml:space="preserve" style="white-space:pre">',
]
for i, line in enumerate(lines):
    y = bar + pad + i * step + font
    if line.startswith("$ "):
        out.append(f'<text x="{pad}" y="{y}"><tspan fill="#a6e3a1">$</tspan><tspan fill="#ffffff" font-weight="bold">{escape(line[1:])}</tspan></text>')
    elif "claude-code" in line:
        out.append(f'<text x="{pad}" y="{y}" fill="#89b4fa">{escape(line)}</text>')
    else:
        out.append(f'<text x="{pad}" y="{y}" fill="#cdd6f4">{escape(line)}</text>')
out.append("</g></svg>")
open(sys.argv[2], "w", encoding="utf-8").write("\n".join(out) + "\n")
