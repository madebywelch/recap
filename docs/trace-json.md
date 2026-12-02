# Trace JSON schema, version 1

`recap trace <session> --format json` writes one JSON object to stdout. Its top-level fields are `schema` (the integer `1`), `header`, and `events` (an array). When present, session annotations appear in a top-level `notes` array. The trace object also backs the HTML timeline.

Field names are stable within this schema version. Readers should tolerate additional fields and event kinds.

Display clock and time zone settings affect HTML and text only. JSON and [CSV](trace-csv.md) use UTC RFC 3339 timestamps.

## Header

| Field | Meaning |
| --- | --- |
| `tool` | `claude`, `codex` or `gemini`, detected from the records. |
| `session_id`, `cwd` | Session identifier and working directory when recorded. |
| `project_hash` | Gemini CLI project identifier, when recorded. |
| `models` | Distinct model names in order of first appearance. |
| `start`, `duration_ms` | Earliest available record time in UTC (RFC 3339) and elapsed milliseconds through the last available record time. Both are `null` when timestamps are unavailable. |
| `prompts`, `turns` | Number of main-agent prompts. `turns` is the original field name. |
| `responses` | Number of model responses identified by usage, a message ID, or a run of response items. |
| `commands_run`, `commands_failed` | Shell commands recorded anywhere in the session and how many had a known failure. Checks on a command count as tool calls. |
| `tool_calls` | Counts of tools called by the model, by name. Includes calls whose results are missing. Runtime commands and patches inside a call have their own events. |
| `files_written`, `possible_files` | Distinct project files. The first count includes recorded changes, script evidence and paths reported by Git. The second count includes the remaining paths suggested by shell commands. |
| `scratch_files` | Distinct scratch files with any of the same forms of evidence. |
| `commits` | Number of identified commits made in the session. |
| `time` | Wall time in milliseconds. See Timing. |
| `tokens` | Sums of the reported usage for distinct model responses, with absent fields omitted. |
| `cost` | List-price estimates and responses that could not be priced. See Cost. |
| `reported_cost` | The session cost the source CLI saved for itself, when it saved one. See Reported cost. |
| `cache_rebuilds` | Responses whose prompt cache was lost, totaled by reason. See Cache rebuilds. |
| `records` | Object keyed by transcript record type. Every record contributes once to `shown`, `folded`, or `not_shown`. A `reason` explains omitted records when `not_shown` is nonzero. |
| `record_subtypes` | Breakdown of record families such as `event_msg`, `response_item`, `attachment`, and `queue-operation`. Subtype counts are included in the main counts. Records without a subtype appear only in `records`. |
| `run_settings` | First recorded value for each available main-agent setting. See Settings and timing. |
| `blank_lines` | Number of blank physical lines, omitted when zero. |
| `malformed_lines` | Number of nonblank lines skipped because they could not be decoded as a record with a type. |
| `redacted` | Whether recap applied its secret redactor. Use `--no-redact` to disable it. |

A Codex `world_state` record is an internal snapshot or update of tools, permissions, environments, model and other settings. The trace uses the separate records for settings and instructions actually given to the model.

A record is `shown` if it produces an event, even when the default display groups or filters that event. `folded` means it contributed to another event, such as a paired tool result, a repeated usage observation, or linked request settings. `not_shown` includes internal snapshots and bookkeeping the trace does not read. Add the three columns, `blank_lines`, and `malformed_lines` to get the physical line count for JSONL. For a legacy Gemini JSON document, count one session header plus one per message. Gemini snapshots and repeated tool results are folded into their events, and records removed from the effective history can be counted as not shown.

## Events

Events are sorted by timestamp, then transcript order. A Claude Code usage record saved before its primary response can move to that response's timestamp and follow it in the timeline. In that case `reported_at` gives the original record time. Events with missing timestamps stay anchored to the preceding timestamped record for ordering. Each event has an `id` unique within the export, a `kind`, UTC `timestamp`, `offset_ms` from the start, an `agent`, the source `record_type`, and a one-line `summary`. Missing times are `null`. IDs such as `e12` identify events within one export. The agent is `main`, a recorded agent or thread ID, or `sidechain` when Claude Code marks a sidechain without an identifiable agent.

