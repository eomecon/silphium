## Read codetuner-guide before any change

<!-- ct-flow:guide -->

Any change to this repo (source, config, docs, scripts, or generated files) starts with the skill `codetuner-guide`. Load that skill when a skill can be loaded. Otherwise read the first file that exists and follow it:

- `~/.agents/skills/codetuner-guide/SKILL.md`
- `~/.grok/skills/codetuner-guide/SKILL.md`

Do not edit before that. If neither file exists, continue with the rules already in this file.

# AGENTS.md

Project conventions for AI coding agents (Codex CLI / Claude Code / Cursor). **Read this before changing code.**

## Language

Plain Go 1.27+, no language extensions: every source file is `.go`, and `gofmt` / `go vet` /
`go test` are the whole toolchain.

## What this project is

A single-user personal agent on your machine: chat in the terminal, content lands in SurrealDB,
searchable and traceable. The consumer is a human user, not an agent.

Stack: **Go 1.27+ (stdlib `net/http`, `go:embed`) plus SurrealDB 4.0**. Default port `20180` for
SurrealDB.

## Build & Test

```sh
make build     # produces bin/silphium
make test      # unit tests
make check     # pre-commit: fmt-check + vet + test + lint
```

## Release cadence

Major (feature) versions — a new `0.x.0` / `x.0.0` heading in `docs/CHANGELOG.md` — are
released directly once done: tag (`v<ver>`), build multi-platform artifacts, upload to
GitHub / Gitee / GitCode, and switch the live gateway (`make update-local`). Revision
(patch) versions — `x.y.z` with `z > 0` — accumulate: daily changes land as versioned
commits with a `docs/CHANGELOG.md` heading, and several patches are released together (or
when the user asks explicitly).

## Frontend pages (/ui)

Every `/ui/*` page uses the shared shell in `web/src/components/PageHeader.tsx` and the
`.page` / `.page-head` rules in `web/src/styles.css`: the page runs fluid to both edges (no
centered `max-width` cap) and the header is one slim row (title + one-sentence purpose on the
left, status / actions on the right). Read `docs/design/frontend-layout.md` before adding or
changing a page, and run `python3 scripts/check_page_layout.py` (CI also runs it).

## Key Design Decisions

- **SurrealDB-only**: no abstraction layer; queries are SurrealQL, not SQL.
- **Memory governance is attributable**: the extractor only produces candidates; an agent may
  adopt, edit, drop, merge, pin, or forget on the user's behalf, but every mutation lands in
  `kb_event` with who/when/why and is reversible and auditable.
- **Sessions auto-recycle**: 7 days untouched → export + summarize + placeholder, turn rows kept for references.
- **Context compression is lossy**: original stays in `turn` table, only "what to send to model" changes.
- **Service management**: DB and Gateway run as managed services with PID tracking, auto-dependency (Gateway starts DB), and graceful shutdown.
- **`memory_search` is a stable alias of `kb_search`**: MCP hosts (e.g. Alma) discover their
  memory tool by a `memory_*` name. `memory_search` shares `kb_search`'s schema, handler and
  `kb_event` logging; it is part of the host-compatibility contract and is not redundant. Keep
  the alias in `Tools()`, `Call()` and the skill/MCP instructions — never remove it.

## Architecture

### Service Management

Silphium manages two services:

1. **DB Service** (`internal/service/db.go`): SurrealDB process management
   - PID file: `~/.silphium/db/db.pid`
   - Data: `~/.silphium/db/data/`
   - Port: 20180

2. **Gateway Service** (`internal/service/gateway.go`): API proxy with compression
   - PID file: `~/.silphium/gateway/gateway.pid`
   - Port: 20188
   - Auto-starts DB if not running
   - Compresses tool outputs (JSON, code, logs, prose)

### Compression Pipeline

Gateway compresses tool outputs before forwarding to upstream:
- `internal/compress/compress.go`: Main compression logic
- `internal/compress/detect.go`: Content type detection (JSON/code/log/prose)
- Reduces token usage by 50-70% for tool-heavy conversations
- Works alongside existing `internal/compact/` (which compresses conversation history)

## What Not to Do

- Don't add multi-user support (this is single-user).
- Don't add SQL database support (SurrealDB is the only backend).
- Don't auto-adopt memory candidates from the extractor (it only produces candidates; agent
  governance must be evented, attributable, and reversible).
- Don't physically delete memory rows; forget/restore keep the row and flip status.
- Don't remove the `memory_search` tool alias; it is a stable host-compatibility alias of
  `kb_search` (see Key Design Decisions).
- Don't let `internal/cmdb` import `internal/access` / `internal/ops` / `internal/kb`, and don't
  expose CMDB writes over MCP: cross-domain reads come through gateway-injected `TargetSource` /
  `DocLookup`, AI sessions get only the four read-only `cmdb_*` tools, and no CMDB API / MCP /
  event row may carry credentials, accounts or `secret_ref`.
- Don't add write endpoints to the 「项目」 page (`/api/repo/projects*`): it is read-only, the
  detail endpoints only accept paths from the current project list, and `internal/projects`
  stays pure (no `store` / `gateway` imports).

## 编码完成后必须静默补齐 pre-commit

<!-- ct-flow:init -->

Initialization runs with the skill-opening sync_gate. Do not `git commit --no-verify`. Do not install from the public network with `pip` / `npm` / `go install`.
