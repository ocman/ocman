#!/usr/bin/env bash
# Self-test for check-adr.sh against a throwaway repository.
set -euo pipefail

script="$(cd "$(dirname "$0")" && pwd)/check-adr.sh"
tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT

# Git hooks export GIT_DIR, which would redirect these commands to the real
# repository. Ignore the user's hooks and signing configuration too.
unset GIT_DIR GIT_WORK_TREE GIT_INDEX_FILE PR_TITLE
export GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_NOSYSTEM=1
export GIT_AUTHOR_NAME=t GIT_AUTHOR_EMAIL=t@example.com
export GIT_COMMITTER_NAME=t GIT_COMMITTER_EMAIL=t@example.com

cd "$tmp"
git init -q
mkdir -p docs/adr
echo one >docs/adr/0001-first.md
git add .
git commit -qm "chore: base"
git branch base

# check <pass|fail> <name> [PR title]: runs the guard, then resets the branch.
check() {
	local want="$1" name="$2" got=pass
	PR_TITLE="${3:-}" "$script" base >/dev/null 2>&1 || got=fail
	if [ "$got" != "$want" ]; then
		echo "check-adr self-test: $name: got $got, want $want" >&2
		exit 1
	fi
	git reset -q --hard base
}
commit() {
	git add -A
	git commit -q --allow-empty "$@"
}

check pass "empty branch"
commit -m "fix(web): a bug"
check pass "fix without a record"
commit -m "feat(web): a feature"
check fail "feature without a record"
commit -m "feat: unscoped"
check fail "unscoped feature without a record"
commit -m "refactor(api)!: drop a field"
check fail "breaking change without a record"
commit -m "fix: a bug" -m "BREAKING CHANGE: drops a field"
check fail "breaking footer without a record"
commit -m "fix: a bug" -m "BREAKING-CHANGE: drops a field"
check fail "hyphenated breaking footer without a record"
commit -m "docs: a guide" -m "Mentions a BREAKING CHANGE: inside a sentence."
check pass "breaking footer text inside a sentence"
commit -m "fix: a bug"
check fail "feature in the PR title only" "feat: a feature"

echo two >docs/adr/0002-second.md
commit -m "feat: a feature"
check pass "new record"
echo changed >docs/adr/0001-first.md
commit -m "docs: record"
commit -m "feat: a feature"
check pass "record edited in another commit"
git rm -q docs/adr/0001-first.md
commit -m "feat: a feature"
check fail "deleted record"
echo notes >docs/adr/notes.md
commit -m "feat: a feature"
check fail "file that is not a record"

commit -m "feat: a feature" -m "ADR-Unchanged: 0001 already covers it"
check pass "trailer naming a record"
commit -m "feat: a feature" -m "ADR-Unchanged: 0001"
check fail "trailer without a reason"
commit -m "feat: a feature" -m "ADR-Unchanged: 0009 no such record"
check fail "trailer naming a missing record"

if "$script" no-such-ref >/dev/null 2>&1; then
	echo "check-adr self-test: an unknown base must fail" >&2
	exit 1
fi
echo "check-adr self-test: ok"