Each event also has a `source` object. Its `line` is the one-based physical JSONL line. Its `part` identifies the event within that line, such as `block:0` for the first content block or `usage` for usage from the same record. A derived write uses the source of its tool call. Optional `record_id` and `item_id` carry native identifiers such as a Claude Code record UUID or a Codex call ID, with secret patterns masked. The `fingerprint` is the first 128 bits of SHA-256 of the original line text with surrounding whitespace removed, in hex. An inferred session start has `line: 0` and `part: "inferred_start"`. Gemini messages use a fingerprint of the native message ID and a physical JSONL line or logical JSON record number. [Gemini note anchors](trace-notes.md#anchors-and-resolution)

| Kind | Additional fields |
| --- | --- |
| `input`, `output` | `text` holds the message. A matched Claude Code prompt has `queue_wait_ms` when both queue timestamps exist. Older Claude Code injected records can still carry `injected: true`. |
| `thinking` | `thinking` is `text`, `summary`, `encrypted`, or `empty`. The `text` field contains readable thinking or a summary if present. `tokens.reasoning` appears when the block reports a count or the response recorded a count and it can be assigned to this block. `thinking_duration_ms` uses a recorded duration or matched start and finish timestamps. Ciphertext is omitted. |
| `tool` | `call` holds the invocation and any matched result. |
| `tool_result` | `text` holds a result that could not be paired, with its call ID when known. |
| `write` | `write` holds the path and available evidence of a disk write. |
| `commit` | `commit` has a short `hash`, `subject`, evidence for named `files`, and `files_changed`, `lines_added`, and `lines_removed` when recorded. `call_event` links to the command whose output reports the commit. |
| `usage` | `tokens` holds the reported usage for one model response. |
| `context` | A recorded addition to what the model was given to read. Consecutive additions from the same agent share a `group` equal to the first member’s event ID. `context_label` describes the addition. `text` contains recorded rendered text when `context_rendered` is true, and other saved details when available. Codex instructions, skill lists, role, environment and tool lists have `setup: true` and share a group per agent. |
| `queue` | A queue operation. `text` holds the message if present. |
| `settings` | `settings` holds changed values or request settings with no matching response. |
| `quota` | `quota` holds the recorded Codex quota snapshot. |
| `notice` | A session notice, such as a Codex error or Gemini CLI warning. |
| `session_start`, `turn_start`, `turn_context`, `turn_end`, `compaction`, `other` | Structural records. `other` has the summary `Record this version of recap does not read` and its source type in `record_type`. `text` may include details from the source. A session start inferred from the earliest timestamp has `record_type: "inferred"`. |

`images` lists pictures a tool returned to the model, such as a file read by Claude Code's `Read` or an image item in a Codex tool result, and pictures pasted into a prompt. Each has `media_type`, `bytes` (the size of the recorded picture), and `width` and `height` when recap can read them. When the CLI scaled a picture down before the model saw it, `original_width`, `original_height` and `original_bytes` give the original. `data` holds the picture as a data URI only with `--image-data`. A picture's bytes never appear in `call.output`. Claude Code's note to the model about a scaled picture ("[Image: original 2880x1800, displayed at ...]") folds into the call that returned the picture, and its source is kept in `folded_sources`.

`cache_rebuild` appears on a response's primary event when its prompt cache was rebuilt. See Cache rebuilds.

`model` appears on events for which the model is available. `record_type` can include a source subtype, such as `response_item.reasoning`. `response_event` links thinking, model messages, tools, commands, usage and related file events to the primary response event. The primary event links to itself, including a standalone usage event when no response body was saved. A prompt can link to the first following response. `folded_sources` keeps source and kind references for notes on reclassified setup, queue operations, or saved tool input.

### Tool calls and writes

- `call` contains `name`, native tool `id` when available, `input` and the paired `output` as text. `command` contains the shell command in plain text where available. `status` is `ok`, `failed`, `running`, or `unknown`. `exit_code` is an integer or null. `error` remains true, false or null. Gemini's original result status is retained in `source_status`. A call that started one or more failed commands has `status: "failed"`. Its own exit code remains null unless the tool itself has an exit code.
- `call.parent_event` points from a runtime command or patch to its model tool call. `call.children` lists those events on the parent. Recap uses a shared call ID if the runtime supplies one. In the observed Codex format the JavaScript call ID differs from the shell item ID. A process session ID printed by the launcher matches the runtime command's process ID for background jobs. Otherwise Recap matches within a tool's timestamp window for the same agent and turn, prefers a matching literal command, and uses transcript order if the clocks are missing. Checks on a yielded JavaScript cell extend its matching window. `call.checks` links a shell command with later checks when a session ID is saved in their arguments or result. On an open transcript Recap can represent a still-running command when the launcher records one process ID and names a single literal command.
- `call.result_at` and `call.duration_ms` describe the wait until the model got control back. For a shell command returned early, `call.background: true` marks it and `call.ended_at` gives its later finish when recorded. A missing finish stays unknown. The page draws the time spent in the background as a thin line. For tool calls timed with snapshots, such as Gemini CLI, a duration requires both a start and a finish.
- `call.output_truncated` flags a result the transcript says was cut short. `original_output_tokens` and `original_output_lines` retain the original size when reported. `call.saved_inputs` holds tool input copies linked by Claude Code tool ID.
- A Claude Code result may provide `permission_decision` (`decision`, `source`, `reason_type`), `permission_mode`, and `sandboxed`. Unmatched results can carry these settings on their event. `call.more_files` gives the additional edit count reported by a Bash result.
- `write` contains `tool`, `certainty`, `operation` when known, and `path` when available. Moves can include `from_path`. `call_id` is the source tool ID and `call_event` links to its event. `scope` is `project` inside the working directory, `scratch` in common temporary directories outside the project, `outside` for other paths, or `unresolved` for paths with variables, globs, substitutions, or no concrete name. Relative paths use the recorded command directory where available. With no recorded workspace, bare relative paths are treated as project paths. Unresolved changes keep their evidence but have no file listing.
- `write.cause` is `edit` for a file tool, `shell` for a shell write, or `git` for Git activity. File changes from one Git operation such as a merge share a `group`. HTML and text display one change group. JSON and CSV preserve per-file events and their source anchors. `write.seen_in_git` links to the command or commit that reported the path. A Git status, stat, or staging observation can describe a file changed earlier than the trace. Commit names come from commit output or matching staged evidence when it covers the reported count.
- `recorded` identifies a file-tool operation, a Claude Code Bash edit, or a Codex patch. A recorded tool failure suppresses writes derived from that file tool. Claude Code Bash may report edits made before a command failed. `content` and `diff` contain a recorded change when available. `lines_added` and `lines_removed` are null when the record does not provide enough detail.
- `script` identifies a write named in an inline Python, Node, Perl or Ruby script or patch. The event carries the source lines as evidence. `possible` covers less direct evidence such as shell redirects, `tee`, `sed -i`, copies, or Git observations without a recorded edit. These classifications use the session alone.


### Token usage

`tokens` can contain `input`, `output`, `cached`, `cache_write`, `cache_write_short`, `cache_write_long`, `reasoning`, `tool`, and `total`. Absent counts are omitted, and a reported zero is retained. The values follow the source's accounting rules. For Claude Code the Context size lane adds `input`, `cached`, and `cache_write`. Codex `input` already includes cache reads and writes, so the lane uses `input`. Gemini CLI `input` includes cache reads and the lane uses it directly. The optional write-lifetime counts are included in `cache_write`. Header totals for each lifetime sum the counters explicitly reported for that lifetime.

The comparable header fields are `fresh_input` (input neither read from nor written to cache), `cached_input` (cache reads), `cache_write` (input saved in cache), `output`, and `reasoning` when reported. Claude Code reports the three input categories separately. Codex reports input including cache reads and writes, so the trace subtracts both from `input`. Gemini reports input including cache reads. A missing count stays omitted. Reasoning follows the source's accounting and can already be part of output. Output and reasoning tokens are excluded from the lane. When a recorded model capacity is available, the page shows the percentage of that capacity used by the input.

Claude Code records usage on assistant messages. Repeated usage on blocks with the same agent and message ID is counted once, using the last reported counters. The older request ID can identify the response when the message ID is missing. `usage` on the primary response event carries the same counters as its standalone usage event. When the response has several visible parts, the trace prefers its text, then a tool call, then thinking. Codex can save readable reasoning, a summary, an encrypted block, or an empty block. Codex model-usage records can report reasoning tokens even when the thinking text is unavailable. Per-response usage takes precedence over mirrored `token_count` records, and repeated cumulative snapshots are counted once. When the file supplies a response ID on both records, that ID links the usage. For rollouts without shared IDs, the trace links usage to the preceding eligible response items for the same agent between usage and turn boundaries.

Gemini CLI usage comes from the final saved snapshot of each response message. `reasoning` comes from `thoughts` and `tool` from `toolUsePromptTokenCount` as stored in the transcript’s `tokens.tool`.

### Cost

Monetary amounts are JSON numbers in USD. `header.cost.basis` labels them as estimates at list prices. The amounts use exact decimal arithmetic on the recorded billable tokens and the selected rates. This is an API list-price estimate for subscription sessions, too.

- A response's primary event gets `cost` with `input` (fresh input), `cache_read`, `cache_write` (both lifetimes combined), `output`, and `total`. Its `lines` list each charged part with `part` (`input`, `cache_read`, `cache_write_5m`, `cache_write_1h`, or `output`), billed `tokens`, `per_million` (the effective rate after date, tier, regional, and long-context adjustments, omitted when the list has none), and `amount`. A 1-hour cache write line appears only when the response recorded one. Gemini CLI has no cache write lines. `rate_notes` names the rate period when the model's rates change over time and can also explain rate adjustments or known omissions. Reasoning is included in output. See the [Gemini CLI cost mapping](gemini-cli.md#cost-estimates) for separate thinking and tool-use prompt counts. When Recap cannot link usage to a response, its usage event carries the cost. A standalone usage row and another tool call from the same response can have `response_event` pointing to the primary event.
- `header.cost` has the same five amounts summed over priced responses, `responses_priced`, `by_model` keyed by the recorded model, and `by_turn`. A turn entry has `event` pointing to the main user input and the amounts incurred by its responses. Recap uses recorded turn and root turn IDs when it can link them to a prompt, and otherwise uses the most recent main user input. An entry before the first prompt omits `event`. A turn with no priced responses omits the amounts.
- `price_list_date` identifies the applied price list. For a merged override, `base_price_list_date` identifies the shipped list used for other models. An unpriced response omits `cost` and can have a plain `cost_unavailable` message such as `no price for example-model`. The header's `unpriced` counts responses by message. The header omits amounts when no response was priced.
- `carried_cost` on an input, context addition, or tool result estimates what later responses spent reading that event. A paired result appears under its tool call. `kind` identifies the input kind, `tokens_added` is the estimated share of context growth, and `responses_read` counts later reads, including the first response that saw the addition. `priced_reads` counts reads with prices. `estimated_cost` is omitted if none could be priced.

For attribution, Recap subtracts the previous response's input and output from the next response's input. Positive growth is shared according to the bytes of recorded text added in between. Tool results use delivery order, and Codex runtime records for commands inside a tool are excluded because the tool's result is what the model sees. Each later response contributes its average cost per input token across fresh, cached, and written input. Inferences run separately per agent and end at a compaction, context shrink, or missing input count. Prompt edits, unrecorded input, and different token densities can affect the estimate. Carried costs cover only part of the session total.

#### Reported cost

Claude Code rewrites a `cost-state` record as a session runs. It holds the CLI's own running cost and timings, has no timestamp, and the last one in the file wins. Recap reads it into `header.reported_cost` and counts the record as folded, never as an event. The object has `source` (`Claude Code`), `total_usd`, and when recorded `api_duration_ms`, `tool_duration_ms`, `duration_ms`, `lines_added`, `lines_removed`, `by_model` (USD by model name) and `unknown_model_prices` when the CLI lacked a price for a model. The CLI uses its own price table and can count requests the transcript does not show, such as auto-mode checks, so it can differ from recap's estimate. The page and text output show both.

A file selection sums each response linked to its writes once. Where command or patch runtime records have no link to a response, Recap can show the writes without a response cost.

#### Cache rebuilds

A provider keeps a prompt's prefix in cache for a set time after the last request that wrote or read it. The first request after the cache is gone sends the whole prefix again at the write price, or at the full input price where the provider bills no writes. Recap finds these responses from the recorded token counts, then infers why from timing. The file records what the provider billed, not why, so the reason is recap's inference. Recap makes no network calls and calls no model to do this.

**Detection.** Each agent keeps its own cache, so the main agent and every child agent are compared only with their own previous response. For a response with a previous response from the same agent, the cache held at most the smaller of the two prompts. The prompt is input plus cache reads and writes for Claude Code, and `input` for Codex. A response is a rebuild when either:

- its cache read is under 10% of that held prompt (a full rebuild), or
- its cache read is under half of the previous response's cache read (a partial rebuild, `partial: true`).

The lost tokens (`tokens`) are the held prompt minus this response's read. Losses under 1,024 tokens are left out. The first response of an agent is never a rebuild, and a missing input count skips the comparison. A long gap alone never counts: if the read held, nothing was lost.

Why these cuts: in recorded Claude Code sessions a response often reads only the prefix written two requests back, so its read falls to 25 to 60% of the previous prompt with no loss at all. Comparing with the previous prompt alone would flag that as a partial loss on almost every step. A read that falls below the previous read cannot come from that pattern, so partial rebuilds compare with the previous read. Full rebuilds use the 10% cut from the previous prompt, which also catches a second response that misses the first one's write.

**Reason.** `reason` is the first that applies:

| `reason` | Meaning |
| --- | --- |
| `compaction` | A compaction record came between the two responses, or the prompt shrank. This miss is expected: `expected: true`, and it is kept out of the waste totals. |
| `model_changed` | The model differs from the previous response's model. Each model keeps its own cache. |
| `pause` | The pause was longer than the cache lifetime. |
| `prefix_changed` | The pause was within the lifetime, so the start of the prompt must have changed. The file does not say why. |
| `unknown` | The file does not record when this request began. |

**Pause.** `pause_ms` runs from when the previous request began to when this one began, and `pause_start` and `pause_end` give those times in UTC. Anthropic measures the lifetime from the start of the request that last wrote or read the entry, and OpenAI refreshes coverage on each read, so the start of the previous request is the best evidence of when the cache was last used. Claude Code and Codex save no request start. Recap uses the most recent timestamped prompt, setup, model activity or tool result for that agent before the response, the same moment that starts `wait_ms`. When the previous response has none, recap uses its first saved part, which can shorten the pause.

**Lifetime.** `lifetime_ms` comes from the [lifetime table](../engine/trace_cache_lifetimes.json), which names each provider's documentation page and the date it was read. When the previous write recorded its lifetime, `lifetime_basis` is `recorded`: Claude Code saves 5-minute and 1-hour writes separately, and Codex on GPT-5.6 and later saves 30-minute and 12-hour writes. A write of only the long kind gives the long lifetime. Otherwise the provider's documented default applies and `lifetime_basis` is `provider_default`. OpenAI models before GPT-5.6 have no fixed lifetime, so `lifetime_ms` is null and recap calls a pause of 5 minutes or more the likely cause, the low end of the typical in-memory retention their documentation gives.

| Provider | Lifetime | Source, read 2026-12-01 |
| --- | --- | --- |
| Anthropic | 5 minutes by default, 1 hour as an option | [Prompt caching](https://platform.claude.com/docs/en/build-with-claude/prompt-caching) |
| OpenAI, GPT-5.6 and later | 30 minutes by default, 12 hours as an option, both minimums | [Prompt caching](https://developers.openai.com/api/docs/guides/prompt-caching) |
| OpenAI, before GPT-5.6 | No fixed lifetime: typically 5 to 10 minutes of inactivity in memory, up to 1 hour | Same page |
| Google Gemini | Best effort, no guaranteed retention | [Context caching](https://aistudio.google.com/docs/caching) |

**What it waited on.** `waited_on.kind` names the longest thing inside the pause, with `name`, `duration_ms` and the `event` ID when known: `command` (a shell command, named by its first line), `agent` (a Claude Code `Task` or `Agent` call, named by its description), `tool` (any other tool call), `person` (the next thing was a typed prompt in the main agent), `response` (the previous response itself ran for most of the pause), or `not_recorded`. It is filled for `pause` and `prefix_changed`.

**Cost.** The lost tokens are spread over what the response was charged for them, in prompt order: 1-hour writes first, then 5-minute writes, then fresh input. Each part costs its effective rate on the response's cost lines minus the cache read rate on the same lines, so date, tier, region and long-context changes carry through. `charged_as` is `cache_write`, `input` or `cache_write_and_input`. `avoidable_cost` is that difference, an estimate at list prices in USD. An unpriced response keeps `tokens` and gives `cost_unavailable` instead of an amount.

Codex logs usage twice, once per response and once as a running total. The trace counts it once. Codex on GPT-5.6 and later records cache writes. Earlier models record none, so a miss shows as fresh input and costs the input rate minus the cached rate. Gemini CLI is not covered: implicit caching has no documented lifetime and bills no writes, so no event or header field appears for it.

Each rebuild also has `previous_response` (the event ID compared with), `previous_prompt_tokens`, `previous_read_tokens`, `prompt_tokens`, `read_tokens`, and `sentence`, the plain description the page and terminal show.

`header.cache_rebuilds` appears for Claude Code and Codex sessions with two or more responses. `after_pause`, `after_compaction` and `other` (model changes, unexplained misses and unknown timing) each have `count`, `tokens`, `avoidable_cost` when any were priced, and `unpriced`. `share_of_estimate` is the after-pause avoidable cost as a fraction of `header.cost.total`. `basis` labels the amounts and `lifetimes_date` dates the lifetime table.

#### Price lists

The [embedded list](../engine/trace_prices.json) gives the source URLs and date for the rates. Recap checks the exact model ID first, then a documented alias or the same model family with a dated snapshot suffix or Claude Code's `[1m]` selector. Broad aliases use the first-party defaults as of the list date. Gemini IDs require a listed rate or an explicit alias in the supplied table.

Use `recap trace session.jsonl --prices prices.json` or set `RECAP_PRICES`. The flag takes precedence. Use the embedded file as a template. Each model entry replaces all rates for that model, and new entries and aliases extend the table. Set `"replace": true` to use just the supplied table. The date and sources are required. Rates are positive USD per million tokens and can have up to six decimal places. `cache_write` is Anthropic's 5-minute or OpenAI's 30-minute rate, and `cache_write_long` is the respective 1-hour or 12-hour rate. Omit a write rate when the provider lists no charge category for it.

A model can give an optional `from` array, for example `"from": [{"date": "2026-12-01", "input": 4, "output": 20}]`. Each entry takes effect on its `date` and replaces the token rates it names. Omitted rates carry forward. Dates must be valid `YYYY-MM-DD` values in strictly increasing order. Use `"clear_long_context": true` on an entry if the published change removes a long-context premium. Recap uses the response timestamp in Pacific time, or the price list's date if the response has no timestamp. GPT-6.2 Ultrafast uses the same rule for its published promotional cutoff. The header's `price_list_date` continues to identify the price list.

The list includes published context and tier adjustments, which apply to the rates in effect for the response. Haiku 5.5 has a higher rate above 100,000 input tokens. Priced GPT-6 and GPT-5.6 models with long-context rates use them above 272,000 input tokens on each request. GPT-5.4 and GPT-5.5 use their provider's whole-session rule for Standard, Batch, and Flex. The thresholds include cache reads and writes. When available, Recap uses the recorded speed or service tier, including Codex Priority as Fast, and supported recorded inference regions. Unspecified tier uses Standard, and cache writes without a reported lifetime use the short rate.

The estimates exclude separate tool and service charges such as web search requests and unrecorded search content, file search and storage, containers or code execution, and Anthropic's auto-mode classifier or hosted services. The files generally lack the billing detail for account credits, subscription and contract terms, custom or third-party endpoint rates, and unrecorded tiers, regions, or cache lifetimes. A custom list can fill in historical changes missing from the shipped list and supply negotiated rates.

### Settings and timing

`settings` and `header.run_settings` can include `model`, `effort`, `git_branch`, and `cli_version`. Claude Code can also report `per_turn_effort`, `permission_mode`, `sandboxed`, and a `requested_model` that differs from the recorded model. When the response’s request reference matches an API request, its settings include any `max_tokens`, `request_effort`, and `context_management_edits` recorded in that request. The last field is true when the request has one or more edit rules and false for an explicitly empty list. Settings can also include `service_tier`, `speed`, and `inference_geo` when the source reports them.

A Claude Code response can carry `stop_reason` and its readable `stop_label`. `thinking_duration_ms` and `tool_input_stream_ms` retain the CLI’s durations when available. A Codex event can carry `turn_id`, `root_turn_id`, and `model_context_window` in tokens. Its effective settings can include `approval_policy`, `approvals_reviewer`, `sandbox_policy`, and `permission_profile`. Policy values retain their recorded string or object shape.

Codex turn boundary events can have a `turn` object with the recorded `started_at` and `completed_at` times in UTC, `duration_ms`, and `time_to_first_token_ms` measured from turn start. The object can also contain `abort_reason` or a structured `terminal_error`. These values are separate from the event’s envelope time and from the duration measured between a tool call and a result. The `quota` event retains the first snapshot with data and subsequent changes. Null fields inside a snapshot preserve the absence of a reported value.

Gemini CLI can report the model and `workspace_directories`. The trace shows explicit informational, warning, and error messages as notices. The transcript has no separate API stop-reason or request-timing fields. [Recording formats](gemini-cli.md)

### Wall time

`header.time` has `model_ms`, `commands_ms`, `other_ms`, and `tool_ms`. The first three partition the elapsed wall time. For each response with sufficient times, `wait_ms` is the interval from the most recent preceding timestamped prompt, setup, model activity or tool result for that agent through the response's last recorded part. The trace clips and unions these intervals across agents for `model_ms`. It then counts recorded command runtime, including known background spans, where the model was not already counted. `other_ms` is the remaining time, including other tools, gaps with insufficient evidence, and the tail after the last response. `tool_ms` is a separate union of model tool call intervals through return to the model. It excludes runtime children and is bounded by the session length. Tool and model intervals can overlap, so `tool_ms` is not a fourth part of the split.

## What the trace cannot show

- Why a cache was lost. Cache rebuilds report what the provider billed and infer the reason from timing. Requests the transcript does not show, such as Claude Code's own checks, can also use or refresh a cache.
- Encrypted thinking text, a split of a reasoning token total among several blocks, or time spent thinking without suitable timestamps.
- A command or poll that left no runtime record or identifiable launch or session details. Computed JavaScript arguments and missing timestamps can prevent a reliable match.
- The end of a background process whose completion was never saved, or the original size of truncated output when the source omitted it.
- Paths computed by an arbitrary script, write effects hidden by a missing or shortened result, and every filename in a commit when Git reported only totals. The trace does not run shell or Git commands or inspect the workspace.


## Notes

Each note includes its saved anchor and a top-level `offset_ms` for display. A resolved event note has an `event_id` from this export and uses the event's current offset. An unresolved event note has `orphaned: true` and uses its saved offset. Moment and period notes use the saved offset. The notes array is omitted from JSON exports with no notes. [Notes fields and anchor rules](trace-notes.md)
