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
recap note import session.jsonl downloaded-notes.json
```

Replace the transcript path with `--latest [--tool claude|codex|gemini]` to use a local session. For event notes, take the event ID from a current JSON trace of that session. Put `--` before positional text that starts with a hyphen. Times are measured from the start of the trace. Use integer milliseconds, seconds with an `s` suffix, or `minutes:seconds` with two digits for seconds. Seconds can have up to three decimal places. A period must end after it starts.

`add` requires text and one anchor. `edit` accepts new text, a new anchor, `--author`, and repeated `--tag` flags to replace the tag list. Use `--clear-tags` to empty the list. The default author is the OS user's display name or username, with `unknown` as a fallback. `import` merges a file in the notes file format, such as the **Download notes** file from a static trace page, into the session's notes file. The file's `tool` must match the session. Its `session_id` must match too, or be empty, which a page writes for a transcript without a session ID. Recap checks every note the way it checks the notes file. Notes whose `id` is already saved are skipped, so importing the same file twice is safe. A note with an empty `author`, as written in a browser, gets the default author. `import` prints how many notes it added and skipped, and an import that adds nothing leaves the file and its revision alone. `list` defaults to text. JSON lists include the revision and use the same shape as the served API responses below. Successful mutations print the note ID. Exit codes are 0 for success, 1 for transcript or storage errors, 2 for invalid commands or notes, 3 for unknown note IDs, and 4 for stale revisions or a busy notes file.

## Location and file format

The filename is `<tool>-<session-id>.json`. If the transcript lacks a session ID, recap uses a hash of its canonical path. Recap hashes IDs that cannot be used as filenames under its ASCII filename rules. The default directory depends on the platform.

| Platform | Directory |
| --- | --- |
| Linux | `~/.local/share/recap/notes`, or `$XDG_DATA_HOME/recap/notes` when that variable is an absolute path |
| macOS | `~/Library/Application Support/recap/notes` |
| Windows | `%APPDATA%\recap\notes` |

`RECAP_NOTES_DIR` overrides the directory. `--notes FILE` takes precedence and works on both `recap note` and `recap trace`. Use a location outside the Claude Code, Codex, and Gemini CLI storage directories and the transcript's directory tree. A file belongs to the session named by its `tool` and `session_id`.

The file contains `schema: 1`, an integer `revision`, `tool`, `session_id`, and a `notes` array. Each note has an `id`, `anchor`, `text`, `author`, `created_at`, and `updated_at`, plus optional `tags` (an array of strings). Timestamps are UTC RFC 3339. Recap preserves note text, including whitespace and line breaks. Review notes before sharing a file or export. Transcript redaction does not apply to notes.

A missing file starts at revision 0 with an empty list. Every successful write increments the revision. Recap locks the file while it compares revisions and publishes the new contents by renaming a temporary file in the same directory. CLI mutations base the write on the revision they read, or accept `--revision N` so callers can supply the revision they observed. On a stale write, list the notes and retry with the new revision. If a force-stopped process leaves a `<file>.lock` directory, remove it once all writers have stopped.

## Anchors and resolution

| Anchor `kind` | Stored fields |
| --- | --- |
| `event` | `source`, `event_kind`, and the event's original `offset_ms` (`null` for an untimed event) |
| `moment` | `offset_ms` |
| `period` | `offset_ms` and `end_ms` |

The event's source reference stores its physical JSONL line (one-based), the part of that record it came from, the optional native IDs, and a fingerprint of the original line text. A text run uses the index of its first content block. A derived write uses the tool call's record and part with a suffix based on its path and occurrence. Codex write paths under the recorded working directory use relative paths for this suffix so a later completion can report an absolute path without breaking the anchor. An inferred session start has a synthetic source with line 0. [Source field details](trace-json.md#events)

For Gemini CLI, the legacy JSON document uses logical positions: line 1 for the session header, then one position per message. JSONL uses the physical line of the surviving snapshot or the checkpoint holding the message. The fingerprint uses the session or message ID, so changing indentation, appending a new snapshot, or migrating to JSONL keeps an anchor if the event still exists. Parts identify the message, thought position, usage, or a specific tool call. A history rewind notice uses a fingerprint of the saved marker.

Recap first matches line, part, fingerprint, and event kind. If the record moved, recap accepts a unique match for the same part, fingerprint, and kind elsewhere. Native IDs are retained as evidence when inspecting anchors. Reclassified Codex setup, matched queue records and saved tool input keep their former source and kind as aliases on the event that now displays them. Grouped writes keep each file's source. If the source changed, went away, or cannot be identified uniquely after moving, the saved note stays in the file and exports with `orphaned: true` at its original offset. An untimed orphan has a null offset and appears at the end of the terminal timeline.

Each resolved note has a top-level `offset_ms` that gives its display time. A resolved event note also has the current export's `event_id`. The file stores the original anchor even when the event's export ID or offset changes.

## Notes on the trace page

The HTML page shows every note in three places. An event's notes sit under its row. A note on an addition folded into a **Context added** row shows under that addition while the row is open, and the closed row says how many notes it holds. Moment and period notes are their own rows at their time, with the kind **Note**, and a period note says how long it covers and can select that period again. The timeline gains a **Notes** lane, below the others, with a dot for an event or moment note and a bar for a period. Hover a mark to read its first line, or click it to jump to the note. The **Notes** tab beside **Files** lists every note with a text filter and filters for tag and author. Clicking a note scrolls to it, clearing only the filters that hide it, and highlights it briefly. An orphaned note stays at its recorded time with a line saying its event was not found.

Notes follow the page's filters. The kind chips include **Notes**, which shows the moment and period notes and the events that carry notes. **Failed only** and **Slower than** hide moment and period notes. A note on a row inside a folded group unfolds the group when you jump to it from the Notes tab or the Notes lane. Search matches note text, tags and authors. With a file chosen or a period selected, notes outside it hide like other rows.

To write a note, hover an event and choose **Add note**, use **Note this moment** beside the timeline cursor time, or select a period and choose **Note this period**. N writes a note on the focused event, or else on the selected period, or else at the cursor time when the timeline has focus. The editor opens in place. Tags are optional words separated by spaces. Ctrl or Cmd plus Enter saves. Esc cancels, and asks first if you typed something. Note text is plain text and keeps its line breaks.

A served page saves through `notes_api`. If someone else saved first, for example with `recap note add`, the page reloads the list, keeps what you typed, and saves again. If saving fails, the editor stays open with your text and says why.

A static page still shows the notes that were in the notes file when it was written, and lets you write new ones. New notes are kept in this browser's storage for that session and the page says so. Notes from the file are read only there. **Download notes** in the Notes tab saves a file in the notes file format. Run `recap note import` with it, or serve the page with `recap trace session.jsonl --serve` to save to the notes file directly. The page sends nothing anywhere except to the `notes_api` address of a served page.

## Serving a trace

```sh
recap trace session.jsonl --serve
recap trace --latest --tool codex --serve --port 8080
```

The server listens only on `127.0.0.1` and picks a free port by default. It prints the page URL, `http://127.0.0.1:PORT/TOKEN/`, with a new random token on each start. Stop it with Ctrl+C. Serve mode requires HTML and takes the place of writing an output file. The server keeps the event IDs from the trace it loaded on startup. Restart it to include transcript changes.

