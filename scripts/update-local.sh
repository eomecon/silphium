#!/bin/bash
# Build the current checkout, atomically install the local binary, restart the
# Gateway, and verify the live process serves the new embedded UI.
#
# Environment:
#   SILPHIUM_BIN  install path (default: ~/.local/bin/silphium)
#   NODE_BIN      directory containing Node.js >= 20.19 when PATH node is older

set -euo pipefail

ROOT=$(CDPATH='' cd -- "$(dirname -- "$0")/.." && pwd)
cd "$ROOT"

START=$(date +%s)
TMP=$(mktemp -d "${TMPDIR:-/tmp}/silphium-update.XXXXXX")
INSTALL_TMP=""

cleanup() {
  rm -rf "$TMP"
  if [ -n "$INSTALL_TMP" ]; then
    rm -f "$INSTALL_TMP"
  fi
}
trap cleanup EXIT

fail() {
  printf 'update: %s\n' "$*" >&2
  exit 1
}

elapsed() {
  printf '%ss' "$(( $(date +%s) - $1 ))"
}

try_node() {
  local dir=$1
  [ -x "$dir/node" ] || return 1
  "$dir/node" -e 'const [a,b]=process.versions.node.split(".").map(Number); process.exit((a>20)||(a===20&&b>=19)?0:1)' >/dev/null 2>&1 || return 1
  PATH="$dir:$PATH"
  export PATH
  return 0
}

select_node() {
  local dir
  if [ -n "${NODE_BIN:-}" ] && try_node "$NODE_BIN"; then
    return 0
  fi
  if command -v node >/dev/null 2>&1; then
    dir=$(dirname -- "$(command -v node)")
    if try_node "$dir"; then
      return 0
    fi
  fi
  for dir in "$HOME"/.nvm/versions/node/v*/bin; do
    if try_node "$dir"; then
      return 0
    fi
  done
  return 1
}

read_gateway_listen() {
  local config="$HOME/.silphium/config.toml"
  port=20188
  host=127.0.0.1
  if [ ! -f "$config" ]; then
    return 0
  fi
  local p h
  p=$(awk '
    /^[[:space:]]*\[/ { sec=$0; next }
    sec ~ /^[[:space:]]*\[gateway\][[:space:]]*$/ && /^[[:space:]]*port[[:space:]]*=/ {
      sub(/^[^=]*=[[:space:]]*/, "")
      gsub(/[^0-9]/, "")
      print
      exit
    }
  ' "$config" 2>/dev/null || true)
  h=$(awk '
    /^[[:space:]]*\[/ { sec=$0; next }
    sec ~ /^[[:space:]]*\[gateway\][[:space:]]*$/ && /^[[:space:]]*host[[:space:]]*=/ {
      sub(/^[^=]*=[[:space:]]*/, "")
      sub(/[[:space:]]*#.*$/, "")
      gsub(/[^A-Za-z0-9.:-]/, "")
      print
      exit
    }
  ' "$config" 2>/dev/null || true)
  if [ -n "$p" ]; then
    port=$p
  fi
  if [ -n "$h" ]; then
    host=$h
  fi
  case "$host" in
    '' | 0.0.0.0 | :: | '[::]') host=127.0.0.1 ;;
  esac
}

printf '[1/5] build      ... '
step_start=$(date +%s)
if ! select_node; then
  printf 'FAIL\n' >&2
  fail "Node.js >= 20.19 required (set NODE_BIN to its bin directory)"
fi
if ! make build >"$TMP/build.log" 2>&1; then
  printf 'FAIL\n' >&2
  cat "$TMP/build.log" >&2
  fail "make build failed"
fi
[ -x bin/silphium ] || {
  printf 'FAIL\n' >&2
  fail "missing bin/silphium"
}
[ -f web/dist/index.html ] || {
  printf 'FAIL\n' >&2
  fail "missing web/dist/index.html"
}
assets=$(grep -oE 'assets/[^"[:space:]]+\.(css|js)' web/dist/index.html | sort -u || true)
[ -n "$assets" ] || {
  printf 'FAIL\n' >&2
  fail "web/dist/index.html has no built assets"
}
asset_count=$(printf '%s\n' "$assets" | wc -l | tr -d ' ')
asset_display=$(printf '%s\n' "$assets" | tr '\n' ',' | sed 's/,$//')
printf 'OK  %s  node=%s  assets=%s\n' "$(elapsed "$step_start")" "$(node --version)" "$asset_display"

printf '[2/5] install    ... '
step_start=$(date +%s)
DEST=${SILPHIUM_BIN:-}
if [ -z "$DEST" ]; then
  if [ -x "$HOME/.local/bin/silphium" ]; then
    DEST="$HOME/.local/bin/silphium"
  elif command -v silphium >/dev/null 2>&1; then
    DEST=$(command -v silphium)
  else
    DEST="$HOME/.local/bin/silphium"
  fi
fi
if ! mkdir -p "$(dirname -- "$DEST")"; then
  printf 'FAIL\n' >&2
  fail "cannot create install directory for $DEST"
fi
INSTALL_TMP="${DEST}.new.$$"
if ! cp bin/silphium "$INSTALL_TMP" || ! chmod 0755 "$INSTALL_TMP" || ! mv -f "$INSTALL_TMP" "$DEST"; then
  printf 'FAIL\n' >&2
  fail "failed to install $DEST"
fi
INSTALL_TMP=""
if ! cmp -s bin/silphium "$DEST"; then
  printf 'FAIL\n' >&2
  fail "installed binary differs from build"
fi
printf 'OK  %s  %s\n' "$(elapsed "$step_start")" "$DEST"

printf '[3/5] restart    ... '
step_start=$(date +%s)
read_gateway_listen
PID_FILE="$HOME/.silphium/gateway/gateway.pid"
old_pid=""
if [ -f "$PID_FILE" ]; then
  old_pid=$(tr -d '[:space:]' <"$PID_FILE" 2>/dev/null || true)
fi
if ! "$DEST" gateway restart >"$TMP/restart.log" 2>&1; then
  printf 'FAIL\n' >&2
  cat "$TMP/restart.log" >&2
  fail "gateway restart failed"
fi
[ -f "$PID_FILE" ] || {
  printf 'FAIL\n' >&2
  fail "missing gateway PID file: $PID_FILE"
}
new_pid=$(tr -d '[:space:]' <"$PID_FILE")
case "$new_pid" in
  '' | *[!0-9]*)
    printf 'FAIL\n' >&2
    fail "invalid gateway PID: ${new_pid:-empty}"
    ;;
esac
if [ -n "$old_pid" ] && [ "$old_pid" = "$new_pid" ]; then
  printf 'FAIL\n' >&2
  fail "gateway PID unchanged ($new_pid)"
fi
if ! kill -0 "$new_pid" 2>/dev/null; then
  printf 'FAIL\n' >&2
  fail "gateway PID $new_pid is not running"
fi
if command -v lsof >/dev/null 2>&1; then
  listeners=$(lsof -nP -iTCP:"$port" -sTCP:LISTEN -t 2>/dev/null | sort -u | tr '\n' ' ' || true)
  case " $listeners " in
    *" $new_pid "*) ;;
    *)
      printf 'FAIL\n' >&2
      fail "port $port is not owned by PID $new_pid (listeners: ${listeners:-none})"
      ;;
  esac
fi
case "$host" in
  *:*) base="http://[$host]:$port" ;;
  *) base="http://$host:$port" ;;
