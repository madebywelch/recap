#!/usr/bin/env bash
set -euo pipefail

cd "$(dirname "$0")/.."
demo=testdata/trace-demo.jsonl
long=testdata/trace-long.jsonl
images="$PWD/docs/images"
work=$(mktemp -d)
session="$(agent-browser session id --scope worktree --prefix recap-images)-$$"
browser() { agent-browser --session "$session" "$@"; }
cleanup() {
  browser close >/dev/null 2>&1 || true
  rm -rf "$work"
}
trap cleanup EXIT

go build -o "$work/recap" .
trace=("$work/recap" trace "$demo" --tz America/New_York --clock 12)
"${trace[@]}" --out "$work/trace.html"
"$work/recap" trace "$long" --tz America/New_York --clock 12 --out "$work/trace-long.html"

browser open about:blank
browser set media light
browser set viewport 1440 900 2
browser open "file://$work/trace.html#range=107000-245000"
browser wait --fn '!document.querySelector("#range-meta").hidden'
browser screenshot "$work/trace.png"

browser set media dark
browser open "file://$work/trace.html"
browser eval --stdin <<'JS'
{
  const data = JSON.parse(document.querySelector("#trace-data").textContent).events;
  const rows = document.querySelectorAll("#events .event");
  const test = data.findIndex(e => e.call?.error && e.call.input.includes("go test ./internal/api"));
  rows[test].firstChild.click();
  rows[test].querySelectorAll(".event-detail > summary").forEach(summary => summary.click());
  const thinking = data.findIndex((e, i) => i > test && e.kind === "thinking");
  rows[thinking].firstChild.click();
  const rowTop = rows[test].getBoundingClientRect().top + window.scrollY;
  window.scrollTo(0, rowTop - document.querySelector("#pinned").offsetHeight);
}
JS
browser screenshot "$work/trace-detail-dark.png"

# The long session: sort Files by most changed, choose the top file, and open its changes.
browser set media light
browser open "file://$work/trace-long.html"
browser select '#files-sort' most
browser click '#files .file-pick'
browser eval 'window.scrollTo(0, document.querySelector("#pinned").getBoundingClientRect().top + window.scrollY)'
browser click '#expand-diffs'
browser wait --fn 'document.querySelector("#events .event:not([hidden]) .diff-line.add") !== null'
browser screenshot "$work/trace-files.png"

# Capture stdout on a PTY so recap emits its real ANSI colors.
(
  unset NO_COLOR
  python3 - "${trace[@]}" --format text >"$work/terminal.html" <<'PY'
import errno
import html
import os
import pty
import re
import subprocess
import sys

master, slave = pty.openpty()
process = subprocess.Popen(sys.argv[1:], stdout=slave)
os.close(slave)
with os.fdopen(master, "rb", buffering=0) as tty:
    chunks = []
    while True:
        try:
            chunk = tty.read(65536)
        except OSError as err:
            if err.errno != errno.EIO:  # Linux PTYs signal hangup as EIO.
                raise
            break
        if not chunk:
            break
        chunks.append(chunk)
if process.wait():
    sys.exit(process.returncode)

terminal = b"".join(chunks).decode().replace("\r\n", "\n")
excerpt = "".join(terminal.splitlines(keepends=True)[:29])
colors = {"32": "#8bd49c", "33": "#efd081", "34": "#9bbcfb", "35": "#c6a7f5", "36": "#83d0d7"}
parts = re.split(r"\x1b\[(\d+)m", excerpt)
if len(parts) == 1:
    sys.exit("recap did not emit terminal colors")
print("""<!doctype html><meta charset="utf-8"><title>recap trace</title>
<style>
body { margin: 0; background: #171924; color: #eef0f6; }
pre { margin: 20px 26px; font: 15px/20px ui-monospace, monospace; white-space: pre-wrap; }
</style><pre>""", end="")
print(html.escape(parts[0]), end="")
for code, content in zip(parts[1::2], parts[2::2]):
    content = html.escape(content)
    print(f'<span style="color:{colors[code]}">{content}</span>' if code in colors else content, end="")
print("</pre>")
PY
)
browser set viewport 1080 680 2
browser open "file://$work/terminal.html"
browser screenshot "$work/trace-terminal.png"

for picture in trace trace-detail-dark trace-files trace-terminal; do
  cp "$work/$picture.png" "$images/$picture.png"
done
