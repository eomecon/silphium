# AGENTS.md

Project conventions for AI coding agents (Codex CLI / Claude Code / Cursor). **Read this before changing code.**

## Language

Plain Go 1.27+, no language extensions: every source file is `.go`, and `gofmt` / `go vet` /
`go test` are the whole toolchain.

## What this project is

A single-user personal agent on your machine: chat in the terminal, content lands in SurrealDB,
searchable and traceable. The consumer is a human user, not an agent.

Stack: **Go 1.27+ (stdlib `net/http`, `go:embed`) plus SurrealDB 4.0**. Default port `8000` for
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

## What Not to Do

- Don't add multi-user support (this is single-user).
- Don't add SQL database support (SurrealDB is the only backend).
- Don't auto-adopt memory candidates (human confirmation is required).
