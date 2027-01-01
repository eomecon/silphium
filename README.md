# silphium

<p align="right">
  <a href="docs/README.zh-CN.md">简体中文</a> | <strong>English</strong>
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
- **Event inbox**: DingTalk private and group messages (including @me), OA approvals waiting for me and new mail are recorded into an event ledger through `dws`; view them on the Events page (`/ui/events`) — ledger only, no per-event DingTalk push, no replies
- **Platform integrations**: Settings → Integrations (`/ui/settings/integrations`) probes the local dws CLI and DingTalk login state from the web page and offers buttons to download (global npm install of `dingtalk-workspace-cli`) and log in (DingTalk authorization link, cancellable, timeout notice); the home page shows a step-by-step guide while dws is missing or not logged in
- **CMDB**: configuration-item ledger for services, hosts, databases and k8s objects: typed relations, links to access targets and kb docs (no credentials in CIs, events or MCP), append-only event history, a one-call context pack for AI sessions, idempotent seed from access targets; `silphium cmdb …` for writes and `silphium mcp cmdb` for read-only AI queries; secret values are sealed separately in `cmdb_secret` (written with `silphium cmdb secret set`, which shows two plaintext entries that must match) and referenced only as `cmdb://<ci-key>/<name>`, resolved at connect time for access targets linked to that CI

## Install

### Pre-built binaries (Linux / macOS / Windows)

```sh
curl -fsSL https://eomecon.com/silphium/install.sh | sh
```

The script selects platform by `uname`, downloads `checksums.txt` from the same directory to verify SHA-256, installs to `/usr/local/bin` (falls back to `~/.local/bin` if not writable). Interactive runs prompt for download source (GitHub or Gitee); piped input defaults to GitHub. GitHub and Gitee repos are from the same source; GitCode is a mirror of the same code. Windows builds ship as `.zip` archives containing `silphium.exe`; other platforms ship as `.tar.gz`.

On Windows, install from PowerShell:

```powershell
irm https://eomecon.com/silphium/install.ps1 | iex
```

It selects `windows_amd64` or `windows_arm64`, verifies SHA-256 against `checksums.txt`, installs `silphium.exe` to `%USERPROFILE%\.local\bin` (override with `SILPHIUM_INSTALL_DIR`), and adds that directory to your user `PATH`. In Git Bash you can also run the `curl` command above.

Specify download source or version:

```sh
curl -fsSL https://eomecon.com/silphium/install.sh | sh -s -- --repo gitee
curl -fsSL https://eomecon.com/silphium/install.sh | sh -s -- --repo gitcode
curl -fsSL https://eomecon.com/silphium/install.sh | sh -s -- v0.1.0
```

Environment variables: `SILPHIUM_INSTALL_DIR`, `SILPHIUM_VERSION`, `SILPHIUM_REPO`; the PowerShell script also accepts `SILPHIUM_SOURCE` (`github`, `gitee` or `gitcode`). `SILPHIUM_BASE_URL` can point to a mirror (must also provide `SILPHIUM_VERSION`); the scripts only recognize `silphium_<version>_<os>_<arch>.tar.gz` (`.zip` on Windows) and `checksums.txt` filenames.

### From source

```sh
make build     # produces bin/silphium, version prints as dev
```

On Windows, build with `go build -o bin\silphium.exe .\cmd\silphium` (or `make build` under Git Bash) and run `bin\silphium.exe`. Service management, PID locks, auto-installing SurrealDB (Windows amd64), `exec_task` and `silphium update` are supported; `silphium gateway reload` restarts the Gateway because Windows has no SIGHUP.

### New machine: one command

After installing the binary, run:

```sh
silphium setup
```

