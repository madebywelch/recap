# Trace JSON schema, version 1

`recap trace <session.jsonl> --format json` writes one JSON object to stdout. Its top-level fields are `schema` (the integer `1`), `header`, and `events` (an array). When present, session annotations appear in a top-level `notes` array. The trace object also backs the HTML timeline.

Field names are stable within this schema version. Readers should tolerate additional fields and event kinds.

Display clock and time zone settings affect HTML and text only. JSON stays at schema version 1 with UTC RFC 3339 timestamps.

## Header

| Field | Meaning |
| --- | --- |
| `tool` | `claude` or `codex`, detected from the records. |
| `session_id`, `cwd` | Session identifier and working directory when recorded. |
| `models` | Distinct model names in order of first appearance. |
| `start`, `duration_ms` | Earliest available record time in UTC (RFC 3339) and elapsed milliseconds through the last available record time. Both are `null` when timestamps are unavailable. |
| `turns` | Number of main-agent input events without the `injected` flag. |
| `tool_calls` | Counts by tool name, including calls whose results are missing. |
| `files_written`, `possible_files` | Distinct paths for recorded and possible writes, respectively. A path can appear in both counts. |
| `tokens` | Sums of reported per-call usage fields, with absent fields omitted. |
| `malformed_lines` | Number of nonblank lines skipped because they could not be decoded as a record with a type. Unknown record types may instead be represented as `other` or skipped. |
| `redacted` | Whether recap applied its secret redactor. Use `--no-redact` to disable it. |

## Events

Events are sorted by timestamp, then transcript order. Events with missing timestamps stay anchored to the preceding timestamped record for ordering. Each event has an `id` unique within the export, a `kind`, UTC `timestamp`, `offset_ms` from the start, an `agent`, the source `record_type`, and a one-line `summary`. Missing times are `null`. IDs such as `e12` identify events within one export. The agent is `main`, a recorded agent or thread ID, or `sidechain` when Claude Code marks a sidechain without an identifiable agent.

Each event also has a `source` object. Its `line` is the one-based physical JSONL line. Its `part` identifies the event within that line, such as `block:0` for the first content block or `usage` for usage from the same record. A derived write uses the source of its tool call. Optional `record_id` and `item_id` carry native identifiers such as a Claude Code record UUID or a Codex call ID, with secret patterns masked. The `fingerprint` is the first 128 bits of SHA-256 of the original line text with surrounding whitespace removed, in hex. An inferred session start has `line: 0` and `part: "inferred_start"`.

| Kind | Additional fields |
| --- | --- |
| `input`, `output` | `text` holds the message. `injected: true` marks system, developer, or harness input when identifiable. |
| `thinking` | `thinking` is `text`, `summary`, `encrypted`, or `empty`. The `text` field contains readable thinking or a summary if present. `tokens.reasoning` appears when the block itself reports a count. Ciphertext is omitted. |
| `tool` | `call` holds the invocation and any matched result. |
| `tool_result` | `text` holds a result that could not be paired, with its call ID when known. |
| `write` | `write` holds the path and available evidence of a disk write. |
| `usage` | `tokens` holds the reported usage for one model response. |
| `session_start`, `turn_start`, `turn_context`, `turn_end`, `compaction`, `other` | Structural records. `text` may include details from the source. A session start inferred from the earliest timestamp has `record_type: "inferred"`. |

`model` appears on events for which the model is available. `record_type` can include a source subtype, such as `response_item.reasoning`.

### Tool calls and writes

- `call` contains `name`, the original tool `id` when available, and `input` as text. `output` is present for a paired result, including an empty result. Structured input and output may be formatted as JSON strings. `result_at` and `duration_ms` use the available call and result timestamps. `error` is `true`, `false`, or `null` when the status is unavailable.
- `write` contains `tool`, `certainty`, `operation` when known, and `path` when available. Moves can include `from_path`. `call_id` is the source tool ID, and `call_event` points to the event containing the invocation.
- `recorded` identifies a Claude Code file-tool operation or a Codex patch. The event time uses the completion or result timestamp when available, otherwise it uses the call timestamp. A recorded failure suppresses the associated recorded write. An incomplete transcript can contain a call without a recorded outcome.
- A recorded write includes `content` or `diff` where the tool logged the changed text. `lines_added` and `lines_removed` are integers when derivable from the record and `null` otherwise. For example, a patch that only names a deleted file gives no removed-line count.
- `possible` flags a literal shell command that resembles a write. `content` contains the command, and line counts are `null`. This heuristic recognizes redirects, `tee`, `sed -i`, `mv`, `cp`, `rm`, `touch`, `truncate`, `install`, and `git apply`. It can miss writes through scripts, expansions, or unrecognized commands and can flag commands that did not write. It does not inspect the filesystem.

### Token usage

`tokens` can contain `input`, `output`, `cached`, `cache_write`, `reasoning`, and `total`. Absent counts are omitted, and a reported zero is retained. The values follow the source's accounting rules. For example, cached input can be included in the provider's input count. Adding the fields together is not a way to calculate a total.

Claude Code records usage on assistant messages. Repeated usage on blocks with the same message ID is counted once. Readable or redacted thinking blocks can be present, while ordinary Claude Code usage has no separate reasoning-token count. Codex can save readable reasoning, a summary, an encrypted block, or an empty block. Codex model-usage records can report reasoning tokens even when the thinking text is unavailable. Per-response usage takes precedence over mirrored `token_count` records, and repeated cumulative snapshots are counted once.

## Notes

Each note includes its saved anchor and a top-level `offset_ms` for display. A resolved event note has an `event_id` from this export and uses the event's current offset. An unresolved event note has `orphaned: true` and uses its saved offset. Moment and period notes use the saved offset. The notes array is omitted from JSON exports with no notes. [Notes fields and anchor rules](trace-notes.md)
