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

## Key Design Decisions

- **SurrealDB-only**: no abstraction layer; queries are SurrealQL, not SQL.
- **Memory is human-confirmed**: candidates extracted by model, adopted by `/adopt`, never auto-adopted.
- **Sessions auto-recycle**: 7 days untouched → export + summarize + placeholder, turn rows kept for references.
- **Context compression is lossy**: original stays in `turn` table, only "what to send to model" changes.
- **Service management**: DB and Gateway run as managed services with PID tracking, auto-dependency (Gateway starts DB), and graceful shutdown.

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
- Don't auto-adopt memory candidates (human confirmation is required).
