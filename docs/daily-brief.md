# Daily brief

`recap` scans recent Claude Code, Codex, Pi, and Gemini CLI transcripts for moments where you asked about something unfamiliar. It sends the highest-scoring exchanges to your inference CLI and writes a short Markdown brief. A typical brief explains four to six concepts you might have skimmed while an agent was working, with a rule of thumb for each.

See the [README](../README.md#quick-start) to build recap. The brief also needs at least one of `claude` (Claude Code), `codex` (Codex), `pi`, or `gemini` (Gemini CLI) on your `$PATH`. [Pi](https://pi.dev)

## How it works

```
~/.claude/projects/<slug>/<uuid>.jsonl          ┐
~/.codex/sessions/YYYY/MM/DD/rollout-*.jsonl    ├
~/.pi/agent/sessions/--<cwd>--/<ts>_<id>.jsonl  ┤
~/.gemini/tmp/<project>/chats/session-*.jsonl  ┘
              │
              ▼
   parse  →  pair (user_msg, whole assistant turn), redact secrets
              │
              ▼
   score  →  named signals, user side gates, assistant side amplifies
              (wh-question, reactive, confusion, error-paste,
               imperative/long/slash demotion, assistant depth)
              │
              ▼
   top N  →  dedup, pipe JSON + system prompt into `claude -p`, `codex exec -`, `pi -p`, or `gemini --output-format text`
              │
              ▼
   stdout + ~/.claude/morning-recap/recap-YYYY-MM-DD.md
```

Recap needs no separate API key or SDK. Inference goes through whichever official CLI you already use (`claude`, `codex`, `pi`, or `gemini`), so it inherits your auth, your model selection, and your billing.

## Usage

```sh
recap                           # past 1 day, every tool, auto-pick inference CLI (claude, then codex, pi, and gemini)
recap --days 3                  # 3-day window
recap --since 2026-04-30        # absolute start date
recap --tool claude             # only mine Claude Code sessions
recap --tool codex              # only mine Codex sessions
recap --tool pi                 # only mine Pi sessions
recap --tool gemini             # only mine Gemini CLI sessions
recap --tool both               # Claude Code + Codex, the default before Pi support
recap --sources                 # print each tool's session directory and session counts as JSON
recap --inference codex         # force Codex as the inference engine
recap --inference pi            # force Pi (runs `pi -p --no-session --no-tools`)
recap --inference gemini        # force Gemini CLI (piped headless text output)
recap --raw                     # skip inference, print the scan envelope (scored candidates, structured signals) as JSON
recap --top 50                  # send more candidates to inference (default 30)
recap --no-archive              # don't write the dated markdown file
recap --timeout 600             # raise inference timeout (default 240s)
```

### Cron / launchd

Schedule the brief for 7 a.m. with cron.

```cron
0 7 * * * /Users/you/.local/bin/recap --days 1 >/dev/null 2>&1
```

Then `cat ~/.claude/morning-recap/recap-$(date +%F).md` to read the archive.

## Example output

The first entries from a run of `recap --days 3` follow.

> **APN and AT+CGDCONT.** A cellular modem doesn't get IP data the moment a SIM slots in. It needs an APN (Access Point Name) string that names which carrier gateway to attach to (e.g., `hologram`, `internet`, `iot.t-mobile`). Configuring it means sending the AT command `AT+CGDCONT=1,"IP","hologram"\r` over the modem's UART/serial port (context ID 1, IPv4 PDP type, APN string), then activating the PDP context with `AT+CGACT=1,1` or dialing `*99#`. AT commands are the Hayes-era control protocol every cellular modem still speaks: write `AT+CMD?\r` to query, `AT+CMD=value\r` to set, expect `OK` or `ERROR`. Rule of thumb: if the carrier dashboard shows the SIM "connected" but the device can't reach the internet, the firmware likely registered on the network for SMS/voice without ever telling the modem the APN, a common omission in closed-source firmware blobs that "just work" on consumer SIMs but break on IoT carriers.
>
> **generate_204 connectivity probe.** `http://www.google.com/generate_204` and `http://connectivitycheck.gstatic.com/generate_204` are tiny endpoints that respond with HTTP 204 No Content and zero bytes. Android, ChromeOS, and embedded Linux hit them to detect captive portals…

A typical run produces 4–6 such entries. Each entry ends with a machine-readable `sources: id1,id2` line citing the transcript candidates it drew from. The IDs come from the `--raw` JSON and let a concept card link to its source exchange.

### The engine is an importable package

The scan → parse → redact → score pipeline is available through the Go package `github.com/madebywelch/recap/engine`. The CLI calls the package directly, and the desktop app runs the same pipeline through a bundled executable. [Engine API](../engine/engine.go)

```go
res, err := engine.Collect(engine.Options{Days: 1, MinScore: -100})
for _, c := range res.Candidates {
    fmt.Println(c.ID, c.Score, c.UserScore, c.AssistantBonus, c.Signals)
}
```

`--raw` prints the JSON encoding of `engine.Result`. The format is versioned, and clients can use the example fixture without running the engine. Each candidate includes the name, signed weight, and side (user or assistant) for each signal, plus the sums for each side, a stable ID across rescans, and redacted excerpts. [Engine JSON schema](engine-json.md) · [Example fixture](../testdata/engine-v1.json)

## Configuration

| Path | Purpose |
| --- | --- |
| `~/.claude/projects/*/*.jsonl` | Source: Claude Code session transcripts |
| `~/.codex/sessions/YYYY/MM/DD/*.jsonl` | Source: Codex session transcripts |
| `~/.pi/agent/sessions/--<cwd>--/*.jsonl` | Source: Pi session transcripts (`PI_CODING_AGENT_SESSION_DIR` or `PI_CODING_AGENT_DIR/sessions` override it, as in Pi) |
| `~/.gemini/tmp/<project>/chats/session-*.jsonl` | Gemini CLI sessions, including legacy `.json`. `GEMINI_CLI_HOME` overrides the home directory. [Recording formats](gemini-cli.md) |
| `~/.claude/morning-recap/recap-YYYY-MM-DD.md` | Default archive directory (override with `--archive-dir`) |

The CLI has no config file. Use command-line flags to configure the brief.

## What it filters out

Every transcript format includes a lot of machinery that isn't user input. `recap` drops:

- Tool-call results (Claude masquerades these as `type: "user"` lines)
- Sidechains and meta-injected messages (`isSidechain`, `isMeta`)
- System-instruction wrappers (Conductor, hooks, slash-command markers)
- Bash stdout/stderr blocks, task notifications, environment-context blocks
- Codex's auto-injected env/permissions turns
- Slash commands like `/agents` or `/skill foo` (scored down)
- Session-continuation summary blocks that ride along when context fills
- `[Request interrupted by user]` markers and Codex plugin/app-page injections
- Pi's tool results, `!` bash executions, extension messages, compaction and branch summaries. A `/skill:name` invocation keeps only the words typed after the expanded skill
- Gemini CLI tool responses, injected context and older copies of an updated message
- Duplicate prompts replayed by forked worktrees or resumed sessions (kept once)

What's left is the actual back-and-forth between you and the agent, scored for moments that read like genuine confusion or curiosity.

## How scoring works

A pair is one user message plus every assistant text block before the next user message. Claude Code and Codex write one record per content block and Pi one per model call, so the turn is reassembled from interleaved thinking, text, tool call and tool result records.

The user's message determines whether the pair can qualify. The reply can at most double the user score. A long summary in response to an imperative cannot qualify on its own.

| Signal | Weight | Fires on |
| --- | --- | --- |
| `reactive` | +4 | Whole message is a reaction: `wait`, `huh?`, `what block?` |
| `wh-question` | +3 | A sentence opening with what/why/how/explain/tell me about. Where/when/which need a `?` |
| `confusion` | +3 | "I don't understand", "not sure how", "what do you mean", "wtf" |
| `error-paste` | +2 | Tracebacks, `error:`, `ECONNREFUSED`, `"type":"error"`, `failed:` |
| `question` | +1 | Any other sentence ending in `?`, including "how about X" |
| `imperative` | -1 | First sentence opens with fix/deploy/merge/build/... |
| `ui-feedback` | -1 | Contains an `[Image #N]` reference |
| `long` | -1 / -2 | Over 60 / 150 words (specs, dictations, pasted emails) |
| `slash-command` | -3 | `/agents`, `/skill foo`. Ignores paths like `/Users/...` |
| `assistant-depth` | +1 / +2 | Reply is 80 / 200+ words |
| `assistant-code` | +1 | Reply contains code spans |
| `assistant-explains` | +1 | Reply uses "because", "which means", "under the hood", ... |
| `assistant-thin` | -1 | Reply under 15 words |
| `assistant-cap` | -N | Clamps the assistant bonus to the user score |

`--raw` prints each signal with its side and weight, the user and assistant scores, and the total. To adjust the cutoff, run `recap --raw --days 7 --min-score -100 --top 0` and inspect candidates near your usual `--min-score`. [Engine JSON schema](engine-json.md)

## Desktop app

The Tauri app shows each concept as a card with the explanation, rule of thumb, and source exchange. Its Signal Explorer shows every scored candidate, including those below the cutoff, with filters and a breakdown of each score. Spaced review lets you recall, reveal, and grade a concept. Remembered concepts come back less often, missed ones return tomorrow, and a skipped day leaves the due list waiting.

The app runs the same Go engine as a bundled executable and stores its data in a local SQLite file. It requires no account or server of its own. The release workflow builds Apple silicon macOS packages, which use ad-hoc signing by default. See the desktop guide for first launch, signing, and notarization. [Desktop guide](../desktop/README.md) · [Release workflow](../.github/workflows/release.yml)

## Limitations

- Heuristics are surface-level on purpose. They read sentence openers, a few confusion phrases and error shapes, and the size of the reply. The rules miss confusion phrased as a confident statement. A yes/no status question with a long answer scores a weak 2 and relies on the model to discard it.
- Transcript formats can change with the source CLIs. The parser tolerates unknown fields. Major format changes may require updates.
- Claude session files can grow large (multi-MB transcripts). In a previous run, scanning over 60 sessions with `--days 7` took less than a second. The inference call usually takes longer.
- The recap is only as good as the source material. A day spent purely typing slash commands and accepting suggestions produces a thin recap.

## Project layout

```
main.go        flag parsing, orchestration, stderr phase events, archive
inference.go   shell out to claude/codex/pi/gemini via stdin
prompt.go      the system prompt sent to the inference CLI
engine/        the importable pipeline package (engine.Collect / engine.Score)
  engine.go    Options, scan envelope, version, public API
  scan.go      date-windowed walk of session directories
  parse.go     Session parsers, turn pairing, system-injection filters
  redact.go    secret patterns applied to every pair
  score.go     named-signal heuristics, stable candidate ids, dedup, ranking
  *_test.go    fixtures for pairing, scoring, and the JSON contract
docs/          engine JSON schema (docs/engine-json.md)
testdata/      committed schema fixture (engine-v1.json)
```

The CLI is a single Go binary built with the standard library. The Go tests typically run in under a second with `go test ./...`.
