#!/bin/sh
# Render the body of a GitHub release from docs/CHANGELOG.md.
#
#   scripts/release-notes.sh <version> [dist-dir]
#
# <version> is the tag without the leading "v" (0.1.0 for tag v0.1.0). The body
# is the "## <version>" section of docs/CHANGELOG.md, copied verbatim so relative
# links keep working, followed by a "制品" section built from dist/: install
# command, archive names and the SHA-256 values from dist/checksums.txt.
#
# The section is a gate, not a fallback: a tag without a CHANGELOG section exits
# 1, because a release published without notes is worse than no release at all.
#
# Environment:
#   GITHUB_REPOSITORY  unused for links; the install URL is eomecon.com, which
#                      serves public/silphium/install.sh from the website repo.
set -eu

die() {
	printf 'release-notes: %s\n' "$*" >&2
	exit 1
}

usage='usage: scripts/release-notes.sh <version> [dist-dir]'
if [ $# -lt 1 ] || [ $# -gt 2 ]; then
	die "$usage"
fi

version=${1#v}
# Keep the version free of regex metacharacters: it is matched against headings.
case $version in
'' | *[!0-9.]*) die "invalid version: $1 (want X.Y.Z)" ;;
esac
dist=${2:-dist}

root=$(CDPATH='' cd -- "$(dirname -- "$0")/.." && pwd)
changelog=$root/docs/CHANGELOG.md
[ -f "$changelog" ] || die "no docs/CHANGELOG.md next to the script ($changelog)"

tmp=$(mktemp "${TMPDIR:-/tmp}/silphium-notes.XXXXXX")
trap 'rm -f "$tmp"' EXIT HUP INT TERM

# Take "## <version>" up to the next "## " heading; the heading itself stays in,
# so the release body keeps the date that CHANGELOG records.
awk -v want="$version" '
	on { if (/^## /) exit; print; next }
	$0 ~ ("^## " want "([[:space:]]|$)") { on = 1; print }
' "$changelog" >"$tmp"

[ -s "$tmp" ] || die "tag v$version 在 docs/CHANGELOG.md 里没有对应段落，先补 docs/CHANGELOG.md"

# Drop trailing blank lines; keep the section's own spacing untouched.
awk '
	{ line[NR] = $0; if ($0 !~ /^[[:space:]]*$/) last = NR }
	END { for (i = 1; i <= last; i++) print line[i] }
' "$tmp"

printf '\n## 制品\n\n'
printf "安装（脚本按 \`uname\` 选平台，校验 SHA-256 后装到 \`/usr/local/bin\`，不可写时退回 \`\$HOME/.local/bin\`）：\n\n"
printf '```sh\n'
printf 'curl -fsSL https://eomecon.com/silphium/install.sh | sh -s -- v%s\n' "$version"
printf '```\n'
printf '\nWindows（PowerShell）：\n\n'
printf '```powershell\n'
printf '$env:SILPHIUM_VERSION = "v%s"; irm https://eomecon.com/silphium/install.ps1 | iex\n' "$version"
printf '```\n'
printf '\nWindows 用户也可在 Git Bash 中运行上面的 curl 命令，或下载 `silphium_%s_windows_amd64.zip`，解压后将 `silphium.exe` 加入 PATH。\n' "$version"

if [ -f "$dist/checksums.txt" ]; then
	printf '\n| 文件 | SHA-256 |\n| --- | --- |\n'
	for f in "$dist"/silphium_*.tar.gz "$dist"/silphium_*.zip; do
		[ -f "$f" ] || continue
		name=$(basename -- "$f")
		# sha256sum writes "<hash>  <name>", some tools prefix the name with "*".
		sum=$(awk -v n="$name" '$2 == n || $2 == "*" n { print $1; exit }' "$dist/checksums.txt")
		[ -n "$sum" ] || sum='（checksums.txt 里没有这一项）'
		printf "| \`%s\` | \`%s\` |\n" "$name" "$sum"
	done
else
	printf "\n制品在 CI 的 Build artifacts 步骤里生成，本机没有 \`%s/checksums.txt\`，不列清单；\n" "$dist"
	printf '文件名与 SHA-256 见 release 页面的附件。\n'
fi
