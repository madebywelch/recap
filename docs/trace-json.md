# Trace JSON schema, version 1

`recap trace <session> --format json` writes one JSON object to stdout. Its top-level fields are `schema` (the integer `1`), `header`, and `events` (an array). When present, session annotations appear in a top-level `notes` array. The trace object also backs the HTML timeline.

Field names are stable within this schema version. Readers should tolerate additional fields and event kinds.

Display clock and time zone settings affect HTML and text only. JSON stays at schema version 1 with UTC RFC 3339 timestamps.

## Header

| Field | Meaning |
| --- | --- |
| `tool` | `claude`, `codex` or `gemini`, detected from the records. |
| `session_id`, `cwd` | Session identifier and working directory when recorded. |
| `project_hash` | Gemini CLI project identifier, when recorded. |
| `models` | Distinct model names in order of first appearance. |
| `start`, `duration_ms` | Earliest available record time in UTC (RFC 3339) and elapsed milliseconds through the last available record time. Both are `null` when timestamps are unavailable. |
| `turns` | Number of main-agent input events without the `injected` flag. |
| `tool_calls` | Counts by tool name, including calls whose results are missing. |
| `files_written`, `possible_files` | Distinct paths for recorded and possible writes, respectively. A path can appear in both counts. |
| `tokens` | Sums of the reported usage for distinct model responses, with absent fields omitted. |
| `cost` | List-price estimates and responses that could not be priced. See Cost. |
| `records` | Object keyed by transcript record type. Every record contributes once to `shown`, `folded`, or `not_shown`. |
| `run_settings` | First recorded value for each available main-agent setting. See Settings and timing. |
| `blank_lines` | Number of blank physical lines, omitted when zero. |
| `malformed_lines` | Number of nonblank lines skipped because they could not be decoded as a record with a type. |
| `redacted` | Whether recap applied its secret redactor. Use `--no-redact` to disable it. |

A record is `shown` if it produces an event, even when the default display groups or filters that event. `folded` means it contributed to another event, such as a paired tool result, a repeated usage observation, or linked request settings. `not_shown` includes internal snapshots and bookkeeping the trace does not read. Add the three columns, `blank_lines`, and `malformed_lines` to get the physical line count for JSONL. For a legacy Gemini JSON document, count one session header plus one per message. Gemini snapshots and repeated tool results are folded into their events, and records removed from the effective history can be counted as not shown.

## Events

Events are sorted by timestamp, then transcript order. Events with missing timestamps stay anchored to the preceding timestamped record for ordering. Each event has an `id` unique within the export, a `kind`, UTC `timestamp`, `offset_ms` from the start, an `agent`, the source `record_type`, and a one-line `summary`. Missing times are `null`. IDs such as `e12` identify events within one export. The agent is `main`, a recorded agent or thread ID, or `sidechain` when Claude Code marks a sidechain without an identifiable agent.