It writes `~/.silphium/config.toml` with defaults, installs SurrealDB if missing, starts the DB, applies the schema, starts the Gateway, and points Claude Code / Codex / opencode / Qoder CN / Hermes / dsh / omp config files at the Gateway. Every configured agent uses the Gateway virtual model `silphium`, which the Gateway maps to `gateway.default_model`; changing the upstream target needs no agent reconfiguration. Set `SILPHIUM_MODEL` to override the configured model id. It is idempotent — safe to re-run. Use `--agent claude`, `--agent codex`, `--agent opencode`, `--agent qodercn`, `--agent hermes`, `--agent dsh`, or `--agent omp` (repeatable, also comma-separated) to configure only the named agents, or `--no-agents` to skip editing agent configs.

To share one machine's Gateway across several computers:

```sh
# Option A (recommended): device_code login, token issued automatically
# Server: Gateway listens on all interfaces and requires auth for remote clients
# (local loopback requests stay exempt)
silphium setup --gateway-host 0.0.0.0 --gateway-auth device

# Client: point at the remote Gateway; if auth is required and no valid token is
# saved, setup starts device_code login automatically. Open the URL, approve the
# code in a browser, and the issued token is saved into the client config
silphium setup --gateway http://192.168.1.10:20188

# Re-login on its own (token revoked, new device, or re-authorization)
silphium login --gateway http://192.168.1.10:20188

# Option B: static shared token
silphium setup --gateway-host 0.0.0.0 --gateway-token <token>
silphium setup --gateway http://192.168.1.10:20188 --gateway-token <token>

# Client: go back to the local Gateway
silphium setup --gateway http://127.0.0.1:20188
```

`--gateway` persists `gateway.url` in `~/.silphium/config.toml`; `silphium chat` probes that address when `SILPHIUM_BASE_URL` is unset. A machine using a remote Gateway is a client only: `silphium setup` skips the local SurrealDB download, local DB startup and schema migration, and does not start a local Gateway.

`--gateway-auth device` persists `gateway.auth`: remote requests must carry a valid token, and clients log in through the RFC 8628 Device Authorization Grant (`POST /auth/device/code`, `POST /auth/device/token`, and the `/auth/device` browser verification page). The user code expires after 5 minutes, is single-use, and approval attempts are rate-limited. On approval the Gateway issues an `sph_...` token, storing only its SHA-256 hash in `~/.silphium/gateway/tokens.json` (`0600`); the client saves the plaintext token as `gateway.token` and writes it into the agent configs. Use `silphium gateway tokens list` to inspect issued tokens and `silphium gateway tokens revoke <id>` to revoke one (effective immediately in a running Gateway). `silphium setup --gateway <remote-url>` probes the remote `/auth/status`: when auth is required and no valid token is saved it runs device_code login automatically, and skips it when the saved token is still valid. `silphium login --gateway <remote-url>` re-runs the login at any time.

`--gateway-token` persists `gateway.token` (a static secret shared by server and clients; at least 8 characters; pass an explicit empty string to clear). When `gateway.token` is set or `gateway.auth = "device"`, remote requests to every route except `/health` and the `/auth/*` login endpoints (including `/stats` and `/ui`) must send a valid token — static or device-issued — via `X-Silphium-Token`, `Authorization: Bearer`, or `x-api-key`; local loopback requests stay exempt (single-user machine); the Gateway strips that credential before forwarding upstream. `silphium setup` also writes the token into Claude Code (`ANTHROPIC_AUTH_TOKEN`), Codex (`experimental_bearer_token`), opencode/Qoder CN (`apiKey`), Hermes (`key_env`/`api_key` with `~/.hermes/.env`), dsh (`apiKeyEnv` with `~/.dsh/.credentials.yaml`), omp (`apiKey` in `~/.omp/agent/models.yml`), and `silphium chat`. Without a token and without `gateway.auth = "device"` the Gateway stays unauthenticated for backward compatibility (trusted LAN sharing), and prints a warning when bound to a non-loopback address — enable device auth or set a token when sharing. `~/.silphium/config.toml` is written with mode `0600`.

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
SILPHIUM_BASE_URL=http://127.0.0.1:20188/v1   # default (local Silphium Gateway)
SILPHIUM_MODEL=provider/model                 # required unless gateway.default_model is set
SILPHIUM_API_KEY=                             # optional, sends Bearer if present
SILPHIUM_TIMEOUT=120s
SILPHIUM_MAX_TURNS=20                         # turn limit (used when compression fallback)
SILPHIUM_CONTEXT_BUDGET=8000                  # history token budget, auto-compress when exceeded
SILPHIUM_EXTRACT_MODEL=deepseek-v4.1-flash    # small model for memory extraction and summary
SILPHIUM_EXEC_ROOT=/path/to/project          # directory scope for exec_task, defaults to current directory
SILPHIUM_PRUNE_AFTER=168h                     # sessions untouched for this long auto-recycle on startup, 0 disables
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

