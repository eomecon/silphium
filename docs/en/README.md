# silphium

<p align="right">
  <a href="../README.zh-CN.md"><img alt="简体中文" src="https://img.shields.io/badge/%E7%AE%80%E4%BD%93%E4%B8%AD%E6%96%87-%E2%86%90-6e7781?style=flat-square"></a>
  <img alt="English" src="https://img.shields.io/badge/English-%E2%9C%93-2f81f7?style=flat-square">
</p>

[![go](https://img.shields.io/badge/go-1.27%2B-blue)](../../go.mod)
[![license](https://img.shields.io/github/license/eomecon/silphium)](../../LICENSE)

A single-user personal agent running on your machine: chat in the terminal, everything lands in SurrealDB, searchable and traceable.

> ⚠️ Not yet stable; features are still being filled in.

## Capabilities

- **Chat**: streaming output, multiple sessions, survives restarts; the context is compacted against a token budget, and the original words stay in the database
- **Memory**: each turn extracts candidates, a human confirms before adoption; pinned entries go into every prompt, the rest are recalled by full-text search; every entry traces back to its original turn
- **Tidy**: `/mem tidy` folds near-duplicate candidates into one (read-only by default); `stale-suggest` lists entries nobody uses
- **Tools**: the model calls `exec_task` in conversation, an external executor (heron) runs a subtask, confirmed once at dispatch
- **Sessions**: exit prints a resume command you can copy; `silphium sessions` lists them; a session untouched for 7 days is released at startup — original exported first, one summary and a few long-lived facts kept, the transcript replaced with placeholders
- **Observable**: `task_run` records the terminal state, `run_event` records events by sequence, `conversation_summary` records each compaction's range and focus

## Installing

### Prebuilt binaries (Linux / macOS / Windows)

```sh
curl -fsSL https://eomecon.com/silphium/install.sh | sh
```

The script picks the platform from `uname`, verifies SHA-256 against the release's
`checksums.txt`, and installs to `/usr/local/bin` (falling back to `~/.local/bin`).
Interactive runs offer a download source (GitHub or Gitee); piped input uses GitHub.
GitHub and Gitee hold the same code; the GitCode repository is a mirror.

On Windows, install from PowerShell:

```powershell
irm https://eomecon.com/silphium/install.ps1 | iex
```

It selects `windows_amd64` or `windows_arm64`, verifies SHA-256 against `checksums.txt`,
installs `silphium.exe` to `%USERPROFILE%\.local\bin` (override with
`SILPHIUM_INSTALL_DIR`), and adds that directory to your user `PATH`. In Git Bash you can
also run the `curl` command above.

Choose a source or a version:

```sh
curl -fsSL https://eomecon.com/silphium/install.sh | sh -s -- --repo gitee
curl -fsSL https://eomecon.com/silphium/install.sh | sh -s -- --repo gitcode
curl -fsSL https://eomecon.com/silphium/install.sh | sh -s -- v0.1.0
```

Environment variables: `SILPHIUM_INSTALL_DIR`, `SILPHIUM_VERSION`, `SILPHIUM_REPO`; the
PowerShell script also accepts `SILPHIUM_SOURCE` (`github`, `gitee` or `gitcode`).
`SILPHIUM_BASE_URL` points at a mirror (requires `SILPHIUM_VERSION`); the scripts only
know `silphium_<version>_<os>_<arch>.tar.gz` (`.zip` on Windows) and `checksums.txt`.

### From source

```sh
make build     # produces bin/silphium, which reports its version as dev
```

On Windows, build with `go build -o bin\silphium.exe .\cmd\silphium` (or `make build` under Git Bash) and run `bin\silphium.exe`. Service management, PID locks, auto-installing SurrealDB (Windows amd64), `exec_task` and `silphium update` are supported; `silphium gateway reload` restarts the Gateway because Windows has no SIGHUP.

## Dependencies

- Go 1.27
- SurrealDB 4.0 (`make db` finds an existing surreal or installs one)

## Getting Started

```sh
make db        # start the database in foreground, data in var/data/silphium.db
make schema    # apply schema/*.surql in order, idempotent
make build
./bin/silphium doctor
./bin/silphium chat
```

Type a line and press Enter to send in `chat`, `/exit` to quit. Resume the last session next time:

```sh
./bin/silphium chat --resume
```

`chat` picks its interface from the environment: with both stdin and stdout on a real terminal it
starts the TUI — inline mode, each finished turn is written into the terminal's own scrollback
(scrollable, copyable, searchable) and only the status row, the stream tail and the input box are
redrawn; Enter sends, Ctrl+J inserts a newline, Ctrl+C interrupts the running turn (press twice to
quit). When either side is not a terminal (a pipe, a redirect, CI) it falls back to line mode, one
line per turn; `--plain` forces line mode even on a terminal.

```sh
./bin/silphium chat            # TUI on a terminal, line mode through a pipe
./bin/silphium chat --resume   # resume the last session
./bin/silphium chat --plain    # force line mode
```

Connection parameters via flags or environment variables (`--endpoint`, `--user`, `--pass`, `--ns`, `--db`,
corresponding to `SILPHIUM_ENDPOINT`, `SILPHIUM_USER`, `SILPHIUM_PASS`, `SILPHIUM_NAMESPACE`,
`SILPHIUM_DATABASE`). Defaults to local `ws://127.0.0.1:20180`, ns `silphium`, db `main`.

`chat` uses the model by default (OpenAI-compatible endpoint):

```sh
SILPHIUM_BASE_URL=http://127.0.0.1:20188/v1   # default (local Silphium Gateway)
SILPHIUM_MODEL=provider/model                 # required unless gateway.default_model is set
SILPHIUM_API_KEY=                             # optional, sends Bearer if set
SILPHIUM_TIMEOUT=120s
SILPHIUM_MAX_TURNS=20                         # turn-count cap used when compaction degrades
SILPHIUM_CONTEXT_BUDGET=8000                  # history token budget; compaction above it
SILPHIUM_EXTRACT_MODEL=deepseek-v4.1-flash    # small model for extraction and summaries
SILPHIUM_EXEC_ROOT=/path/to/project          # directory scope for exec_task, defaults to cwd
SILPHIUM_PRUNE_AFTER=168h                     # release sessions idle this long at startup; 0 disables
```

Configure model providers in `~/.silphium/config.toml` (or with `silphium gateway providers set`):

```toml
[gateway]
  default_model = "deepseek/deepseek-chat"

[[gateway.providers]]
  name = "deepseek"
  base_url = "https://api.deepseek.com/v1"
  api_key = "sk-..."
  api_type = "openai"        # openai (default) or anthropic
  models = ["deepseek-chat"]
```

Requests choose a provider explicitly: an exact match in `models`, or `<provider>/<model>` (the prefix is stripped before forwarding). A single provider with no `models` list accepts any model. Unknown models return an error; there is no automatic routing or fallback.

```sh
silphium gateway providers set deepseek \
  --base-url https://api.deepseek.com/v1 --api-key sk-... --models deepseek-chat
silphium gateway providers list
silphium gateway reload   # apply to a running Gateway
```

Use `./bin/silphium chat --echo` to echo input back without calling the model, for debugging; it
always runs in line mode.

## Sessions

`--resume` continues the most recently active session; `--session <id>` (full id or a unique prefix)
opens a specific one. On exit the terminal keeps two lines:

```
会话 session:abc123「docs 分层与 Makefile」· 12 轮
续这次会话：silphium chat --session session:abc123
```

The second line is meant to be copied. A session's title is the first 40 display columns of its first
user message; a session nobody spoke in is deleted on exit.

`silphium sessions` (or `/sessions` inside a conversation) lists recent sessions with turn count,
last activity and status.

A session idle for longer than `SILPHIUM_PRUNE_AFTER` (default 168h, `0` disables) that was never
archived is released at startup:

1. the transcript is exported to `var/archive/<id>.jsonl.gz` (JSONL: `seq/role/content/created_at`)
2. the model writes one session summary (stored in `session.archived_summary`) and at most three
   long-lived facts (into memory, tagged `archived-session`, confirmed or dropped through `/memo` as usual)
3. turn bodies become `[已释放 2026-12-13，原 1234 字]` and the session is marked archived

**Turn rows are not deleted**: `memory.source_turn`, `conversation_summary` and `/history` all refer to
turns by seq, and removing rows would leave dangling references. An archived session still opens with
`--session`, and `/history` shows the placeholder instead of failing.

Manual runs: `silphium prune` (dry-run by default), `silphium prune --apply`, `--older-than 24h`,
`--no-summary` to skip the model call.

## Memory

After each complete turn, a small model extracts memory candidates in the background without blocking the next input. Confirmation via slash commands:

```sh
/memo                       # list candidates (number, scope, type, source)
/adopt 2                    # adopt candidate #2; similar old entries become stale
/drop 2                     # discard candidate #2
/mem                        # list adopted memories
/mem --search punctuation   # full-text search adopted memories with source
/mem show <id>              # details and use count
/mem edit <id> <new text>   # rewrite; old row goes stale, pin carries over
/mem merge <id> <id> <text> # merge several into one by hand
/mem forget <id>            # soft delete, restorable
/mem restore <id>           # undo a soft delete
/mem pin <id>               # always-on: every prompt, no search needed
/mem unpin <id>             # drop the always-on flag
/mem stale-suggest          # entries unused for 30 days
/mem tidy                   # near-duplicate clusters (report only)
/mem tidy --apply           # actually merge; one candidate per cluster, old rows go stale
```

Only `adopted` memories are injected as background into the next turn, annotated with source session and turn; candidates never enter context. `pinned` entries are in every prompt, and when they overflow the budget the skipped ones are listed one by one, never silently dropped.

## Context Compaction

When the history exceeds `SILPHIUM_CONTEXT_BUDGET` (8000 tokens by default, estimated at 3
characters per token) it is compacted: old tool output is first replaced with a one-line stub
(no model call), which is often enough; otherwise the middle segment goes to the small model,
which writes an eight-section summary (current task / done / current state / open items / key
decisions / errors and fixes / user corrections / unverified assumptions) and rolls it forward
with the previous version.

- The cut point only ever lands on user or assistant messages, never inside a tool result
- The original words stay in the `turn` table; compaction only changes what is sent
- Failures degrade: retry on the main model, then a fallback summary, then turn-count
  truncation. No rung interrupts the conversation
- Manual compaction: `/compact`, optionally with a focus (`/compact focus on the auth refactor`);
  the focus is stored with the summary
- To read the originals: `/history [n]` lists the last n turns (default 10) and marks the ranges
  already covered by a summary; on the model side the matching tool is `search_turns`

`SILPHIUM_COMPACT_DEBUG=1` prints each compaction's range, cut point and token estimate.

## Tools

The model can call `exec_task` in conversation, heron runs a subtask. At dispatch, the terminal shows instruction, workdir, max_steps, and asks once `Execute this task? [y/N/reason]`. After approval, heron runs the whole task in yolo mode without per-command confirmation; refusal skips heron and feeds the reason back as a tool result, the whole turn does not fail.

`--yes` skips dispatch confirmation.

## Status

M0–M8 are done: skeleton, model integration, memory extraction and CRUD, the always-on
channel, tidy/merge, context compaction, the `search_turns` tool, pre-compaction extraction,
the TUI (inline mode + layout flip + command completion + IME cursor fix), and the session
lifecycle (restore by id, list, 7-day auto-recycle).

When the model errors or Ctrl-C interrupts, the half-finished reply already on screen is stored as interrupted (`turn.interrupted`):
kept in the database for inspection but does not enter the next turn's context, not treated as a complete answer.
Ctrl-C exits with 130 and suggests `--resume` to continue the session.

Design and future milestones in `docs/plan.md`; memory and compaction trade-offs in `docs/memory-redesign.md`.

## License

MIT
