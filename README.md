# recap

Investigate what your coding agent did and when. `recap trace` turns a Claude Code, Codex, or Gemini CLI session into a timeline of messages, thinking, tool calls, and file changes recorded or inferred from the transcript.

![Claude Code session trace with a selected time range, a summary, and filtered events](docs/images/trace.png)

## Why

When you hand whole tasks to coding agents, you may have several runs in progress without watching any of them step by step. A final summary or a Git diff can leave you wondering why a run took a particular turn.

When a run surprises you, open the trace to see what the agent was told, what it thought if the log includes it, which tools it called and when, and which files those calls may have changed.

## Quick start

Build with Go 1.22 or later. Put the resulting binary in a directory on your `$PATH`.

```sh
git clone https://github.com/madebywelch/recap.git
cd recap
go build -o recap .
mkdir -p ~/.local/bin
ln -s "$(pwd)/recap" ~/.local/bin/recap
export PATH="$HOME/.local/bin:$PATH"
recap trace --latest
```

Open the HTML file at the printed path. `--latest` picks the most recently modified local Claude Code, Codex, or Gemini CLI transcript. Use `--tool claude`, `--tool codex`, or `--tool gemini` with `--latest` to pick a source, or pass a transcript path directly. The repository includes the session shown in the pictures. [Demo transcript](testdata/trace-demo.jsonl) · [How to rebuild the pictures](docs/readme-images.md)

```sh
recap trace --latest --tool codex --out run.html
recap trace testdata/trace-demo.jsonl
```

## What the timeline shows

- User input, agent replies, and any thinking the transcript recorded.
- Tool calls with their inputs, results, and elapsed time when both timestamps are available.
- File changes with the path, a link to the tool call, and a colored diff when the transcript has the changed text. Commits made in the session.
- Pictures the agent looked at, such as screenshots it read, shown with the call that returned them.
- What Claude Code gave the model to read, including reminders, file attachments, and tool list changes.
- Tokens read, reused from cache, and written by each response, plus a Context size lane showing how much the model was given to read.
- Responses that rebuilt the prompt cache, with the pause behind each one and what it cost.
- Recorded stop reasons, turn timings, and settings changes. The Tool and token breakdown lists what happened to each record type.

### Output formats

- **HTML** is the default. Open the self-contained page in a browser to select a time range, search events, or filter them to one file from the Files panel. Use `--out` to choose the output path.
- **Terminal** with `--format text` prints the timeline to stdout. It uses color on a terminal unless `NO_COLOR` is set. Add `--verbose` for wall-clock times, full event details, and diffs. Add `--usage-rows` to show standalone token rows. For a paged view, run `recap trace --latest --format text | less`.
- **JSON** with `--format json` prints the trace for use by other tools. [Trace JSON schema](docs/trace-json.md)
- **CSV** with `--format csv` prints one row per event. [Trace CSV columns](docs/trace-csv.md)

The page shows pictures the agent looked at. Add `--no-images` to leave them out, which keeps the file small. JSON and CSV give each picture's type and size. Add `--image-data` to a JSON export to include the pictures themselves.

![Dark trace with a failed test and the thinking after it expanded beneath the pinned timeline](docs/images/trace-detail-dark.png)

![Opening lines of the terminal trace showing session totals and colored event labels](docs/images/trace-terminal.png)

HTML and text default to a 12-hour US Eastern clock (EST in winter, EDT in summer). Set `--tz` to an IANA time zone such as `America/New_York`, or use `utc` or `local`. Set `--clock` to `12` or `24`. These flags override `RECAP_TZ` and `RECAP_CLOCK`. In HTML, the controls also let you switch to UTC or the browser's time zone. Use `--no-redact` to turn off secret redaction.

### Exploring the HTML trace

Scroll the page to explore the events. The timeline and column heads stay at the top. At widths of 600 pixels or less, the event controls scroll away. Tap **Filters** in the column head to return to them. On narrower screens, use the **Files** button to open the file list.

![A 37-minute session with Files sorted by most changed, one file chosen, and its changes open in the events](docs/images/trace-files.png)

