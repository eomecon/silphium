#!/bin/sh
# Resolve a SurrealDB binary, installing one if needed. Prints its path on
# stdout; progress goes to stderr so callers can do:
#   SURREAL_BIN=$(scripts/install-surreal.sh)
set -eu

if command -v surreal >/dev/null 2>&1; then
	command -v surreal
	exit 0
fi

if [ -x "$HOME/.local/bin/surreal" ]; then
	echo "$HOME/.local/bin/surreal"
	exit 0
fi

if command -v brew >/dev/null 2>&1; then
	echo "没有找到 surreal，尝试 brew install surrealdb/tap/surreal" >&2
	brew install surrealdb/tap/surreal >&2 || brew install surreal >&2 || true
	if command -v surreal >/dev/null 2>&1; then
		command -v surreal
		exit 0
	fi
	for candidate in /opt/homebrew/bin/surreal /usr/local/bin/surreal; do
		if [ -x "$candidate" ]; then
			echo "$candidate"
			exit 0
		fi
	done
fi

version="${SURREAL_VERSION:-v4.0.2}"
case "$(uname -s)-$(uname -m)" in
Darwin-arm64) asset="darwin-arm64" ;;
Darwin-x86_64) asset="darwin-amd64" ;;
Linux-aarch64 | Linux-arm64) asset="linux-arm64" ;;
Linux-x86_64) asset="linux-amd64" ;;
*)
	echo "不支持的平台: $(uname -s) $(uname -m)" >&2
	exit 1
	;;
esac

url="https://github.com/surrealdb/surrealdb/releases/download/${version}/surreal-${version}.${asset}.tgz"
tmp="var/tmp"
mkdir -p "$HOME/.local/bin" "$tmp"

echo "从 $url 下载 surreal $version" >&2
curl -fL -o "$tmp/surreal.tgz" "$url" >&2
tar xzf "$tmp/surreal.tgz" -C "$tmp" surreal >&2
mv "$tmp/surreal" "$HOME/.local/bin/surreal"
chmod +x "$HOME/.local/bin/surreal"

echo "$HOME/.local/bin/surreal"