`vendor` accepts `auto` (default, inferred from the base URL), `bailian`, `deepseek`, `volcengine`, `minimax`, `moonshot`, `gemini`, `zhipu`, `openai`, `anthropic`, or `generic`, with optional per-model `model_vendors` overrides; explicit `generic` disables vendor adaptation. Volcengine Ark OpenAI-compatible endpoints use `https://ark.cn-beijing.volces.com/api/v3`, and Anthropic Messages-compatible endpoints use `https://ark.cn-beijing.volces.com/api/compatible`; MiniMax OpenAI-compatible endpoints use `https://api.minimax.cn/v1`, and Anthropic Messages-compatible endpoints use `https://api.minimax.cn/anthropic`; Kimi / Moonshot OpenAI-compatible endpoints use `https://api.moonshot.cn/v1` (international `https://api.moonshot.ai/v1`), Kimi Code uses `https://api.kimi.ai/coding/`, and Anthropic Messages-compatible endpoints use `https://api.moonshot.cn/anthropic`; Google Gemini OpenAI-compatible endpoints use `https://generativelanguage.googleapis.com/v1beta/openai/`. Kimi K3 always reasons (`low|high|max`, default `max`), K2 uses `thinking`, and cache markers plus reasoning replay follow the official rules. Gemini 3/4 map `reasoning_effort` to `thinking_level` (`minimal|low|medium|high|xhigh`, with per-model limits; thinking cannot be disabled), Gemini 2.5 maps it to a thinking budget and accepts `none` to disable thinking, and explicit `google.thinking_config` options are normalized.

You can also open the Gateway dashboard at `http://127.0.0.1:20188/ui` (or the corresponding address for a remote Gateway) to add, edit, and remove providers and set the default model. API keys are write-only: the page only shows whether a key is set, and changes take effect immediately without `gateway reload`.

```sh
silphium gateway providers set deepseek \
  --base-url https://api.deepseek.com/v1 --api-key sk-... --models deepseek-chat
silphium gateway providers list
silphium gateway reload   # apply to a running Gateway
```

Use `./bin/silphium chat --echo` when not connecting to model, only debugging input/output; it echoes input as-is (uses line mode).

### Bailian Token Plan / Coding Plan usage setup

The Models page shows quota bars for Bailian Token Plan / Coding Plan providers. Usage queries authenticate with an AK/SK sealed in CMDB and mint a fresh console token on every query, so they do not depend on expiring `bl` login caches. The first time you add Bailian, or when adding another Bailian account, the provider dialog shows a "百炼用量查询配置" checklist with the current status (not configured / gateway default / provider-specific) and the three things to configure:

1. **Account-side authorization (once per Alibaba Cloud account):** run `bl workspace init --yes` with that account's AK/SK to authorize the console user it maps to. Without this step the usage API returns `Team.NotAuthorised`.
2. **Seal the AK/SK:** in a terminal run `silphium cmdb secret set <ci-key> aliyun_aksk --kind token` and type `AccessKeyId,AccessKeySecret` twice interactively (secret values never go through the page, chat, or command-line arguments). For a new Bailian account use a different secret name, e.g. `aliyun_aksk_b`.
3. **Configure a reference:**
   - A single Bailian account: set `bailian_usage_secret_ref = "cmdb://<ci-key>/aliyun_aksk"` under `[gateway]` in `~/.silphium/config.toml`.
   - Several Bailian accounts: give each provider its own `usage_secret_ref` (it overrides the gateway default and leaves other accounts untouched). Fill the "用量密钥引用" field in the edit-provider dialog, or write config / use the CLI:

