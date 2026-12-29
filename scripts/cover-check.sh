#!/usr/bin/env bash
# cover-check.sh — print per-package coverage from a Go coverage profile and
# fail when a package drops below its floor.
#
# Usage: scripts/cover-check.sh [coverage.out]
#
# The floors are deliberate: pure-logic and gateway packages hold a high bar
# (80%), terminal/transport code a moderate one, and process/database packages
# are not gated at all because their behavior needs real processes and a live
# SurrealDB. The total floor is a ratchet: raise it when the codebase rises.
set -euo pipefail

profile="${1:-var/coverage.out}"

if [ ! -f "$profile" ]; then
	echo "cover-check: no coverage profile at $profile (run: make cover)" >&2
	exit 1
fi

# "<package> <minimum percent>" ; total is a pseudo-package.
# Floors leave a margin for platform-dependent test coverage: some tests are
# guarded by runtime.GOOS, so a package can measure a point or two lower on
# Linux CI than on a developer's macOS machine.
floors="
internal/compress 80
internal/compact 70
internal/core 80
internal/extract 80
internal/gateway 80
internal/llm 80
internal/tools 75
internal/update 80
internal/transport/tui 75
internal/transport/cli 60
# The total includes process/database/CLI packages that have no per-package
# floor, so it tracks the whole tree rather than the gated core.
total 50
"

# Aggregate statements per package: block weight is the statement count on
# each profile line, covered when the execution count is > 0.
report=$(awk '
NR == 1 { next } # mode: line
{
	split($1, a, ":")
	file = a[1]
	sub(/\/[^\/]+$/, "", file)
	sub(/^github\.com\/eomecon\/silphium\//, "", file)
	stmts[file] += $2
	if ($3 > 0) covered[file] += $2
	totStmts += $2
	if ($3 > 0) totCovered += $2
}
END {
	for (p in stmts) printf "%.1f %d %d %s\n", 100 * covered[p] / stmts[p], covered[p], stmts[p], p
	if (totStmts > 0) printf "%.1f %d %d total\n", 100 * totCovered / totStmts, totCovered, totStmts
}' "$profile" | sort -k1,1n)

# Keep the total row out of the sorted package list; it goes at the bottom.
total_row=$(printf '%s\n' "$report" | awk '$4 == "total"')
packages=$(printf '%s\n' "$report" | awk '$4 != "total"' | sort -k1,1n)

printf '%-28s %8s %10s %7s\n' "PACKAGE" "COVERED" "STATEMENTS" "PERCENT"
fail=0
while read -r pct covered stmts pkg; do
	# Look up the floor for this package (exact match, or "total").
	floor=""
	while read -r name min; do
		[ -n "$name" ] || continue
		if [ "$name" = "$pkg" ]; then
			floor="$min"
			break
		fi
	done <<< "$floors"

	mark=""
	if [ -n "$floor" ] && awk -v p="$pct" -v m="$floor" 'BEGIN { exit !(p + 0 < m + 0) }'; then
		mark="  <-- below floor ${floor}%"
		fail=1
	fi
	printf '%-28s %8s %10s %6s%%%s\n' "$pkg" "$covered" "$stmts" "$pct" "$mark"
done <<< "$packages"

if [ -n "$total_row" ]; then
	read -r pct covered stmts _ <<< "$total_row"
	floor=$(awk '$1 == "total" { print $2 }' <<< "$floors")
	mark=""
	if [ -n "$floor" ] && awk -v p="$pct" -v m="$floor" 'BEGIN { exit !(p + 0 < m + 0) }'; then
		mark="  <-- below floor ${floor}%"
		fail=1
	fi
	printf '%-28s %8s %10s %6s%%%s\n' "total" "$covered" "$stmts" "$pct" "$mark"
fi

if [ "$fail" -ne 0 ]; then
	echo ""
	echo "cover-check: FAILED — one or more packages fell below their coverage floor" >&2
	exit 1
fi
echo ""
echo "cover-check: OK"
