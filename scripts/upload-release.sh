#!/bin/bash
# Upload release artifacts to GitHub, Gitee, and GitCode
# Usage: ./scripts/upload-release.sh [version]
# Version defaults to the top release heading in docs/CHANGELOG.md.
# Example: ./scripts/upload-release.sh 0.1.0

set -euo pipefail

if [ $# -ge 1 ]; then
    VERSION="$1"
else
    VERSION="$(scripts/version.sh)"
fi

TAG="v$VERSION"
DIST_DIR="dist"
GITHUB_REPO="eomecon/silphium"
GITEE_REPO="eomecon/silphium"
GITCODE_REPO="eomecon/silphium"

if [ ! -d "$DIST_DIR" ]; then
    echo "Error: dist/ directory not found. Run build-release.sh first."
    exit 1
fi
if [ ! -f "$DIST_DIR/checksums.txt" ]; then
    echo "Error: checksums.txt not found in dist/"
    exit 1
fi

release_notes() {
    local notes
    notes=$(awk "/^## $VERSION/{flag=1;next}/^## /{flag=0}flag" docs/CHANGELOG.md 2>/dev/null | sed '/^$/d')
    if [ -z "$notes" ]; then
        notes="Release $VERSION"
    fi
    printf '%s' "$notes"
}

echo "Uploading release $TAG..."
echo ""

# --- GitHub ---
echo "=== GitHub ==="
if gh release view "$TAG" -R "$GITHUB_REPO" >/dev/null 2>&1; then
    echo "Release $TAG exists, uploading assets..."
    gh release upload "$TAG" "$DIST_DIR"/*.tar.gz "$DIST_DIR"/*.zip "$DIST_DIR/checksums.txt" -R "$GITHUB_REPO" --clobber
else
    echo "Release $TAG not found, creating..."
    gh release create "$TAG" \
        -R "$GITHUB_REPO" \
        --title "silphium $VERSION" \
        --notes "$(release_notes)" \
        "$DIST_DIR"/*.tar.gz "$DIST_DIR"/*.zip "$DIST_DIR/checksums.txt"
fi
echo "GitHub done."
echo ""

# --- Gitee ---
echo "=== Gitee ==="
GITEE_CRED_FILE="$HOME/.config/gitee/credentials.yml"
if [ ! -f "$GITEE_CRED_FILE" ]; then
    echo "Error: no Gitee credentials at $GITEE_CRED_FILE (run: gitee auth)"
    exit 1
fi
GITEE_TOKEN=$(grep 'token:' "$GITEE_CRED_FILE" | sed 's/.*token: *//' | tr -d '"' | tr -d "'")
if [ -z "$GITEE_TOKEN" ]; then
    echo "Error: Gitee token is empty"
    exit 1
fi

if ! gitee release view "$TAG" -R "$GITEE_REPO" >/dev/null 2>&1; then
    echo "Release $TAG not found, creating..."
    gitee release create -R "$GITEE_REPO" --tag "$TAG" -n "silphium $VERSION" -b "$(release_notes)"
fi

RELEASE_ID=$(gitee release view "$TAG" -R "$GITEE_REPO" --json | jq -r .id)
if [ -z "$RELEASE_ID" ] || [ "$RELEASE_ID" = "null" ]; then
    echo "Error: could not read Gitee release ID for $TAG"
    exit 1
fi
echo "Gitee release ID: $RELEASE_ID"

EXISTING=$(curl -s -H "Authorization: token $GITEE_TOKEN" \
    "https://gitee.com/api/v5/repos/$GITEE_REPO/releases/$RELEASE_ID/attach_files" \
    | jq -r '.[].name' 2>/dev/null || true)

for f in "$DIST_DIR"/*.tar.gz "$DIST_DIR"/*.zip "$DIST_DIR/checksums.txt"; do
    [ -f "$f" ] || continue
    name=$(basename "$f")
    if echo "$EXISTING" | grep -qx "$name"; then
        echo "  $name (exists, skipped)"
        continue
    fi
    printf '  %s... ' "$name"
    result=$(curl -s -X POST -H "Authorization: token $GITEE_TOKEN" \
        "https://gitee.com/api/v5/repos/$GITEE_REPO/releases/$RELEASE_ID/attach_files" \
        -F "file=@$f")
    size=$(echo "$result" | jq -r '.size // empty' 2>/dev/null || true)
    if [ -n "$size" ]; then
        echo "OK ($size bytes)"
    else
        echo "FAILED: $(echo "$result" | jq -r '.message // "unknown error"' 2>/dev/null || echo "$result")"
    fi
done

echo ""
echo "Done: https://gitee.com/$GITEE_REPO/releases/$TAG"
echo ""

# --- GitCode ---
echo "=== GitCode ==="
if ! command -v gc >/dev/null 2>&1; then
    echo "gc (GitCode CLI) not found; skipping. Install it and run 'gc auth login'."
    exit 0
fi
if ! gc auth status 2>&1 | grep 'Logged in' >/dev/null; then
    echo "gc is not logged in; run 'gc auth login' first. Skipping GitCode."
    exit 0
fi

if ! gc release view "$TAG" -R "$GITCODE_REPO" >/dev/null 2>&1; then
    echo "Release $TAG not found, creating..."
    gc release create "$TAG" -R "$GITCODE_REPO" --title "silphium $VERSION" --notes "$(release_notes)"
fi

# gc release upload is not idempotent: it fails on a name that already exists,
# so read the current asset list and upload only what is missing.
EXISTING_GC=$(gc release view "$TAG" -R "$GITCODE_REPO" --json 2>/dev/null \
    | grep -o '"name": "[^"]*"' | sed 's/.*: "//;s/"$//' || true)

for f in "$DIST_DIR"/*.tar.gz "$DIST_DIR"/*.zip "$DIST_DIR/checksums.txt"; do
    [ -f "$f" ] || continue
    name=$(basename "$f")
    if echo "$EXISTING_GC" | grep -qx "$name"; then
        echo "  $name (exists, skipped)"
        continue
    fi
    printf '  %s... ' "$name"
    if gc release upload "$TAG" "$f" -R "$GITCODE_REPO" >/dev/null 2>&1; then
        echo "OK"
    else
        echo "FAILED"
    fi
done

echo ""
echo "Done: https://gitcode.com/$GITCODE_REPO/releases/$TAG"