esac
printf 'OK  %s  pid %s -> %s  listen=%s:%s\n' "$(elapsed "$step_start")" "${old_pid:-none}" "$new_pid" "$host" "$port"

printf '[4/5] health     ... '
step_start=$(date +%s)
health=""
health_ok=0
attempt=0
while [ "$attempt" -lt 50 ]; do
  if health=$(curl -fsS --max-time 1 "$base/health" 2>/dev/null); then
    if printf '%s' "$health" | grep -q '"status"[[:space:]]*:[[:space:]]*"ok"'; then
      health_ok=1
      break
    fi
  fi
  attempt=$((attempt + 1))
  sleep 0.1
done
if [ "$health_ok" -ne 1 ]; then
  printf 'FAIL\n' >&2
  fail "health check failed: $base/health"
fi
printf 'OK  %s  %s/health status=ok\n' "$(elapsed "$step_start")" "$base"

printf '[5/5] ui         ... '
step_start=$(date +%s)
if ! curl -fsS --max-time 2 "$base/ui/" -o "$TMP/ui.html"; then
  printf 'FAIL\n' >&2
  fail "failed to fetch $base/ui/"
fi
checked=0
while IFS= read -r asset; do
  [ -n "$asset" ] || continue
  if ! grep -Fq "$asset" "$TMP/ui.html"; then
    printf 'FAIL\n' >&2
    fail "served UI does not reference $asset"
  fi
  local_file="$ROOT/web/dist/$asset"
  if [ ! -f "$local_file" ]; then
    printf 'FAIL\n' >&2
    fail "missing local asset: $asset"
  fi
  if ! curl -fsS --max-time 5 "$base/ui/$asset" | cmp -s - "$local_file"; then
    printf 'FAIL\n' >&2
    fail "served asset does not match web/dist: $asset"
  fi
  checked=$((checked + 1))
done <<<"$assets"
if [ "$checked" -ne "$asset_count" ]; then
  printf 'FAIL\n' >&2
  fail "verified $checked/$asset_count UI assets"
fi
printf 'OK  %s  %s/%s assets match web/dist\n' "$(elapsed "$step_start")" "$checked" "$asset_count"
printf 'update: OK  total=%ss\n' "$(( $(date +%s) - START ))"