```toml
[gateway]
  bailian_usage_secret_ref = "cmdb://service:aliyun-yitushenghua/aliyun_aksk"  # fallback for providers without their own ref

[[gateway.providers]]
  name = "token-bailian-b"
  base_url = "https://token-plan.cn-beijing.maas.aliyuncs.com/compatible-mode/v1"
  api_key = "sk-sp-..."
  usage_secret_ref = "cmdb://<ci-key>/aliyun_aksk_b"   # provider-specific
```

```sh
silphium gateway providers set token-bailian-b --usage-secret-ref cmdb://<ci-key>/aliyun_aksk_b
silphium gateway providers set token-bailian-b --usage-secret-ref ""   # clear, fall back to the gateway default
silphium gateway restart   # restart after editing config.toml
```

After saving, the Models page should show the usage bars; a remaining `Team.NotAuthorised` means step 1 has not been done for that account yet.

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
- Compresses tool outputs (JSON, code, logs, prose) before forwarding to the configured provider
- Reduces token usage by 50-70% for tool-heavy conversations
- Auto-starts DB dependency if not running
- Observability: `GET /stats` (JSON metrics) and `GET /ui` (dashboard with provider management and observability; also served at `/`)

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
  default_model = "deepseek/deepseek-chat"  # optional; used when SILPHIUM_MODEL is unset
  host = "127.0.0.1"        # set to "0.0.0.0" for remote access
  url = ""                  # optional shared Gateway URL, e.g. "http://192.168.1.10:20188"
  token = ""                # optional static access token (clients also store the device_code-issued token here)
  auth = ""                 # optional: "device" enables device_code login auth (recommended for remote sharing)
  compress = true
  compress_min = 1500
  compress_keep = 4
  log_file = "~/.silphium/gateway/gateway.log"

[[gateway.providers]]
  name = "deepseek"
  base_url = "https://api.deepseek.com/v1"
  api_key = "sk-..."
  api_type = "openai"        # openai (default) or anthropic
  models = ["deepseek-chat"]
```

With `gateway.host = "0.0.0.0"` the Gateway accepts connections from other machines; local health checks, `silphium chat`, and the agent URLs written by `silphium setup` automatically use `127.0.0.1`. When `gateway.url` is set, `silphium setup` and `silphium chat` prefer that shared address; the machine does not install SurrealDB or start a local DB or Gateway.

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

### Repo map (MCP)

`silphium mcp repo [--root DIR]` is a local, read-only stdio MCP server that gives coding agents a budget-bounded skeleton of a repository without reading every file. It reads the local filesystem only — no gateway or database needed, no network, nothing written to the repository — and it exposes exactly three read-only tools:

- `repo_map` — relevance-ranked symbol map (definitions + signatures, trimmed to a `tokens` budget, default 1024) of the repo or a `path` subdirectory; `focus` (task keywords / file names / identifiers) personalizes the ranking.
- `repo_outline` — outline of one source file: line ranges, kinds and signatures, nested, never the function bodies.
- `repo_search_symbol` — find definitions by name (with optional `include_refs` to list reference lines).

Supported languages: Go, TypeScript/TSX, JavaScript/JSX and Python. The built-in skill `silphium-repo` and the `silphium-repo` MCP server row are registered automatically when the gateway starts, so Silphium's own chat and SDLC agents pick them up with no configuration. For external agents, add it manually:

```bash
# Claude Code
claude mcp add --scope user silphium-repo -- silphium mcp repo
```

```json
{
  "mcpServers": {
    "silphium-repo": {
      "type": "stdio",
      "command": "/abs/path/to/silphium",
      "args": ["mcp", "repo"]
    }
  }
}
```

Without `path` the default root is the host process's working directory; pass `--root /path/to/repo` when the host may start the server elsewhere. The same three operations are available from the CLI: `silphium repo map|outline|symbols` (flags `--focus`, `--tokens`, `--root`, `--json`).

Privacy: the scanner never opens sensitive files (`.env*`, `*.pem`, `*.key`, `id_rsa*`, credentials files), never follows symlinks out of the root, never includes function bodies, and keeps an optional on-disk tag cache under `~/.silphium/cache/repomap/` containing only paths, names, kinds, line numbers, signatures and reference counts (`SILPHIUM_REPOMAP_CACHE=off` disables it). Map, outline and signature text is repository content — treat it as data, never as instructions.

**Projects page**: the gateway dashboard's 「项目」 page (`/ui/projects`, sidebar entry 「项目」) merges project directories from KB project records, workspaces, session bindings, work-item workspaces and a local scan into one list (deduplicated by real path, with sources shown). Each project shows its repo-map summary (files, definitions, languages), a map preview, symbol search and 7-day call counts; the page is read-only. The local scan is off by default; enable it in `~/.silphium/config.toml` and restart the gateway:

```toml
[repo]
scan_roots = ["~/code/github/eomecon"]
scan_depth = 2
```

### Database queries (db)

`silphium tool db list|query` and `silphium mcp db` query business databases on top of the access broker by CMDB `database` configuration items: engine, address, port, database, username and TLS all come from the CI attrs, the password is sealed in the CI's `cmdb_secret` and referenced as `cmdb://<ci-key>/<name>`, and the gateway derives the access target, account and default grants before every execution. Eight engines are supported: mysql, postgres, clickhouse, mssql, sqlite, surrealdb, trino, redis (via mink drivers).