Each event also has a `source` object. Its `line` is the one-based physical JSONL line. Its `part` identifies the event within that line, such as `block:0` for the first content block or `usage` for usage from the same record. A derived write uses the source of its tool call. Optional `record_id` and `item_id` carry native identifiers such as a Claude Code record UUID or a Codex call ID, with secret patterns masked. The `fingerprint` is the first 128 bits of SHA-256 of the original line text with surrounding whitespace removed, in hex. An inferred session start has `line: 0` and `part: "inferred_start"`. Gemini messages use a fingerprint of the native message ID and a physical JSONL line or logical JSON record number. [Gemini note anchors](trace-notes.md#anchors-and-resolution)

| Kind | Additional fields |
| --- | --- |
| `input`, `output` | `text` holds the message. `injected: true` marks system, developer, or harness input when identifiable. |
| `thinking` | `thinking` is `text`, `summary`, `encrypted`, or `empty`. The `text` field contains readable thinking or a summary if present. `tokens.reasoning` appears when the block reports a count or Claude Code saved a thinking token count on the message. `thinking_duration_ms` is the recorded duration when available. Ciphertext is omitted. |
| `tool` | `call` holds the invocation and any matched result. |
| `tool_result` | `text` holds a result that could not be paired, with its call ID when known. |
| `write` | `write` holds the path and available evidence of a disk write. |
| `usage` | `tokens` holds the reported usage for one model response. `response_event` links to its primary visible event when one can be matched. |
| `context` | A recorded addition to what the model was given to read. Consecutive additions from the same agent share a `group` equal to the first member’s event ID. `context_label` describes the addition. `text` contains recorded rendered text when `context_rendered` is true, and other saved details when available. |
| `queue` | A queue operation. `text` holds the message if present. |
| `settings` | `settings` holds changed values or request settings with no matching response. |
| `quota` | `quota` holds the recorded Codex quota snapshot. |
| `notice` | A session notice, such as a Codex error or Gemini CLI warning. |
| `session_start`, `turn_start`, `turn_context`, `turn_end`, `compaction`, `other` | Structural records. `other` has the summary `Unrecognized record` and its source type in `record_type`. `text` may include details from the source. A session start inferred from the earliest timestamp has `record_type: "inferred"`. |

`model` appears on events for which the model is available. `record_type` can include a source subtype, such as `response_item.reasoning`.

### Tool calls and writes

- `call` contains `name`, the original tool `id` when available, and `input` as text. `output` is present for a paired result, including an empty result. Structured input and output may be formatted as JSON strings. `result_at` and `duration_ms` use the available call and result timestamps. `error` is `true`, `false`, or `null` when the status is unavailable. A Claude Code result may provide `permission_decision` (`decision`, `source`, `reason_type`), `permission_mode`, and `sandboxed`. Unmatched results can carry the decision and settings on their event. Gemini CLI supplies the original `call.status` and the shell `call.exit_code` when available. A call duration requires both a scheduled and completed snapshot. A nonzero shell exit can set `error` even when the tool reports `status: "success"`. `call.more_files` gives the additional edit count reported by a Bash result.
- `write` contains `tool`, `certainty`, `operation` when known, and `path` when available. Moves can include `from_path`. `call_id` is the source tool ID, and `call_event` points to the event containing the invocation.
- `recorded` identifies a Claude Code file-tool operation, a recorded Bash edit, a Codex patch, or a Gemini CLI `write_file` or `replace` operation. The event time uses the completion or result timestamp when available, otherwise it uses the call timestamp. Claude Code Bash edit records supply path and diff evidence, including edits made before a command returned an error. For file tools and Codex patches, a recorded failure suppresses the associated recorded write. An incomplete transcript can contain a call without a recorded outcome.
- A recorded write includes `content` or `diff` where the tool logged the changed text. `lines_added` and `lines_removed` are integers when derivable from the record and `null` otherwise. For example, a patch that only names a deleted file gives no removed-line count.
- `possible` flags a literal shell command that resembles a write. `content` contains the command, and line counts are `null`. This heuristic recognizes redirects, `tee`, `sed -i`, `mv`, `cp`, `rm`, `touch`, `truncate`, `install`, and `git apply`. It can miss writes through scripts, expansions, or unrecognized commands and can flag commands that did not write. It does not inspect the filesystem.

### Token usage

`tokens` can contain `input`, `output`, `cached`, `cache_write`, `cache_write_short`, `cache_write_long`, `reasoning`, `tool`, and `total`. Absent counts are omitted, and a reported zero is retained. The values follow the source's accounting rules. For Claude Code the Context size lane adds `input`, `cached`, and `cache_write`. Codex `input` already includes cache reads and writes, so the lane uses `input`. Gemini CLI `input` includes cache reads and the lane uses it directly. The optional write-lifetime counts are included in `cache_write`. Header totals for each lifetime sum the counters explicitly reported for that lifetime. Output and reasoning tokens are excluded from the lane. When a recorded model capacity is available, the page shows the percentage of that capacity used by the input.

Claude Code records usage on assistant messages. Repeated usage on blocks with the same agent and message ID is counted once, using the last reported counters. The older request ID can identify the response when the message ID is missing. `usage` on the primary response event carries the same counters as its standalone usage event. When the response has several visible parts, the trace prefers its text, then a tool call, then thinking. Codex can save readable reasoning, a summary, an encrypted block, or an empty block. Codex model-usage records can report reasoning tokens even when the thinking text is unavailable. Per-response usage takes precedence over mirrored `token_count` records, and repeated cumulative snapshots are counted once. When the file supplies a response ID on both records, that ID links the usage. For rollouts without shared IDs, the trace links usage to the preceding eligible response items for the same agent between usage and turn boundaries.

Gemini CLI usage comes from the final saved snapshot of each response message. `reasoning` comes from `thoughts` and `tool` from `toolUsePromptTokenCount` as stored in the transcript’s `tokens.tool`.

### Cost

Monetary amounts are JSON numbers in USD. `header.cost.basis` labels them as estimates at list prices. The amounts use exact decimal arithmetic on the recorded billable tokens and the selected rates. This is an API list-price estimate for subscription sessions, too.

- A response's primary event gets `cost` with `input` (fresh input), `cache_read`, `cache_write` (both lifetimes combined), `output`, and `total`. Its `lines` list each charged part with `part` (`input`, `cache_read`, `cache_write_5m`, `cache_write_1h`, or `output`), billed `tokens`, `per_million` (the effective rate after date, tier, regional, and long-context adjustments, omitted when the list has none), and `amount`. A 1-hour cache write line appears only when the response recorded one. Gemini CLI has no cache write lines. `rate_notes` names the rate period when the model's rates change over time and can also explain rate adjustments or known omissions. Reasoning is included in output. See the [Gemini CLI cost mapping](gemini-cli.md#cost-estimates) for separate thinking and tool-use prompt counts. When Recap cannot link usage to a response, its usage event carries the cost. A standalone usage row and another tool call from the same response can have `response_event` pointing to the primary event.
- `header.cost` has the same five amounts summed over priced responses, `responses_priced`, `by_model` keyed by the recorded model, and `by_turn`. A turn entry has `event` pointing to the main user input and the amounts incurred by its responses. Recap uses recorded turn and root turn IDs when it can link them to a prompt, and otherwise uses the most recent main user input. An entry before the first prompt omits `event`. A turn with no priced responses omits the amounts.
- `price_list_date` identifies the applied price list. For a merged override, `base_price_list_date` identifies the shipped list used for other models. An unpriced response omits `cost` and can have a plain `cost_unavailable` message such as `no price for example-model`. The header's `unpriced` counts responses by message. The header omits amounts when no response was priced.
- `carried_cost` on an input, context addition, or tool result estimates what later responses spent reading that event. A paired result appears under its tool call. `kind` identifies the input kind, `tokens_added` is the estimated share of context growth, and `responses_read` counts later reads, including the first response that saw the addition. `priced_reads` counts reads with prices. `estimated_cost` is omitted if none could be priced.

For attribution, Recap subtracts the previous response's input and output from the next response's input. Positive growth is shared according to the bytes of recorded text added in between. Tool results use delivery order, and Codex runtime records for commands inside a tool are excluded because the tool's result is what the model sees. Each later response contributes its average cost per input token across fresh, cached, and written input. Inferences run separately per agent and end at a compaction, context shrink, or missing input count. Prompt edits, unrecorded input, and different token densities can affect the estimate. Carried costs cover only part of the session total.

A file selection sums each response linked to its writes once. Where command or patch runtime records have no link to a response, Recap can show the writes without a response cost.

#### Price lists

The [embedded list](../engine/trace_prices.json) gives the source URLs and date for the rates. Recap checks the exact model ID first, then a documented alias or the same model family with a dated snapshot suffix or Claude Code's `[1m]` selector. Broad aliases use the first-party defaults as of the list date. Gemini IDs require a listed rate or an explicit alias in the supplied table.

Use `recap trace session.jsonl --prices prices.json` or set `RECAP_PRICES`. The flag takes precedence. Use the embedded file as a template. Each model entry replaces all rates for that model, and new entries and aliases extend the table. Set `"replace": true` to use just the supplied table. The date and sources are required. Rates are positive USD per million tokens and can have up to six decimal places. `cache_write` is Anthropic's 5-minute or OpenAI's 30-minute rate, and `cache_write_long` is the respective 1-hour or 12-hour rate. Omit a write rate when the provider lists no charge category for it.

A model can give an optional `from` array, for example `"from": [{"date": "2026-12-01", "input": 4, "output": 20}]`. Each entry takes effect on its `date` and replaces the token rates it names. Omitted rates carry forward. Dates must be valid `YYYY-MM-DD` values in strictly increasing order. Use `"clear_long_context": true` on an entry if the published change removes a long-context premium. Recap uses the response timestamp in Pacific time, or the price list's date if the response has no timestamp. GPT-6.2 Ultrafast uses the same rule for its published promotional cutoff. The header's `price_list_date` continues to identify the price list.

The list includes published context and tier adjustments, which apply to the rates in effect for the response. Haiku 5.5 has a higher rate above 100,000 input tokens. Priced GPT-6 and GPT-5.6 models with long-context rates use them above 272,000 input tokens on each request. GPT-5.4 and GPT-5.5 use their provider's whole-session rule for Standard, Batch, and Flex. The thresholds include cache reads and writes. When available, Recap uses the recorded speed or service tier, including Codex Priority as Fast, and supported recorded inference regions. Unspecified tier uses Standard, and cache writes without a reported lifetime use the short rate.

The estimates exclude separate tool and service charges such as web search requests and unrecorded search content, file search and storage, containers or code execution, and Anthropic's auto-mode classifier or hosted services. The files generally lack the billing detail for account credits, subscription and contract terms, custom or third-party endpoint rates, and unrecorded tiers, regions, or cache lifetimes. A custom list can fill in historical changes missing from the shipped list and supply negotiated rates.

### Settings and timing

`settings` and `header.run_settings` can include `model`, `effort`, `git_branch`, and `cli_version`. Claude Code can also report `per_turn_effort`, `permission_mode`, `sandboxed`, and a `requested_model` that differs from the recorded model. When the response’s request reference matches an API request, its settings include any `max_tokens`, `request_effort`, and `context_management_edits` recorded in that request. The last field is true when the request has one or more edit rules and false for an explicitly empty list. Settings can also include `service_tier`, `speed`, and `inference_geo` when the source reports them.

A Claude Code response can carry `stop_reason` and its readable `stop_label`. `thinking_duration_ms` and `tool_input_stream_ms` retain the CLI’s durations when available. A Codex event can carry `turn_id`, `root_turn_id`, and `model_context_window` in tokens. Its effective settings can include `approval_policy`, `approvals_reviewer`, `sandbox_policy`, and `permission_profile`. Policy values retain their recorded string or object shape.

Codex turn boundary events can have a `turn` object with the recorded `started_at` and `completed_at` times in UTC, `duration_ms`, and `time_to_first_token_ms` measured from turn start. The object can also contain `abort_reason` or a structured `terminal_error`. These values are separate from the event’s envelope time and from the duration measured between a tool call and a result. The `quota` event retains the first snapshot and subsequent changes when Codex provides them. Null fields inside a snapshot preserve the absence of a reported value.

Gemini CLI can report the model and `workspace_directories`. The trace shows explicit informational, warning, and error messages as notices. The transcript has no separate API stop-reason or request-timing fields. [Recording formats](gemini-cli.md)

## Notes

Each note includes its saved anchor and a top-level `offset_ms` for display. A resolved event note has an `event_id` from this export and uses the event's current offset. An unresolved event note has `orphaned: true` and uses its saved offset. Moment and period notes use the saved offset. The notes array is omitted from JSON exports with no notes. [Notes fields and anchor rules](trace-notes.md)
