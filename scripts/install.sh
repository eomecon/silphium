#!/bin/sh
# Install the silphium CLI from GitHub, Gitee, or GitCode releases.
#
#   curl -fsSL https://eomecon.com/silphium/install.sh | sh
#   curl -fsSL https://eomecon.com/silphium/install.sh | sh -s -- v0.1.0
#   curl -fsSL https://eomecon.com/silphium/install.sh | sh -s -- --repo gitee
#   curl -fsSL https://eomecon.com/silphium/install.sh | sh -s -- --repo gitcode
#
# This file is also served at eomecon.com/silphium/install.sh from the website
# repo (public/silphium/install.sh); keep the two copies byte-identical. Raw
# GitHub works too:
#   curl -fsSL https://raw.githubusercontent.com/eomecon/silphium/main/scripts/install.sh | sh
#
# Arguments:
#   --repo <name>     download source: github (default), gitee, or gitcode
#   <version>         release to install, e.g. v0.1.0 (default: the latest release)
#
# Environment variables:
#   SILPHIUM_VERSION      release to install (overrides positional argument)
#   SILPHIUM_INSTALL_DIR  directory for the binary (default: /usr/local/bin when
#                         writable, otherwise ~/.local/bin)
#   SILPHIUM_BASE_URL     mirror root that serves silphium_<version>_<os>_<arch>.tar.gz
#                         (or .zip on Windows) and checksums.txt; requires SILPHIUM_VERSION
#   SILPHIUM_REPO         owner/repo to download from (default: eomecon/silphium)
#
# The tarball is verified against the release's checksums.txt before anything is
# written to the install directory. Only one file is installed: the binary.
set -eu

# Parse arguments
repo_name=""
version=""
while [ $# -gt 0 ]; do
    case "$1" in
        --repo)
            [ $# -ge 2 ] || { echo "error: --repo requires an argument" >&2; exit 1; }
            repo_name="$2"
            shift 2
            ;;
        --repo=*)
            repo_name="${1#--repo=}"
            shift
            ;;
        -*)
            echo "error: unknown option: $1" >&2
            exit 1
            ;;
        *)
            version="$1"
            shift
            ;;
    esac
done

# Apply environment overrides
version=${SILPHIUM_VERSION:-$version}
base=${SILPHIUM_BASE_URL:-}
install_dir=${SILPHIUM_INSTALL_DIR:-}
owner_repo=${SILPHIUM_REPO:-eomecon/silphium}

die() {
    printf 'silphium: %s\n' "$*" >&2
    exit 1
}

command -v curl >/dev/null 2>&1 || die "curl is required"

# Auto-select source by geographic location
if [ -z "$repo_name" ]; then
    printf 'Detecting location...\n'

    # Get exit IP country, 3 second timeout
    country=$(curl -s --max-time 3 https://ipinfo.io/country 2>/dev/null || echo "")

    if [ "$country" = "CN" ]; then
        repo_name="gitee"
        printf 'Location: China, using Gitee mirror\n'
    else
        repo_name="github"
        printf 'Location: %s, using GitHub\n' "${country:-unknown}"
    fi
fi

# Set base URL based on repo name
case "$repo_name" in
    github)
        [ -z "$base" ] || true
        ;;
    gitee)
        owner_repo="eomecon/silphium"
        ;;
    gitcode)
        owner_repo="eomecon/silphium"
        ;;
    *)
        die "unknown repo: $repo_name (expected: github, gitee, or gitcode)"
        ;;
esac

archive_ext=tar.gz
binary_name=silphium
case $(uname -s) in
Darwin) os=darwin ;;
Linux) os=linux ;;
MINGW* | MSYS* | CYGWIN*) os=windows; archive_ext=zip; binary_name=silphium.exe ;;
*) die "unsupported operating system: $(uname -s); releases cover linux, darwin and windows" ;;
esac

case $(uname -m) in
x86_64 | amd64) arch=amd64 ;;
arm64 | aarch64) arch=arm64 ;;
*) die "unsupported architecture: $(uname -m); releases cover amd64 and arm64" ;;
esac