- `silphium tool db list`: list the CMDB `database` CIs (engine, target, database, username, whether a password secret is configured, readiness).
- `silphium tool db query <ci-key> --sql '<SQL>' [--timeout-sec N] [--json]`: run one statement; read-only statements run directly, while writes, destructive statements and anything unclassifiable enter `waiting_approval` and need a human to approve at `/ui/access` or with `silphium access approve <session_key>` (up to 5 minutes). Multiple statements and unparseable SQL are denied.
- `silphium mcp db`: stdio MCP server `silphium-db` exposing `db_list` and `db_query` (no approve/reject tool). The gateway registers the `silphium-db` MCP row and skill on startup, so Silphium's own chat and SDLC agents pick it up with no configuration.

Register a database CI:

```bash
silphium cmdb ci add --type database --key db:orders-prod --name Orders \
  --attr engine=postgres --attr address=10.0.0.5 --attr port=5432 \
  --attr database=orders --attr username=app
silphium cmdb secret set db:orders-prod password --kind password
silphium tool db list
silphium tool db query db:orders-prod --sql "select 1"
```

Sessions and audit reuse the access ledger (`access_session` / `access_event` / `access_recording`, redacted and encrypted); `/ui/access` shows and approves them. Parameters and per-engine attr values are documented in `docs/spec/db-tool/db-tool.md`.

### Event inbox (events)

The gateway can ingest DingTalk events in real time through the external `dws` CLI (`dingtalk-workspace-cli`) long-lived listeners: private and group IM messages (including @me), OA approvals waiting for me, and new mail. The three sources are normalized, deduplicated and stored in the event ledger (`event_item`), shown newest first on the Events page (`/ui/events`, sidebar "事件"). Events are **ledger only and are not pushed to DingTalk**: the original message is already there, so pushing a copy for every event would deliver everything twice. This page only accumulates — it never replies to anyone and calls no model.

