#!/bin/bash
# Push this commit to the Gitee and GitCode mirrors.
#
# Runs in CI (mirror.yml) with MIRROR_GITEE_URL / MIRROR_GITCODE_URL set to authenticated https
# URLs. The local repo keeps a single remote (GitHub); the mirrors are never pushed by hand, so
# there is no second place to remember.
#
#   MIRROR_GITEE_URL=... MIRROR_GITCODE_URL=... ./scripts/sync-code.sh
#
# --force is deliberate: each mirror carries one extra commit (its own README, written by
# publish-readme.sh), so a plain push would be rejected. Code content is identical afterwards;
# publish-readme.sh puts that README commit back.

set -euo pipefail

BRANCH="${BRANCH:-main}"
rc=0

for host in gitee gitcode; do
    var="MIRROR_$(printf '%s' "$host" | tr '[:lower:]' '[:upper:]')_URL"
    url="${!var:-}"
    if [ -z "$url" ]; then
        echo "$host: skipped ($var not set)"
        continue
    fi
    printf '%s: pushing %s ... ' "$host" "$BRANCH"
    if git push --force --quiet "$url" "HEAD:refs/heads/$BRANCH" 2>/dev/null; then
        echo "code ok"
    else
        echo "FAILED"
        rc=1
    fi
    # Tags make the mirror's release page usable on its own; a duplicate tag is not an error.
    git push --quiet "$url" --tags >/dev/null 2>&1 || true
done

exit $rc
