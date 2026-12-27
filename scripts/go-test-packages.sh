#!/usr/bin/env bash
# Prints the import path of every ./internal/... package with tests, plus any
# extra packages given as arguments. Fails when `go list` leaves out an extra
# package, or an internal one that has test files in the checkout: a silently
# shorter list under-reports coverage and fails the ratchet for the wrong reason.
#
#   scripts/go-test-packages.sh [extra package ...]
set -euo pipefail

cd "$(dirname "$0")/.."

MODULE="github.com/ocman/ocman"

# The list is assigned before use on purpose: `set -e` does not fire on a
# command substitution used as an argument, which would hide a failing go list.
# Go 1.26 invokes an unavailable covdata tool for packages without test files.
pkgs="$(go list -f '{{if or .TestGoFiles .XTestGoFiles}}{{.ImportPath}}{{end}}' ./internal/... "$@")"

tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT
export LC_ALL=C

# Untracked test files count and deleted ones do not, so the check also holds
# before a commit. Files with a build constraint are left out: a package whose
# tests all have one may rightly be missing from the list.
tests='internal/*_test.go'
git ls-files --cached --others --exclude-standard -- "$tests" | sort -u >"$tmp/all"
{
	git ls-files --deleted -- "$tests"
	xargs grep -ls '^//go:build' <"$tmp/all" || true
} | sort -u >"$tmp/skipped"
comm -23 "$tmp/all" "$tmp/skipped" |
	sed -E -e 's|/[^/]*$||' -e '/\/(testdata|[_.][^/]*)(\/|$)/d' | sort -u >"$tmp/expected"
if [ ! -s "$tmp/expected" ]; then
	echo "go-test-packages: git lists no test files under internal/" >&2
	exit 1
fi

printf '%s\n' "$@" | sed -e '/^$/d' -e "s|^$MODULE/||" | sort -u - "$tmp/expected" >"$tmp/required"

printf '%s\n' "$pkgs" | sed "s|^$MODULE/||" | sort -u >"$tmp/listed"
missing="$(comm -23 "$tmp/required" "$tmp/listed")"
if [ -n "$missing" ]; then
	echo "go-test-packages: go list left out packages that have tests:" >&2
	printf '%s\n' "$missing" >&2
	exit 1
fi

printf '%s\n' "$pkgs"
