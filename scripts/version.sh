#!/bin/sh
# Print the current version from the first release heading in docs/CHANGELOG.md.
set -eu

root=$(CDPATH='' cd -- "$(dirname -- "$0")/.." && pwd)
changelog=${1:-"$root/docs/CHANGELOG.md"}

[ -f "$changelog" ] || {
	echo "version: changelog not found: $changelog" >&2
	exit 1
}

version=$(awk '
	/^## [0-9]+\.[0-9]+\.[0-9]+([[:space:]]|$)/ {
		sub(/^## /, "")
		sub(/[[:space:]].*$/, "")
		print
		exit
	}
' "$changelog")

[ -n "$version" ] || {
	echo "version: no release heading in $changelog" >&2
	exit 1
}

printf '%s\n' "$version"