- Drag across the timeline to filter the events to a time range. Drag an edge to resize it or the middle to move it. A horizontal swipe selects on touch screens. A vertical swipe scrolls the page.
- Click a time to jump to the nearest event that matches the filters. Clicking outside the range clears it first. Use **Clear range**, Escape, or a double-click on the chart to clear the range. The file URL keeps the range in its fragment so the same selection opens on reload.
- Use **+**, **−**, **Zoom to selection**, or **Reset** to change the view. Ctrl or Cmd plus wheel zooms around the pointer. Pan a zoomed timeline with Shift+drag, Shift+wheel, or horizontal trackpad scrolling. Vertical scrolling still moves the page.
- The events table has one line per event, with columns for elapsed time, clock time, duration, kind, tool, summary, result, tokens read and written, cost, and lines changed. Summary fills the space left by the other columns. Hover over a shortened tool name or open its row to see the full name. Click a column head to sort by duration, tokens, cost, or files, and click **Elapsed**, **Time**, or **Time order** to go back. **Columns** hides or shows columns and switches between compact and comfortable rows. The page remembers both. On narrow screens the table keeps Elapsed, Kind, Summary, and Result, and an open row shows the rest.
- Rows are grouped by model response. A response row sums its parts: how long the step took, its result, its cost, and the lines it changed. Thinking, messages, and tool calls sit under it, with each call's commands and file changes under the call. Click the arrow beside a row to fold it, or **Fold to responses** to see the session as a list of steps. Up and Down Arrow move between rows, Right and Left Arrow unfold and fold, and Enter opens a row.
- Opening a command shows the command and its output at once, with long output cut to its first lines and a **Show all** button. A call that returned a picture shows the picture. Record types and IDs wait under **Source record**.
- The kind chips filter the table to one or more kinds of event, with a count for each. **Token rows** shows individual usage records. **Failed only**, **Cache rebuilds only** and **Slower than** narrow the list further. They work together with search, the time range, the chosen file, and sorting. **What am I looking at** explains the columns, row types, token terms, and timeline marks.
- With the chart focused, use Left or Right Arrow to step between events, Shift+Left or Shift+Right to extend a range from the cursor, and Enter to zoom to that range.
- On the timeline, tool calls that overlap stack in up to three rows, a command that kept running in the background continues as a thin line, failed calls are red, and commits show as flags in the Disk write lane.
- The **Files** panel lists each written file once with its folder, its number of writes, and the lines added and removed, or why the lines are unknown, such as "changed by git merge". Project files come first. Scratch files and files outside the project each sit under one closed line, and commits are listed below. A strip under each file marks every write across the whole session, so you can see when it changed. Hollow marks are **possible** writes. Hover a mark for its time, or click it to jump to that write.
- Click a file to show only its writes and the tool calls that made them. The other marks on the timeline dim and a chip names the file above the events. **Expand all diffs** then opens each change to that file in order. Click the file again, the chip's ×, or press Escape to show every file. The file works together with the time range, search, and the kind chips, and the URL fragment keeps it with the range.
- With a range selected, the panel lists only the files written in it, with counts for the range. On longer sessions, filter the paths or sort by first changed, most changed, or path. Sorting by path groups files by folder. Up and Down Arrow move between files, and Enter chooses one.

### Annotate a session

Add notes to an event, a moment, or a time range. Recap saves them separately and never changes the session file. Find event IDs with `recap trace session.jsonl --format json`.

```sh
recap note add session.jsonl --event e12 --tag review "Check this tool result"
recap note add session.jsonl --at 1:53.5 "The approach changes here"
recap note add session.jsonl --range 113s-2:05 "Review this interval"
recap note list session.jsonl
recap note edit session.jsonl NOTE_ID "Updated note"
recap note rm session.jsonl NOTE_ID
recap trace session.jsonl --serve
```

`--serve` prints a private loopback URL for the trace page, which can then save notes. Hover an event and choose **Add note**, choose **Note this moment** beside the timeline cursor, or select a period and choose **Note this period**. N does the same from the keyboard, and Ctrl or Cmd plus Enter saves. Notes sit under their event or as rows at their time, in a **Notes** lane on the timeline, and in a **Notes** tab beside **Files** that you can filter by text, tag, and author. Search, the kind chips, a chosen file, and a selected period hide notes like other rows. Jumping to a note inside a folded group unfolds it.

![The demo session with a period note selected on the timeline, its Notes lane, and the Notes tab open](docs/images/trace-notes.png)

A page written to a file can show and add notes too, but new notes stay in that browser. Use **Download notes** and `recap note import session.jsonl FILE` to add them to the notes file. Notes also show in terminal and JSON traces. [Storage, command options, the page, and the served API](docs/trace-notes.md)

### Cost

