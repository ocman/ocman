#!/usr/bin/env bash
# Require a design record for every feature: when a branch has a `feat` or
# breaking commit (`!` or a BREAKING CHANGE footer) or PR title, it must add
# or edit a docs/adr/NNNN-*.md file, or name an existing one in an `ADR-Unchanged: NNNN reason` trailer.
# See .agents/design-records.md.
#
# Usage: check-adr.sh [base-ref]   (default origin/main)
# Optional env: PR_TITLE, checked like a commit subject because a squash
# merge uses it as one.
set -euo pipefail

base="${1:-origin/main}"
cd "$(git rev-parse --show-toplevel)"

# Assign first: a bad base ref must fail here, not look like an empty branch.
subjects="$(git log --format=%s "$base..HEAD")"
bodies="$(git log --format=%b "$base..HEAD")"
records="$(git diff --name-only --diff-filter=AMR "$base...HEAD" -- docs/adr)"
trailers="$(git log --format='%(trailers:key=ADR-Unchanged,valueonly)' "$base..HEAD")"

# The footers are the ones scripts/release-tag.sh counts as breaking.
features="$({
	printf '%s\n' "${PR_TITLE:-}" "$subjects" |
		grep -E '^(feat(\([^)]*\))?!?|[a-z]+(\([^)]*\))?!):' || true
	printf '%s\n' "$bodies" | grep -E '^BREAKING[ -]CHANGE:' || true
})"
if [ -z "$features" ]; then
	echo "check-adr: no feature commits"
	exit 0
fi

if printf '%s\n' "$records" | grep -Eq '^docs/adr/[0-9]{4}-[^/]+\.md$'; then
	echo "check-adr: ok"
	exit 0
fi

while read -r number reason; do
	[ -n "$number" ] || continue
	if [[ "$number" =~ ^[0-9]{4}$ ]] && [ -n "$reason" ] &&
		compgen -G "docs/adr/$number-*.md" >/dev/null; then
		echo "check-adr: ok, covered by ADR $number"
		exit 0
	fi
	echo "check-adr: ignoring 'ADR-Unchanged: $number $reason': it needs an existing record number and a reason" >&2
done <<<"$trailers"

{
	echo "check-adr: these changes need a design record in docs/adr/:"
	printf '%s\n' "$features" | sed 's/^/  /'
	echo "Update the feature's record, or add one if it has none. See .agents/design-records.md."
} >&2
exit 1
