# silphium

<p align="right">
  <a href="../../README.md"><img alt="简体中文" src="https://img.shields.io/badge/%E7%AE%80%E4%BD%93%E4%B8%AD%E6%96%87-%E2%86%90-6e7781?style=flat-square"></a>
  <img alt="English" src="https://img.shields.io/badge/English-%E2%9C%93-2f81f7?style=flat-square">
</p>

[![go](https://img.shields.io/badge/go-1.27%2B-blue)](../../go.mod)
[![license](https://img.shields.io/github/license/eomecon/silphium)](../../LICENSE)

A single-user personal agent running on your machine: chat in the terminal, everything lands in SurrealDB, searchable and traceable.

## Capabilities

- **Chat**: streaming output, multiple sessions, survives restarts
- **Memory**: each turn extracts candidates, human confirms before adoption, full-text recall injected into the next turn, each entry traceable to the original turn
- **Tools**: the model calls `exec_task` in conversation, an external executor (heron) runs a subtask; confirm once at dispatch, refusal flows back as a tool result
- **Observable**: `task_run` records execution terminal state, `run_event` records events by sequence

## Installing

### Prebuilt binaries (Linux / macOS)

```sh
curl -fsSL https://raw.githubusercontent.com/eomecon/silphium/main/scripts/install.sh | sh
```

The script picks the platform from `uname`, verifies SHA-256 against the release's
`checksums.txt`, and installs to `/usr/local/bin` (falling back to `~/.local/bin`).
Interactive runs offer a download source (GitHub or Gitee); piped input uses GitHub.
GitHub and Gitee hold the same code; the GitCode repository is a mirror.

Choose a source or a version:

```sh
curl -fsSL https://raw.githubusercontent.com/eomecon/silphium/main/scripts/install.sh | sh -s -- --repo gitee
curl -fsSL https://raw.githubusercontent.com/eomecon/silphium/main/scripts/install.sh | sh -s -- --repo gitcode
curl -fsSL https://raw.githubusercontent.com/eomecon/silphium/main/scripts/install.sh | sh -s -- v0.1.0
```

Environment variables: `SILPHIUM_INSTALL_DIR`, `SILPHIUM_VERSION`, `SILPHIUM_REPO`.
`SILPHIUM_BASE_URL` points at a mirror (requires `SILPHIUM_VERSION`); the script only
knows `silphium_<version>_<os>_<arch>.tar.gz` and `checksums.txt`.

### From source

```sh
make build     # produces bin/silphium, which reports its version as dev
```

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

Connection parameters via flags or environment variables (`--endpoint`, `--user`, `--pass`, `--ns`, `--db`,
corresponding to `SILPHIUM_ENDPOINT`, `SILPHIUM_USER`, `SILPHIUM_PASS`, `SILPHIUM_NAMESPACE`,
`SILPHIUM_DATABASE`). Defaults to local `ws://127.0.0.1:8000`, ns `silphium`, db `main`.

`chat` uses the model by default (OpenAI-compatible endpoint):

```sh
SILPHIUM_BASE_URL=http://127.0.0.1:10178/v1   # default
SILPHIUM_MODEL=xylem-auto-1.1                 # default
SILPHIUM_API_KEY=                             # optional, sends Bearer if set
SILPHIUM_TIMEOUT=120s
SILPHIUM_MAX_TURNS=20                         # recent turns replayed into context
SILPHIUM_EXTRACT_MODEL=deepseek-v4.1-flash    # small model for memory extraction (default)
SILPHIUM_EXEC_ROOT=/path/to/project          # directory scope for exec_task, defaults to cwd (optional)
```

Use `./bin/silphium chat --echo` to echo input back without calling the model, for debugging.

## Memory

After each complete turn, a small model extracts memory candidates in the background without blocking the next input. Confirmation via slash commands:

```sh
/memo                 # list candidates (number, scope, type, source)
/adopt 2              # adopt candidate #2; similar old entries become stale
/drop 2               # discard candidate #2
/mem                  # list adopted memories
/mem --search punctuation  # full-text search adopted memories with source
```

Only `adopted` memories are injected as background into the next turn, annotated with source session and turn; candidates never enter context.

## Tools

The model can call `exec_task` in conversation, heron runs a subtask. At dispatch, the terminal shows instruction, workdir, max_steps, and asks once `Execute this task? [y/N/reason]`. After approval, heron runs the whole task in yolo mode without per-command confirmation; refusal skips heron and feeds the reason back as a tool result, the whole turn does not fail.

`--yes` skips dispatch confirmation.

## Current Status

M4 step 1: approval changed to task-level authorization. M0–M3 complete (skeleton, model integration, memory, tool calling and task dispatch).

When the model errors or Ctrl-C interrupts, the half-finished reply already on screen is stored as interrupted (`turn.interrupted`):
kept in the database for inspection but does not enter the next turn's context, not treated as a complete answer.
Ctrl-C exits with 130 and suggests `--resume` to continue the session.

Design and future milestones in `docs/plan.md`.

## License

MIT
