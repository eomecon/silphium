# silphium

<p align="right">
  <a href="README.zh-CN.md">简体中文</a> | <strong>English</strong>
</p>

[![go](https://img.shields.io/badge/go-1.27%2B-blue)](go.mod)
[![license](https://img.shields.io/github/license/eomecon/silphium)](LICENSE)

A single-user personal agent on your machine: chat in the terminal, content lands in SurrealDB, searchable and traceable.

> ⚠️ This project has not yet reached a stable release; features are still being refined.

## Capabilities

- **Chat**: streaming output, multi-session, survives restarts; context auto-compresses by token budget, original words outside the summary stay in the database
- **Memory**: candidates extracted each turn, confirmed by human before entry; resident entries injected every turn, others recalled by full-text search; each traceable to the original turn
- **Tidy**: `/mem tidy` merges near-duplicate candidates into one (default: preview only), `stale-suggest` lists long-unused entries
- **Tools**: model calls `exec_task` in chat, executed by an external executor (heron) as a subtask, confirmed once at dispatch
- **Sessions**: on exit, gives a copyable resume command; `silphium sessions` lists recent sessions; sessions untouched for 7 days auto-recycle on startup—export original text first, then keep a summary and a few long-term candidates, replace body with placeholder
- **Observable**: `task_run` records execution final state, `run_event` records event stream by seq, `conversation_summary` records each compression's range and focus

## Install

### Pre-built binaries (Linux / macOS)

```sh
curl -fsSL https://eomecon.com/silphium/install.sh | sh
```

The script selects platform by `uname`, downloads `checksums.txt` from the same directory to verify SHA-256, installs to `/usr/local/bin` (falls back to `~/.local/bin` if not writable). Interactive runs prompt for download source (GitHub or Gitee); piped input defaults to GitHub. GitHub and Gitee repos are from the same source; GitCode is a mirror of the same code.

Specify download source or version:

```sh
curl -fsSL https://eomecon.com/silphium/install.sh | sh -s -- --repo gitee
curl -fsSL https://eomecon.com/silphium/install.sh | sh -s -- --repo gitcode
curl -fsSL https://eomecon.com/silphium/install.sh | sh -s -- v0.1.0
```

Environment variables: `SILPHIUM_INSTALL_DIR`, `SILPHIUM_VERSION`, `SILPHIUM_REPO`. `SILPHIUM_BASE_URL` can point to a mirror (must also provide `SILPHIUM_VERSION`); the script only recognizes `silphium_<version>_<os>_<arch>.tar.gz` and `checksums.txt` filenames.

### From source

```sh
make build     # produces bin/silphium, version prints as dev
```

### New machine: one command

After installing the binary, run:

```sh
silphium setup
```

It writes `~/.silphium/config.toml` with defaults, installs SurrealDB if missing, starts the DB, applies the schema, starts the Gateway, and points Claude Code / Codex / opencode / Qoder CN config files at the Gateway. It is idempotent — safe to re-run. Use `--agent claude`, `--agent codex`, `--agent opencode` or `--agent qodercn` (repeatable, also comma-separated) to configure only the named agents, or `--no-agents` to skip editing agent configs.

To share one machine's Gateway across several computers:

```sh
# Server: Gateway listens on all interfaces (local agents still use 127.0.0.1);
# restarts an already-running Gateway so the new listener takes effect
silphium setup --gateway-host 0.0.0.0 --gateway-token <token>

# Client: agents and chat use the remote Gateway; no local Gateway is started
silphium setup --gateway http://192.168.1.10:20188 --gateway-token <token>

# Client: go back to the local Gateway
silphium setup --gateway http://127.0.0.1:20188
```

`--gateway` persists `gateway.url` in `~/.silphium/config.toml`; `silphium chat` probes that address when `SILPHIUM_BASE_URL` is unset.

`--gateway-token` persists `gateway.token` (use the same value on server and clients; at least 8 characters; pass an explicit empty string to clear). When a token is configured, every API request except `/health` must send it via `X-Silphium-Token`, `Authorization: Bearer`, or `x-api-key`; the Gateway strips that credential before forwarding upstream. `silphium setup` also writes the token into Claude Code (`ANTHROPIC_AUTH_TOKEN`), Codex (`experimental_bearer_token`), opencode/Qoder CN (`apiKey`), and `silphium chat`. `/stats` and `/ui` remain local-loopback only. Without a token the Gateway stays unauthenticated for backward compatibility, and prints a warning when bound to a non-loopback address — set a token when sharing. `~/.silphium/config.toml` is written with mode `0600`.

## Dependencies

- Go 1.27
- SurrealDB 4.0 (`make db` finds existing surreal, installs one if not found)

## Run

```sh
make db        # start database in foreground, data in var/data/silphium.db
make schema    # apply schema/*.surql by number, idempotent
make build
./bin/silphium doctor
./bin/silphium chat
```

In `chat`, press Enter to send, `/exit` to quit. Resume the last session next time:

```sh
./bin/silphium chat --resume
```

`chat` auto-selects interface by environment: when both stdin and stdout are real terminals, enters TUI—inline mode. The line you send is printed to terminal scrollback the moment you press Enter, and the answer follows when the turn settles (scrollable, copyable, searchable); only the status line, streaming tail, and input box redraw. Enter sends, Ctrl+J inserts a newline (continuation lines align with the first), Ctrl+C interrupts the current turn (press twice to exit). When either side is not a terminal (pipe, redirect, CI), uses line mode, one line per answer; `--plain` forces line mode even on real terminals. While work is in flight the status line leads with a rotating half-disc icon; it stops when idle.

```sh
./bin/silphium chat            # real terminal enters TUI, pipe uses line mode
./bin/silphium chat --resume   # resume most recent session
./bin/silphium chat --plain    # force line mode
```

Connection parameters via flags or environment variables (`--endpoint`, `--user`, `--pass`, `--ns`, `--db`, corresponding to `SILPHIUM_ENDPOINT`, `SILPHIUM_USER`, `SILPHIUM_PASS`, `SILPHIUM_NAMESPACE`, `SILPHIUM_DATABASE`). Defaults to local `ws://127.0.0.1:20180`, ns `silphium`, db `main`.

`chat` defaults to model (OpenAI-compatible interface):

```sh
SILPHIUM_BASE_URL=http://127.0.0.1:10178/v1   # default
SILPHIUM_MODEL=xylem-auto-1.1                 # default, recommend using xylem to manage multiple models
SILPHIUM_API_KEY=                             # optional, sends Bearer if present
SILPHIUM_TIMEOUT=120s
SILPHIUM_MAX_TURNS=20                         # turn limit (used when compression fallback)
SILPHIUM_CONTEXT_BUDGET=8000                  # history token budget, auto-compress when exceeded
SILPHIUM_EXTRACT_MODEL=deepseek-v4.1-flash    # small model for memory extraction and summary
SILPHIUM_EXEC_ROOT=/path/to/project          # directory scope for exec_task, defaults to current directory
SILPHIUM_PRUNE_AFTER=168h                     # sessions untouched for this long auto-recycle on startup, 0 disables
```

For model management, recommend [xylem](https://eomecon.com/en/projects/xylem/) (unified local multi-client access layer).

Use `./bin/silphium chat --echo` when not connecting to model, only debugging input/output; it echoes input as-is (uses line mode).

## Service Management

Silphium provides service management commands for DB and Gateway:

```sh
# Database service
silphium db start      # start SurrealDB (auto-starts if needed)
silphium db stop       # stop database
silphium db status     # check status
silphium db restart    # restart database
silphium db reload     # reload configuration (graceful restart)
silphium db schema     # apply embedded schema migrations

# Gateway service (API proxy with compression)
silphium gateway start # start gateway (auto-starts DB if needed)
silphium gateway stop  # stop gateway
silphium gateway status # check status
silphium gateway restart # restart gateway
silphium gateway reload # reload configuration

# One-off listener override (persist via config.toml or setup --gateway-host)
silphium gateway restart --host 0.0.0.0 --port 20188
```

**Gateway** provides an OpenAI-compatible API proxy on port 20188 with tool output compression:
- Proxies `/v1/messages` (Anthropic), `/v1/responses` (OpenAI Responses), `/v1/chat/completions`
- Compresses tool outputs (JSON, code, logs, prose) before forwarding to upstream
- Reduces token usage by 50-70% for tool-heavy conversations
- Auto-starts DB dependency if not running
- Observability: `GET /stats` (JSON metrics) and `GET /ui` (dashboard page; also served at `/`)

Configuration file: `~/.silphium/config.toml` (created with defaults on first run)

```toml
[db]
  bind = "127.0.0.1:20180"
  user = "root"
  pass = "root"
  namespace = "silphium"
  database = "main"
  data_dir = "~/.silphium/db"
  log_file = "~/.silphium/db/db.log"

[gateway]
  port = 20188
  upstream = "http://127.0.0.1:10178/v1"
  host = "127.0.0.1"        # set to "0.0.0.0" for remote access
  url = ""                  # optional shared Gateway URL, e.g. "http://192.168.1.10:20188"
  token = ""                # optional shared access token (recommended for remote sharing)
  compress = true
  compress_min = 1500
  compress_keep = 4
  log_file = "~/.silphium/gateway/gateway.log"
```

With `gateway.host = "0.0.0.0"` the Gateway accepts connections from other machines; local health checks, `silphium chat`, and the agent URLs written by `silphium setup` automatically use `127.0.0.1`. When `gateway.url` is set, `silphium setup` and `silphium chat` prefer that shared address.

## Sessions

`--resume` resumes the most recently active session; `--session <id>` returns to a specific one by id (or unique prefix). On exit, the terminal shows two lines:

```
Session session:abc123 "docs layering and Makefile" · 12 turns
Resume this session: silphium chat --session session:abc123
```

The second line can be copied directly. Session title takes the first 40 display columns of the first user input; sessions with no messages are deleted on exit.

`silphium sessions` (or `/sessions` in chat) lists recent sessions:

```
 #  Session                            Turns  Last active    Status
 1  session:abc123 docs layering…      12     2 hours ago    Active
 2  session:def456 vector search       3      9 days ago     Releasable
```

Sessions with no activity for `SILPHIUM_PRUNE_AFTER` (default 168h, `0` disables) and never archived auto-recycle on startup:

1. Original text exported to `var/archive/<id>.jsonl.gz` (JSONL, line-by-line `seq/role/content/created_at`)
2. Model writes a session summary (stored in `session.archived_summary`) and up to 3 long-term candidates (enter memory, tagged `archived-session`, confirmed or voided in `/memo` as usual)
3. Turn body replaced with `[Released 2026-12-13, originally 1234 chars]`, session marked archived

**Turn rows not deleted**: `memory.source_turn`, `conversation_summary`, and `/history` all reference by seq; deleting rows would create dangling references. Archived sessions can still be opened with `--session`, `/history` shows placeholder instead of error.

Manual run: `silphium prune` (default dry-run, lists only), `silphium prune --apply`, add `--older-than 24h` to change window, `--no-summary` to skip model call.

## Memory

After each complete turn, a small model extracts memory candidates in the background, without blocking the next input. Confirmation works via slash commands:

```sh
/memo                      # list candidates (number, scope, type, source)
/adopt 2                   # adopt candidate #2; similar old entries become stale
/drop 2                    # void candidate #2
/mem                       # list adopted memories
/mem --search Chinese      # full-text search adopted memories, with source
/mem show <id>             # view one entry's details and usage count
/mem edit <id> <new text>  # rewrite; old row becomes stale, new row inherits pin
/mem merge <id> <id> <text># manually merge multiple entries
/mem forget <id>           # soft delete, can restore
/mem restore <id>          # undo soft delete
/mem pin <id>              # set as resident: injected every turn, no search needed
/mem unpin <id>            # unset resident
/mem stale-suggest         # list entries unused for 30 days
/mem tidy                  # list mergeable synonym clusters (preview only)
/mem tidy --apply          # actually merge: each cluster rewrites one candidate, old entries become stale
```

Only `adopted` memories are injected as background into the next turn, with source session and turn marked; candidates never enter context. `pinned` entries are always present; when over budget, skipped entries listed one by one, not silently dropped.

## Context Compression

When history exceeds `SILPHIUM_CONTEXT_BUDGET` (default 8000 tokens, estimated at 3 chars/token), auto-compress in order: first replace old tool outputs with one-line placeholders (no model cost); if that's enough, stop; otherwise hand middle sections to small model for an eight-section summary (current task / completed / current state / incomplete / key decisions / errors and fixes / user corrections / unverified assumptions), rolling merge with previous summary.

- Cut points only fall on user / assistant messages, never into tool results
- Original text always stays in `turn` table; compression only changes "what to send to model"
- Summary failure has degradation ladder: retry with main model → write fallback summary → fall back to turn-count truncation; any tier doesn't interrupt conversation
- Manual compress: `/compact`, can bring focus (`/compact focus on auth refactor`), focus stored with summary
- View original: `/history [n]` lists last n turns (default 10), sections covered by summary marked; model-side tool is `search_turns` (full-text/range search), fetches itself when summary insufficient

`SILPHIUM_COMPACT_DEBUG=1` prints each compression's range, cut points, token estimate to terminal.

## Tools

Model can call `exec_task` in chat, executed by heron as a subtask. On dispatch, terminal shows instruction, workdir, max_steps, asks once `Execute this task? [y/N/reason]`. After approval, heron runs the entire task in yolo mode, no further confirmation; rejection doesn't call heron, reason returned as tool result, entire turn doesn't fail.

`--yes` skips dispatch confirmation.

## Current Status

M0–M8 completed: skeleton, model integration, memory extraction and CRUD, resident channel, tidy merge, context compression, `search_turns` tool and pre-compression memory persistence, TUI main interface (inline mode + layout flip + command completion + IME cursor fix), session lifecycle (resume by id, list, 7-day auto-recycle). From 0.2.1 every turn records which memories entered its prompt (`turn.memories` / `task_run.memories`), so the evaluation can tell "never recalled", "recalled but unused" and "used" apart.

> Requires `schema/0011`. An unmigrated database is refused with the missing fields and the database it looked at; from 0.3.0, `silphium update` upgrades the binary and the schema together.

On interruption (model error, Ctrl-C), half-finished replies already on screen stored as interrupted state (`turn.interrupted`): stays in database for reference, but doesn't enter next turn's context, not treated as complete answer. Ctrl-C exits with 130, prompts to resume with `--resume`.

Design and subsequent milestones in `docs/plan.md`, memory and compression design tradeoffs in `docs/memory-redesign.md`, TUI research and design in `docs/tui-design.md`, session view/resume/recycle in `docs/sessions.md`.

## AI Assistance Notice

This project is developed with AI assistance (code, documentation, tests). Please verify and validate on your own when using it. AI-generated content may contain errors or be incomplete.

## License

[MIT](LICENSE)
