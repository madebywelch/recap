# Gemini CLI session files

Recap's reference is Gemini CLI v0.71.1, commit [7059de513d5987eba0f3a89932ff5cb8d66aa8f0](https://github.com/google-gemini/gemini-cli/tree/7059de513d5987eba0f3a89932ff5cb8d66aa8f0). The release was run with a loopback Google API stand-in and a dummy key. The saved session contained a user prompt, a thought, a failed shell command, a file write and edit, a file read, and a final reply.

## Location

| Platform | Usual session directory |
| --- | --- |
| macOS | `/Users/<user>/.gemini/tmp/<project>/chats/` |
| Linux | `/home/<user>/.gemini/tmp/<project>/chats/` |
| Windows | `%USERPROFILE%\.gemini\tmp\<project>\chats\` |

The paths are relative to the user's actual home. `GEMINI_CLI_HOME` replaces that home, so the CLI still appends `.gemini/tmp`. The macOS Seatbelt sandbox uses `~/.cache/.gemini/tmp` under `SANDBOX=sandbox-exec`. Current project directory names are unique short IDs based on the root directory's basename, registered in `projects.json` and marked with a `.project_root` file. Older versions used a SHA-256 hash directory. The recorder's `projectHash` is still a hash, independent of the directory name. Main transcripts are named `session-<date>-<short-id>.jsonl` or `.json`. Subagent recordings are nested under the parent session ID in `chats/`. [Storage](https://github.com/google-gemini/gemini-cli/blob/7059de513d5987eba0f3a89932ff5cb8d66aa8f0/packages/core/src/config/storage.ts) · [Project registry](https://github.com/google-gemini/gemini-cli/blob/7059de513d5987eba0f3a89932ff5cb8d66aa8f0/packages/core/src/config/projectRegistry.ts)

## Recording shapes

- The session header holds `sessionId`, `projectHash`, `startTime` and `lastUpdated`. It can also have a summary, workspace `directories`, a main or subagent `kind`, and an internal memory scratchpad.
- Messages have a durable `id`, an ISO timestamp, `type` (`user`, `gemini`, `info`, `warning` or `error`), `content`, and optional `displayContent`. Content can be a string or Gemini API parts containing text, attachments or function responses. The recorder uses `user` for some injected context and tool response messages too.
- A `gemini` message can carry the model name, timestamped thought summaries with a subject and description, and a `tokens` object. Its `input` includes `cached` tokens. `output`, `thoughts`, `tool` and `total` are the API's candidate, thinking, tool-use prompt and total counts. Older records may omit thinking and tool counts.
- `toolCalls` records a call ID, name, arguments, status, timestamp, and optional result parts and display output. Write and edit tools can save a unified diff and original and new file contents in `resultDisplay`. Recent logs can preserve both the scheduled and completed snapshots of a call. The completed snapshot replaces the timestamp, so a legacy file that only preserves that snapshot cannot give elapsed time. [Types](https://github.com/google-gemini/gemini-cli/blob/7059de513d5987eba0f3a89932ff5cb8d66aa8f0/packages/core/src/services/chatRecordingTypes.ts) · [Recording calls](https://github.com/google-gemini/gemini-cli/blob/7059de513d5987eba0f3a89932ff5cb8d66aa8f0/packages/core/src/core/geminiChat.ts)

## Versions and resume

There is no session schema number in the file. Legacy `.json` has one object containing the header and `messages` array. Current `.jsonl` starts with metadata and appends messages, later snapshots of messages with the same ID, `$set` metadata updates, `$patch` edits or removals or reordering, and `$rewindTo` markers. A JSONL header can also contain an initial message array. A legacy JSONL checkpoint can replace that history via `$set.messages`. On resume the CLI continues the same session ID and appends to the same JSONL file. A legacy JSON session is copied into JSONL when resumed.

The CLI can compact model history and update the saved history with patches. Its separate file checkpoints and Git snapshots live in the project's `checkpoints/` area. The CLI also keeps a separate `logs.json` for input history and stores manually tagged chat checkpoints separately. Neither is a transcript input to Recap. The session transcript alone cannot restore or recover omitted messages or file contents. The recorder also limits retained tool output in some history updates. Saved thoughts are summaries, and the transcript has no dedicated fields for API finish reasons, request timing or most run settings. Explicit warning and error messages and recorded workspace directories are available when present. [Recorder and replay](https://github.com/google-gemini/gemini-cli/blob/7059de513d5987eba0f3a89932ff5cb8d66aa8f0/packages/core/src/services/chatRecordingService.ts) · [Checkpointing](https://github.com/google-gemini/gemini-cli/blob/7059de513d5987eba0f3a89932ff5cb8d66aa8f0/docs/cli/checkpointing.md)

## Daily brief

Use `recap --raw --tool gemini` to inspect scored Gemini CLI exchanges without inference. Recap scans main transcripts and prefers the JSONL copy when both copies of a migrated session are present. It keeps the recorded session ID and uses the adjacent `.project_root` marker for the working directory when available.

## Trace

Use `recap trace --latest --tool gemini` or pass a session path. The trace shows the effective history after replaying updates, warnings and errors, usage once per response, and file diffs when the CLI saved them. Pass a nested subagent session directly to inspect it. [Trace schema](trace-json.md) · [Notes](trace-notes.md)

The working directory comes from the project's `.project_root` marker when a session is in its usual `chats` directory or a subagent directory under it. Otherwise Recap uses the first entry in the earliest nonempty workspace directory list saved in the header or a metadata update.

### Cost estimates

Recap uses Google's published Standard Gemini Developer API rates for text sessions. The CLI saves aggregate token counts without the breakdown needed to apply separate audio rates. Prices reflect the table's date, including any published promotion. Gemini model IDs without a listed rate stay unpriced, including retired IDs such as `gemini-3-pro-preview`. [Google pricing](https://ai.google.dev/gemini-api/docs/pricing) · [Model retirements](https://ai.google.dev/gemini-api/docs/deprecations)

- Fresh input is `tokens.input` minus `tokens.cached`. Cached tokens use the cache read rate. Gemini CLI records no cache writes, so the response table has no cache write row. [Usage metadata](https://ai.google.dev/api/generate-content) · [Implicit caching](https://ai.google.dev/gemini-api/docs/caching#implicit-caching)
- Billed output adds `tokens.thoughts` to `tokens.output`. The API reports thinking separately from response candidates and Google charges both at the output rate. [Usage metadata](https://ai.google.dev/api/generate-content) · [Google pricing](https://ai.google.dev/gemini-api/docs/pricing)
- The API counts `tokens.tool` separately from `tokens.input`. Google documents charges for individual hosted tools, including an input charge for tool retrieval, and the CLI saves only one aggregate tool-use prompt count. Recap leaves that count unpriced and flags the omission on the response. Separate hosted tool and cache storage charges are also excluded. [Usage metadata](https://ai.google.dev/api/generate-content) · [Pricing for tools](https://ai.google.dev/gemini-api/docs/pricing#pricing-for-tools)
- For Gemini 2.5 Pro and Gemini 3.1 Pro Preview, including the Custom Tools endpoint, the higher input, cache read and output rates apply per response above 200,000 recorded prompt tokens. The threshold uses `tokens.input`, including cached tokens. Google describes this tier by prompt length and documents tool-use prompts as a separate count. [Gemini 2.5 Pro rates](https://ai.google.dev/gemini-api/docs/pricing#gemini-2.5-pro) · [Gemini 3.1 Pro Preview rates](https://ai.google.dev/gemini-api/docs/pricing#gemini-3.1-pro-preview)

## Inference

`recap --inference gemini` pipes the selected exchanges and prompt into `gemini --output-format text`. Piped stdin selects headless mode, and Gemini CLI uses its existing auth and model settings. Automatic selection tries Claude Code, Codex and Pi first. [Gemini CLI headless mode](https://github.com/google-gemini/gemini-cli/blob/7059de513d5987eba0f3a89932ff5cb8d66aa8f0/docs/cli/headless.md)
