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

- `call` contains `name`, the original tool `id` when available, and `input` as text. `output` is present for a paired result, including an empty result. Structured input and output may be formatted as JSON strings. `result_at` and `duration_ms` use the available call and result timestamps. `error` is `true`, `false`, or `null` when the status is unavailable. A Claude Code result may provide `permission_decision` (`decision`, `source`, `reason_type`), `permission_mode`, and `sandboxed`. Unmatched results can carry the decision and settings on their event. Gemini CLI supplies the original `call.status` when available. A call duration requires both a scheduled and completed snapshot. A nonzero shell exit can set `error` even when the tool reports `status: "success"`. `call.more_files` gives the additional edit count reported by a Bash result.
- `write` contains `tool`, `certainty`, `operation` when known, and `path` when available. Moves can include `from_path`. `call_id` is the source tool ID, and `call_event` points to the event containing the invocation.
- `recorded` identifies a Claude Code file-tool operation, a recorded Bash edit, a Codex patch, or a Gemini CLI `write_file` or `replace` operation. The event time uses the completion or result timestamp when available, otherwise it uses the call timestamp. Claude Code Bash edit records supply path and diff evidence, including edits made before a command returned an error. For file tools and Codex patches, a recorded failure suppresses the associated recorded write. An incomplete transcript can contain a call without a recorded outcome.
- A recorded write includes `content` or `diff` where the tool logged the changed text. `lines_added` and `lines_removed` are integers when derivable from the record and `null` otherwise. For example, a patch that only names a deleted file gives no removed-line count.
- `possible` flags a literal shell command that resembles a write. `content` contains the command, and line counts are `null`. This heuristic recognizes redirects, `tee`, `sed -i`, `mv`, `cp`, `rm`, `touch`, `truncate`, `install`, and `git apply`. It can miss writes through scripts, expansions, or unrecognized commands and can flag commands that did not write. It does not inspect the filesystem.

### Token usage

`tokens` can contain `input`, `output`, `cached`, `cache_write`, `reasoning`, `tool`, and `total`. Absent counts are omitted, and a reported zero is retained. The values follow the source's accounting rules. For Claude Code the Context size lane adds `input`, `cached`, and `cache_write`. Codex and Gemini CLI `input` already include `cached`, so the lane uses `input` plus any recorded `cache_write`. Output and reasoning tokens are excluded from the lane. When a recorded model capacity is available, the page shows the percentage of that capacity used by the input.

Claude Code records usage on assistant messages. Repeated usage on blocks with the same agent and message ID is counted once, using the last reported counters. The older request ID can identify the response when the message ID is missing. `usage` on the primary response event carries the same counters as its standalone usage event. When the response has several visible parts, the trace prefers its text, then a tool call, then thinking. Codex can save readable reasoning, a summary, an encrypted block, or an empty block. Codex model-usage records can report reasoning tokens even when the thinking text is unavailable. Per-response usage takes precedence over mirrored `token_count` records, and repeated cumulative snapshots are counted once. When the file supplies a response ID on both records, that ID links the usage. For rollouts without shared IDs, the trace links usage to the preceding eligible response items for the same agent between usage and turn boundaries.

Gemini CLI usage comes from the final saved snapshot of each response message. `reasoning` comes from `thoughts` and `tool` from `toolUsePromptTokenCount` as stored in the transcript’s `tokens.tool`.

### Settings and timing

`settings` and `header.run_settings` can include `model`, `effort`, `git_branch`, and `cli_version`. Claude Code can also report `per_turn_effort`, `permission_mode`, `sandboxed`, and a `requested_model` that differs from the recorded model. When the response’s request reference matches an API request, its settings include any `max_tokens`, `request_effort`, and `context_management_edits` recorded in that request. The last field is true when the request has one or more edit rules and false for an explicitly empty list.

A Claude Code response can carry `stop_reason` and its readable `stop_label`. `thinking_duration_ms` and `tool_input_stream_ms` retain the CLI’s durations when available. A Codex event can carry `turn_id`, `root_turn_id`, and `model_context_window` in tokens. Its effective settings can include `approval_policy`, `approvals_reviewer`, `sandbox_policy`, and `permission_profile`. Policy values retain their recorded string or object shape.

Codex turn boundary events can have a `turn` object with the recorded `started_at` and `completed_at` times in UTC, `duration_ms`, and `time_to_first_token_ms` measured from turn start. The object can also contain `abort_reason` or a structured `terminal_error`. These values are separate from the event’s envelope time and from the duration measured between a tool call and a result. The `quota` event retains the first snapshot and subsequent changes when Codex provides them. Null fields inside a snapshot preserve the absence of a reported value.

Gemini CLI can report the model and `workspace_directories`. The trace shows explicit informational, warning, and error messages as notices. The transcript has no separate API stop-reason or request-timing fields. [Recording formats](gemini-cli.md)

## Notes

Each note includes its saved anchor and a top-level `offset_ms` for display. A resolved event note has an `event_id` from this export and uses the event's current offset. An unresolved event note has `orphaned: true` and uses its saved offset. Moment and period notes use the saved offset. The notes array is omitted from JSON exports with no notes. [Notes fields and anchor rules](trace-notes.md)
