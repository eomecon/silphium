#!/bin/bash
# Build release artifacts locally
# Usage: ./scripts/build-release.sh [version]
# Example: ./scripts/build-release.sh 0.1.0

set -euo pipefail

# Get version from argument, else the VERSION file, else the latest tag.
if [ $# -ge 1 ]; then
    VERSION="$1"
elif [ -f VERSION ]; then
    VERSION=$(tr -d '[:space:]' <VERSION)
else
    VERSION=$(git describe --tags --abbrev=0 2>/dev/null | sed 's/^v//' || echo "0.0.0")
fi

case "$VERSION" in
'' | *[!0-9.]*)
    echo "invalid version: $VERSION (want X.Y.Z)" >&2
    exit 1
    ;;
esac

echo "Building silphium $VERSION..."

# Clean dist directory
rm -rf dist
mkdir -p dist

# Build for each platform
for os in linux darwin; do
    for arch in amd64 arm64; do
        name="silphium_${VERSION}_${os}_${arch}"
        echo "Building $name..."
        
        mkdir -p "dist/$name"
        CGO_ENABLED=0 GOOS="$os" GOARCH="$arch" go build \
            -trimpath -buildvcs=false -ldflags "-s -w -X main.version=$VERSION" \
            -o "dist/$name/silphium" ./cmd/silphium
        
        cp LICENSE README.md "dist/$name/"
        tar -C dist -czf "dist/$name.tar.gz" "$name"
        rm -rf "dist/$name"
    done
done

# Generate checksums
(cd dist && sha256sum silphium_*.tar.gz > checksums.txt)

echo ""
echo "Build complete. Artifacts in dist/:"
ls -lh dist/
echo ""
echo "Checksums:"
cat dist/checksums.txt
