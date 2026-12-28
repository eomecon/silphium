#!/bin/bash
# Build release artifacts locally
# Usage: ./scripts/build-release.sh [version]
# Example: ./scripts/build-release.sh 0.1.0

set -euo pipefail

# Get version from argument, else the top release heading in docs/CHANGELOG.md.
if [ $# -ge 1 ]; then
    VERSION="$1"
else
    VERSION="$(scripts/version.sh)"
fi

case "$VERSION" in
'' | *[!0-9.]*)
    echo "invalid version: $VERSION (want X.Y.Z)" >&2
    exit 1
    ;;
esac

echo "Building silphium $VERSION..."

# Build the embedded frontend bundle first; the Go embed directive requires it.
if [ ! -f web/node_modules/.package-lock.json ] || [ web/package-lock.json -nt web/node_modules/.package-lock.json ]; then
    (cd web && npm ci)
fi
(cd web && npm run build)

# Clean dist directory
rm -rf dist
mkdir -p dist

# Build for each platform. Unix ships tar.gz archives; Windows ships zip
# archives carrying silphium.exe, matching internal/update's asset naming.
for os in linux darwin windows; do
    for arch in amd64 arm64; do
        name="silphium_${VERSION}_${os}_${arch}"
        binary="silphium"
        if [ "$os" = "windows" ]; then
            binary="silphium.exe"
        fi
        echo "Building $name..."
        
        mkdir -p "dist/$name"
        CGO_ENABLED=0 GOOS="$os" GOARCH="$arch" go build \
            -trimpath -buildvcs=false -ldflags "-s -w -X main.version=$VERSION" \
            -o "dist/$name/$binary" ./cmd/silphium
        
        cp LICENSE README.md "dist/$name/"
        if [ "$os" = "windows" ]; then
            (cd dist && zip -qr "$name.zip" "$name")
        else
            tar -C dist -czf "dist/$name.tar.gz" "$name"
        fi
        rm -rf "dist/$name"
    done
done

# Generate checksums
(cd dist && sha256sum silphium_*.tar.gz silphium_*.zip > checksums.txt)

echo ""
echo "Build complete. Artifacts in dist/:"
ls -lh dist/
echo ""
echo "Checksums:"
cat dist/checksums.txt