Trace shows estimated USD cost at list prices on each response, in the Cost lane, and for selected periods or files. Response costs use exact arithmetic on recorded token counts and separate fresh input, cache reads, cache writes, and output. In the events table, all costs on a page use the same number of decimal places, between two and four, based on the smallest charge. Charges below $0.0001 show as “under $0.0001”. An open response shows its parts as a table of tokens, rate, and amount. There and elsewhere, amounts show whole cents from $1, two significant digits below that, and “under $0.0001” for smaller ones. The “Where the cost went” section estimates what later responses spent re-reading tool results, messages, and context additions. When Claude Code saved its own running cost in the session file, the header shows it beside the estimate, as in “Claude Code reported $0.31, recap estimates $0.28”. The two can differ because Claude Code uses its own prices and can count requests the transcript does not show.

### Cache rebuilds

A provider keeps the start of a prompt in cache for a few minutes after each request, 5 minutes by default for Claude and 30 minutes for recent OpenAI models. When an agent pauses longer, the next request sends the whole conversation again at the cache write price, many times the price of a cache read. In autonomous sessions the pause is rarely a person. It is usually a long test run, a build, a wait on CI, or a child agent.

Trace finds every response whose cache read collapsed while its prompt did not shrink, for the main agent and each child agent separately. The response row carries a **Cache rebuilt** mark, and opening it says why and what it cost, for example “Cache rebuilt after 6 min 54 s, longer than its 5 min lifetime, waiting on a command (npm run test:e2e, 6 min 48 s). 13,315 tokens were sent again at the write price: about $0.046 more than a cache read.” The header totals the rebuilds after pauses and their share of the estimate, and lists those after compaction, which are expected, apart. On the timeline, an orange band covers each pause before a rebuild.

![The demo session's last response opened, saying its cache was rebuilt after a 6 min 54 s test run and what that cost, with an orange band over the pause on the timeline](docs/images/trace-rebuild.png)

What it cannot show: the file records what the provider billed, not why, so the reason is inferred from timing. Requests the transcript leaves out can also use the cache. Codex models before GPT-5.6 have no fixed cache lifetime, and Gemini CLI sessions are not covered. [Detection rule, lifetimes and sources](docs/trace-json.md#cache-rebuilds)

List-price estimates apply even to sessions covered by a subscription. Use `--prices prices.json` or `RECAP_PRICES` to supply your own rates. [Price table](engine/trace_prices.json) · [Overrides, attribution, and billing gaps](docs/trace-json.md#cost)

## What the transcript can show

- **Codex thinking.** Codex can save encrypted reasoning, a readable summary, or readable reasoning text. For an encrypted-only block, the trace shows when it happened if there is a timestamp. Reasoning token counts appear when the transcript reports them. Full text is unavailable for encrypted blocks.
- **Claude Code thinking.** The trace shows readable thinking saved in the transcript, with secret redaction applied by default. When Claude Code saves a thinking duration or token count, the trace can show those figures even when the thinking text is unavailable.
- **Gemini CLI thinking and timing.** The trace shows saved thought summaries, warnings and errors, and usage per response, including cached, thinking, and tool-use tokens. Tool durations require both a scheduled and a completed snapshot. Legacy JSON usually keeps only the completed snapshot. Gemini CLI omits API stop reasons, request timing, and most run settings from its session files. [Gemini CLI recording formats](docs/gemini-cli.md)
- **File tools.** Claude Code and Gemini CLI file tools and Codex patches appear as **recorded** writes. A recorded failure suppresses the write. If the outcome or changed text is missing, the trace may have only the call or path as evidence.
- **Shell commands.** Claude Code Bash results can include recorded file changes and diffs. For shell commands without recorded edits, the trace labels a redirect or another recognized write command as a **possible** write based on its arguments. It can miss writes inside scripts or commands it does not recognize. It does not check the filesystem to confirm the write.

## Where this is going

We want to add checks that evaluate a session and a shared timeline for several sessions from a group of agents. Both are directions for future work.

## Privacy

`recap trace` reads the transcript locally and calls no model. Static exports use no network. `--serve` listens only on `127.0.0.1`.

Recap replaces common secrets with `[REDACTED]` by default. The patterns cover Stripe, OpenAI, and Anthropic-style keys, GitHub, Slack, AWS, and Google tokens, JWTs, bearer headers, `key: <value>` forms, private key blocks, and long hex strings. Other sensitive text may still appear in the output. Review an exported trace before sharing it. [Redaction patterns](engine/redact.go)

## Limitations

Trace supports Claude Code, Codex, and Gemini CLI. Transcript formats can change with the source CLIs, and the trace depends on what they saved. Recap skips malformed lines, and missing timestamps or unmatched results can leave gaps in the timeline.

## License

[MIT](LICENSE).