if [ -z "$version" ]; then
    [ -z "$base" ] || die "SILPHIUM_BASE_URL needs SILPHIUM_VERSION"
    # Find latest release
    case "$repo_name" in
        github)
            version=$(curl -fsSLI -o /dev/null -w '%{url_effective}' "https://github.com/$owner_repo/releases/latest" | sed -n 's#.*/tag/##p')
            ;;
        gitee)
            # Gitee doesn't have /releases/latest, use API
            version=$(curl -fsSL "https://gitee.com/api/v5/repos/$owner_repo/releases/latest" | sed -n 's/.*"tag_name":"\([^"]*\)".*/\1/p')
            ;;
        gitcode)
            # GitCode API for latest release
            version=$(curl -fsSL "https://gitcode.com/api/v5/repos/$owner_repo/releases/latest" | sed -n 's/.*"tag_name":"\([^"]*\)".*/\1/p')
            ;;
    esac
    [ -n "$version" ] || die "no release found for $owner_repo; pass a version, e.g. sh -s -- v0.1.0"
fi

version=${version#v}
[ -n "$version" ] || die "empty version"
case $version in
[0-9]*) ;;
*) die "invalid version: $version" ;;
esac

# Set final base URL if not already set
if [ -z "$base" ]; then
    case "$repo_name" in
        github)
            base="https://github.com/$owner_repo/releases/download/v$version"
            ;;
        gitee)
            base="https://gitee.com/$owner_repo/releases/download/v$version"
            ;;
        gitcode)
            base="https://gitcode.com/$owner_repo/releases/download/v$version"
            ;;
    esac
fi

tarball="silphium_${version}_${os}_${arch}.${archive_ext}"

tmp=$(mktemp -d "${TMPDIR:-/tmp}/silphium-install.XXXXXX")
trap 'rm -rf "$tmp"' EXIT HUP INT TERM

printf 'Downloading %s from %s\n' "$tarball" "$repo_name"
curl -fsSL --retry 3 -o "$tmp/$tarball" "$base/$tarball" || die "download failed: $base/$tarball"
curl -fsSL --retry 3 -o "$tmp/checksums.txt" "$base/checksums.txt" || die "download failed: $base/checksums.txt"

if command -v sha256sum >/dev/null 2>&1; then
    sum="sha256sum"
elif command -v shasum >/dev/null 2>&1; then
    sum="shasum -a 256"
else
    sum=""
fi
if [ -n "$sum" ]; then
    line=$(grep " $tarball\$" "$tmp/checksums.txt" || true)
    [ -n "$line" ] || die "checksums.txt has no entry for $tarball"
    (cd "$tmp" && printf '%s\n' "$line" | $sum -c - >/dev/null) || die "checksum mismatch for $tarball"
else
    printf 'silphium: warning: no sha256 tool found, skipping checksum verification\n' >&2
fi

if [ "$archive_ext" = zip ]; then
    command -v unzip >/dev/null 2>&1 || die "unzip is required to extract $tarball"
    unzip -q "$tmp/$tarball" -d "$tmp" || die "cannot extract $tarball"
else
    tar -xzf "$tmp/$tarball" -C "$tmp" || die "cannot extract $tarball"
fi
binary="$tmp/silphium_${version}_${os}_${arch}/$binary_name"
[ -f "$binary" ] || die "$tarball does not contain the silphium binary"

if [ -z "$install_dir" ]; then
    if [ "$os" != windows ] && [ -d /usr/local/bin ] && [ -w /usr/local/bin ]; then
        install_dir=/usr/local/bin
    else
        install_dir=$HOME/.local/bin
    fi
fi
mkdir -p "$install_dir" || die "cannot create $install_dir"

if command -v install >/dev/null 2>&1; then
    install -m 0755 "$binary" "$install_dir/$binary_name" || die "cannot write $install_dir/$binary_name"
else
    cp "$binary" "$install_dir/$binary_name" || die "cannot write $install_dir/$binary_name"
    chmod 0755 "$install_dir/$binary_name" || die "cannot chmod $install_dir/$binary_name"
fi

case :$PATH: in
*:$install_dir:*) ;;
*)
    # The line above is meant to be pasted, so $PATH has to stay literal.
    # shellcheck disable=SC2016
    printf 'Add %s to PATH:\n  export PATH="%s:$PATH"\n' "$install_dir" "$install_dir"
    ;;
esac
printf 'Installed silphium %s to %s/%s\n' "$version" "$install_dir" "$binary_name"