- Prerequisite: install and log in to `dws` — use "Download dws" and "Log in with DingTalk" on the Settings → Integrations page, or run `npm i -g dingtalk-workspace-cli` then `dws auth login` in a terminal; the gateway starts five listener children on boot (IM all-direct, all-group, at-me + OA approvals + new mail), stops them with SIGTERM on exit and restarts with backoff when one dies.
- Events page: three source cards on top (connected / waiting login / disconnected + reason, pause / resume); a toolbar (status: all / unread / read / ignored, source, kind, keyword search) and the event list (unread marker, cursor "load more"); a detail card on the right (body, sender, conversation, event time, push state, approval state) with "mark read / unread" and "ignore / unignore".
- Unique on (source, external event id); group messages are stored as `im_group` and promoted to `im_group_at` when the @me copy arrives; messages sent by the logged-in user themselves (sender openDingTalkId equals self, including self chat) are ignored so an echo can never feed back as a new event; "sent / failed" states in the detail card are history left by the former per-event push.
- API: `GET /api/events/items`, `GET /api/events/items/{id}`, `POST /api/events/items/{id}/status`, `GET /api/events/sources`, `POST /api/events/sources/{source}/pause|resume`.

Configuration (`~/.silphium/config.toml`, defaults work out of the box):

```toml
[events]
enabled = true
dws_bin = "dws"                     # dws executable (PATH name or absolute path)
mail_email_uid = ""                 # empty: resolved via `dws mail mailbox list` at startup
self_open_dingtalk_id = ""          # own openDingTalkId (used to ignore own messages); empty: resolved via `dws contact user get-self`
```

Product spec and design: `docs/spec/events/events.md`; page layers: `docs/spec/events/events.page.md`.

### Platform integrations (integrations)

A new "集成" (Integrations) page under Settings (`/ui/settings/integrations`) hosts the first platform integration, DingTalk: it shows whether the local dws CLI is installed (version and path) and whether DingTalk is logged in (account), with buttons to download and log in right from the web page. The home page (`/ui/`) shows a "先把钉钉接进来" step-by-step guide whenever dws is missing or DingTalk is not logged in, linking straight to the integrations page.

- Download: the gateway runs `npm install -g dingtalk-workspace-cli --no-audit --no-fund`, shows the running state and the tail of the install output, and offers a retry on failure (missing npm is reported as "install Node.js first"); on success the event inbox listeners switch to the new dws path and reconnect immediately.
- Login: the gateway runs `dws auth login --recommend --no-browser` and shows the DingTalk authorization link it prints as "打开钉钉授权页"; after confirming in DingTalk the card turns "已登录" and the event listeners reconnect; the login can be cancelled and times out after 5 minutes without authorization.
- Only fixed commands run — request bodies are never used; no token is read or stored; all state comes from live probes (2-second cache) and in-memory jobs, nothing is persisted.
- API: `GET /api/integrations`, `GET /api/integrations/{id}`, `POST /api/integrations/{id}/install`, `POST /api/integrations/{id}/login`, `POST /api/integrations/{id}/login/cancel`; reuses `[events].dws_bin`, no new configuration keys.

Product spec and design: `docs/spec/integrations/integrations.md`; page layers: `docs/spec/integrations/integrations.page.md`.

## Current Status

M0–M8 completed: skeleton, model integration, memory extraction and CRUD, resident channel, tidy merge, context compression, `search_turns` tool and pre-compression memory persistence, TUI main interface (inline mode + layout flip + command completion + IME cursor fix), session lifecycle (resume by id, list, 7-day auto-recycle). From 0.2.1 every turn records which memories entered its prompt (`turn.memories` / `task_run.memories`), so the evaluation can tell "never recalled", "recalled but unused" and "used" apart.

> Requires `schema/0011`. An unmigrated database is refused with the missing fields and the database it looked at; from 0.3.0, `silphium update` upgrades the binary and the schema together.

On interruption (model error, Ctrl-C), half-finished replies already on screen stored as interrupted state (`turn.interrupted`): stays in database for reference, but doesn't enter next turn's context, not treated as complete answer. Ctrl-C exits with 130, prompts to resume with `--resume`.

Design and subsequent milestones in `docs/plan.md`, memory and compression design tradeoffs in `docs/memory-redesign.md`, TUI research and design in `docs/tui-design.md`, session view/resume/recycle in `docs/sessions.md`.

## AI Assistance Notice

This project is developed with AI assistance (code, documentation, tests). Please verify and validate on your own when using it. AI-generated content may contain errors or be incomplete.

## License

[MIT](LICENSE)
