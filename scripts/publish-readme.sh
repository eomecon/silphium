#!/bin/bash
# Land each host's own README on its repo.
#
# The GitHub repo carries the English page plus the generated variants under docs/readme/out/.
# Gitee and GitCode get their own wording and their own links (no mention of a competing host),
# and Gitee picks up README.osc.md because that file outranks README.md there.
#
#   ./scripts/publish-readme.sh            both hosts
#   ./scripts/publish-readme.sh gitee      one host
#
# Local runs use the git remotes (SSH). In CI set MIRROR_GITEE_URL / MIRROR_GITCODE_URL to an
# authenticated https URL instead.

set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
cd "$ROOT"

[ -x scripts/readme.py ] && python3 scripts/readme.py --check

HOSTS=("${@:-gitee gitcode}")
[ $# -eq 0 ] && HOSTS=(gitee gitcode)

die() { echo "Error: $*" >&2; exit 1; }

url_for() { # url_for <host>
    case "$1" in
    gitee) printf '%s' "${MIRROR_GITEE_URL:-}" ;;
    gitcode) printf '%s' "${MIRROR_GITCODE_URL:-}" ;;
    *) die "unknown host $1" ;;
    esac
}

target_for() { # target_for <host> → source file, destination path in the mirror repo
    case "$1" in
    gitee) printf '%s\n%s' "docs/readme/out/gitee/README.osc.md" "README.osc.md" ;;
    gitcode) printf '%s\n%s' "docs/readme/out/gitcode/README.md" "README.md" ;;
    esac
}

publish() { # publish <host>
    local host="$1" url; url=$(url_for "$host")
    [ -n "$url" ] || die "MIRROR_${host^^}_URL is not set (an authenticated https URL to the $host repo)"
    mapfile -t target < <(target_for "$host")
    local src="${target[0]}" dest="${target[1]}"
    [ -f "$src" ] || die "$src missing (run make readme)"

    local tmp; tmp=$(mktemp -d "${TMPDIR:-/tmp}/$(basename "$ROOT")-$host.XXXXXX")
    trap 'rm -rf "$tmp"' RETURN
    if ! git clone -q --depth 1 "$url" "$tmp/repo" 2>/dev/null; then
        echo "$host: clone failed, skipped"
        return 1
    fi
    cp "$src" "$tmp/repo/$dest"
    if [ -z "$(git -C "$tmp/repo" status --porcelain -- "$dest")" ]; then
        echo "$host: $dest already current"
        return 0
    fi
    git -C "$tmp/repo" add "$dest"
    git -C "$tmp/repo" -c user.name="eomecon" -c user.email="eomecon@users.noreply.github.com" \
        commit -q -m "docs: 适配本站的 README（由 $(basename "$ROOT") 仓自动生成）"
    if git -C "$tmp/repo" push -q origin HEAD 2>/dev/null; then
        echo "$host: $dest updated"
    else
        echo "$host: push failed"
        return 1
    fi
}

rc=0
for host in "${HOSTS[@]}"; do publish "$host" || rc=1; done
exit $rc
