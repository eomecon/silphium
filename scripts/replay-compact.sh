#!/bin/sh
# Run the compaction replay benchmark (design 7.5) and write JSONL + metrics
# into OUT (default /tmp/silphium-replay). SILPHIUM_COMPACT_MODE is passed
# through once M1 reads it; for C0 the code has only the legacy path.
#
#   scripts/replay-compact.sh [OUT]
set -eu

OUT="${1:-/tmp/silphium-replay}"
mkdir -p "$OUT"
SILPHIUM_REPLAY_OUT="$OUT" go test ./internal/transport/cli/ -run TestReplayCompact -v
echo "outputs: $OUT"