Every request uses the token in its path and the exact `127.0.0.1:PORT` Host. If a request sends an Origin header, it must be exactly `http://127.0.0.1:PORT`. The API is same-origin and sends no CORS headers. Responses disable caching and referrers. Keep the URL private.

### Requests and responses

The embedded JSON uses `notes` for the current resolved list, including an empty array. In serve mode it includes `notes_api: {"url": "/TOKEN/api/notes", "revision": 0}` with the actual path and current revision. In a static export the page can read `notes` and `notes_api` is absent.

Use the supplied `notes_api.url` for the collection and append `/` plus the URL-encoded note ID for an item. The only page route is `GET /TOKEN/`. Mutations use `Content-Type: application/json` and a single UTF-8 JSON object up to 1 MiB.

| Request | Body | Success |
| --- | --- | --- |
| `GET /TOKEN/api/notes` | None | 200 |
| `POST /TOKEN/api/notes` | `revision`, `anchor`, `text`, optional `tags` and `author` | 201 |
| `PATCH /TOKEN/api/notes/:id` | `revision` and at least one of `anchor`, `text`, `tags`, or `author` | 200 |
| `DELETE /TOKEN/api/notes/:id` | `{"revision": 2}` using the current revision | 200 |

Send an anchor object to add or move a note. The three kinds have these forms.

```json
{"kind":"event","event_id":"e12"}
{"kind":"moment","offset_ms":113500}
{"kind":"period","offset_ms":113000,"end_ms":125000}
```

Offsets are nonnegative integer milliseconds and every mutation supplies an integer revision. Send `tags: []` to clear tags. Omitted or null fields on PATCH leave the saved field alone. Text, authors, and individual tags must be nonblank strings. Render them as text in the page, for example with `textContent`.

Every successful API request returns the complete current list as `{"schema":1,"revision":3,"tool":"codex","session_id":"example","notes":[]}`, with the applicable revision and resolved notes. Use the new revision for the next mutation. An event note response contains its stored `anchor` and, if resolved, its current top-level `event_id`.

Errors return `{"error":"CODE","message":"Human-readable detail"}`. A stale write returns 409 and includes the current revision.

```json
{"error":"stale_revision","message":"stale notes revision: expected 2, current 3. List notes and retry","revision":3}
```

After a conflict, fetch the list again and reconcile the pending edit with the latest notes before retrying.

| Status | Error codes |
| --- | --- |
| 400 | `invalid_json` for invalid JSON, unknown fields, or wrong field types, `invalid_note` for invalid values or a missing revision |
| 403 | `forbidden` for a mismatched Host or Origin |
| 404 | `not_found` for an unknown route or missing token, `note_not_found` for an unknown note ID |
| 405 | `method_not_allowed`, with an `Allow` header |
| 409 | `stale_revision` |
| 413 | `too_large` |
| 415 | `content_type` |
| 500 | `notes_error` for a storage or rendering failure |
| 503 | `notes_busy` when another writer holds the lock |
