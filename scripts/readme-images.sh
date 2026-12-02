#!/usr/bin/env bash
set -euo pipefail

cd "$(dirname "$0")/.."
demo=testdata/trace-demo.jsonl
long=testdata/trace-long.jsonl
images="$PWD/docs/images"
work=$(mktemp -d)
session="$(agent-browser session id --scope worktree --prefix recap-images)-$$"
browser() { agent-browser --session "$session" "$@"; }
server=
cleanup() {
  [ -z "$server" ] || kill "$server" 2>/dev/null || true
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
  const row = i => document.querySelector(`#events .row-button[data-index="${i}"]`);
  // A command opens with its command and output; the thinking after it opens too.
  const test = data.findIndex(e => e.call?.status === "failed" && e.call.input.includes("go test ./internal/api"));
  row(test).click();
  const thinking = data.findIndex((e, i) => i > test && e.kind === "thinking");
  row(thinking).click();
  const rowTop = row(test).getBoundingClientRect().top + window.scrollY;
  window.scrollTo(0, rowTop - document.querySelector("#pinned").offsetHeight);
}
JS
browser screenshot "$work/trace-detail-dark.png"

# The cache rebuild after the end-to-end run, with its row open under the timeline.
browser set media light
browser open "file://$work/trace.html"
browser eval --stdin <<'JS'
{
  const data = JSON.parse(document.querySelector("#trace-data").textContent).events;
  const index = data.findIndex(e => e.cache_rebuild);
  const row = document.querySelector(`#events .row-button[data-index="${index}"]`);
  row.click();
  const rowTop = row.getBoundingClientRect().top + window.scrollY;
  window.scrollTo(0, rowTop - document.querySelector("#pinned").offsetHeight - 160);
}
JS
browser screenshot "$work/trace-rebuild.png"

# The long session: sort Files by most changed, choose the top file, and open its changes.
browser set media light
browser open "file://$work/trace-long.html"
browser select '#files-sort' most
browser click '#files .file-pick'
browser eval 'window.scrollTo(0, document.querySelector("#pinned").getBoundingClientRect().top + window.scrollY)'
browser click '#expand-diffs'
browser wait --fn 'document.querySelector("#events .event:not([hidden]) .diff-line.add") !== null'
browser screenshot "$work/trace-files.png"

# Notes: written with recap note, then read and selected on the served page.
notes="$work/notes.json"
note() { "$work/recap" note add "$demo" --notes "$notes" "$@" >/dev/null; }
note --event e5 --author Robert "States the plan before running anything."
note --event e11 --tag failure --author Robert $'The first run fails before any HTTP code.\nThe nil slice is the real cause, not the handler.'
note --range 1:27-2:20 --tag fix --author Robert "The fix lands in this stretch: one edit, then a green store test."
note --at 1:53 --author Robert "The user changes the brief here: insertion order matters."
note --event e30 --tag review --author "Automated check" "Edit changes one line; the store test runs right after."
"${trace[@]}" --notes "$notes" --serve >"$work/serve.txt" &
server=$!
until [ -s "$work/serve.txt" ]; do sleep 0.1; done
browser set viewport 1440 900 2
browser open "$(head -n 1 "$work/serve.txt")"
browser wait --fn 'document.querySelectorAll("#events .note-card").length === 5'
browser click '#notes-tab'
browser eval 'document.querySelector("#events .note-row .note-scope button").click(); window.scrollTo(0, 0)'
browser wait 2000
browser screenshot "$work/trace-notes.png"
kill "$server"
server=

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

for picture in trace trace-detail-dark trace-rebuild trace-files trace-notes trace-terminal; do
  cp "$work/$picture.png" "$images/$picture.png"
done
