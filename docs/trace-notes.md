# Trace notes

Notes attach to a session event, a moment, or a period. Recap stores them in a separate JSON file and never changes the transcript. Notes appear in terminal and JSON traces and are included in the HTML page data.

## Commands

```sh
recap note add session.jsonl --event e12 --tag review "Check this tool result"
recap note add session.jsonl --at 1:53.5 "The approach changes here"
recap note add session.jsonl --range 113s-2:05 "Investigate this interval"
recap note list session.jsonl --format json
recap note edit session.jsonl NOTE_ID --author "Automated check" "Updated text"
recap note rm session.jsonl NOTE_ID
```

Replace the transcript path with `--latest [--tool claude|codex]` to use a local session. For event notes, take the event ID from a current JSON trace of that session. Put `--` before positional text that starts with a hyphen. Times are measured from the start of the trace. Use integer milliseconds, seconds with an `s` suffix, or `minutes:seconds` with two digits for seconds. Seconds can have up to three decimal places. A period must end after it starts.

`add` requires text and one anchor. `edit` accepts new text, a new anchor, `--author`, and repeated `--tag` flags to replace the tag list. Use `--clear-tags` to empty the list. The default author is the OS user's display name or username, with `unknown` as a fallback. `list` defaults to text. JSON lists include the revision and use the same shape as the served API responses below. Successful mutations print the note ID. Exit codes are 0 for success, 1 for transcript or storage errors, 2 for invalid commands or notes, 3 for unknown note IDs, and 4 for stale revisions or a busy notes file.

## Location and file format

The filename is `<tool>-<session-id>.json`. If the transcript lacks a session ID, recap uses a hash of its canonical path. Recap hashes IDs that cannot be used as filenames under its ASCII filename rules. The default directories are:

| Platform | Directory |
| --- | --- |
| Linux | `~/.local/share/recap/notes`, or `$XDG_DATA_HOME/recap/notes` when that variable is an absolute path |
| macOS | `~/Library/Application Support/recap/notes` |
| Windows | `%APPDATA%\recap\notes` |

`RECAP_NOTES_DIR` overrides the directory. `--notes FILE` takes precedence and works on both `recap note` and `recap trace`. Use a location outside `~/.claude`, `~/.codex`, and the transcript's directory tree. A file belongs to the session named by its `tool` and `session_id`.

The file contains `schema: 1`, an integer `revision`, `tool`, `session_id`, and a `notes` array. Each note has an `id`, `anchor`, `text`, `author`, `created_at`, and `updated_at`, plus optional `tags` (an array of strings). Timestamps are UTC RFC 3339. Recap preserves note text, including whitespace and line breaks. Review notes before sharing a file or export. Transcript redaction does not apply to notes.

A missing file starts at revision 0 with an empty list. Every successful write increments the revision. Recap locks the file while it compares revisions and publishes the new contents by renaming a temporary file in the same directory. CLI mutations base the write on the revision they read, or accept `--revision N` so callers can supply the revision they observed. On a stale write, list the notes and retry with the new revision. If a force-stopped process leaves a `<file>.lock` directory, remove it once all writers have stopped.

## Anchors and resolution

| Anchor `kind` | Stored fields |
| --- | --- |
| `event` | `source`, `event_kind`, and the event's original `offset_ms` (`null` for an untimed event) |
| `moment` | `offset_ms` |
| `period` | `offset_ms` and `end_ms` |

The event's source reference stores its physical JSONL line (one-based), the part of that record it came from, the optional native IDs, and a fingerprint of the original line text. A text run uses the index of its first content block. A derived write uses the tool call's record and part with a suffix based on its path and occurrence. An inferred session start has a synthetic source with line 0. [Source field details](trace-json.md#events)

Recap first matches line, part, fingerprint, and event kind. If the record moved, recap accepts a unique match for the same part, fingerprint, and kind elsewhere. Native IDs are retained as evidence when inspecting anchors. If the source changed, went away, or cannot be identified uniquely after moving, the saved note stays in the file and exports with `orphaned: true` at its original offset. An untimed orphan has a null offset and appears at the end of the terminal timeline.

Each resolved note has a top-level `offset_ms` that gives its display time. A resolved event note also has the current export's `event_id`. The file stores the original anchor even when the event's export ID or offset changes.
