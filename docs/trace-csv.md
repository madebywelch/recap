# Trace CSV

Run `recap trace SESSION --format csv` to export one data row per JSON event in timeline order. The first row is the fixed header below. Values use standard CSV quoting. Newlines inside fields such as `files` remain inside a quoted cell. An unavailable or inapplicable value is empty. Numeric zero remains `0`. [Event and source fields](trace-json.md)

| Column | Meaning |
| --- | --- |
| `id` | Event ID in this export. |
| `parent` | The tool that ran a command or patch, caused a file change, or reported a commit. |
| `response` | Primary model response event ID. |
| `elapsed_ms` | Milliseconds from session start. |
| `time` | UTC RFC 3339 event timestamp. |
| `kind` | Event kind. |
| `tool` | Tool name when applicable. |
| `summary` | Plain-language event summary. |
| `status` | `ok`, `failed`, `running`, or `unknown` for a tool or command. |
| `exit_code` | Recorded numeric exit code. |
| `duration_ms` | Tool or command wait time, or thinking duration when recorded. |
| `tokens_read` | Total response input across fresh input, cache reads and writes. Standalone usage rows repeat their linked response's counters. |
| `tokens_written` | Reported output tokens. |
| `cost` | Estimated response cost in USD, without a currency symbol. |
| `files` | File paths from the event or its commands, one per line when several are available. |
| `lines_added` | Recorded number of lines added by a file change or commit. |
| `lines_removed` | Recorded number of lines removed by a file change or commit. |
| `pictures` | Pictures on the event, one per line, as media type, bytes and size, such as `image/png 38625 bytes 2880x1800`. The size is the original when the CLI scaled the picture down. |
