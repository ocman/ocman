#!/usr/bin/env bash
# Self-test for go-test-packages.sh against a throwaway repository and a fake
# go binary that prints a prepared package list.
set -euo pipefail

script="$(cd "$(dirname "$0")" && pwd)/go-test-packages.sh"
tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT
# shellcheck disable=SC2046 # a hook may export paths of the real repository
unset $(git rev-parse --local-env-vars)

fail() {
	echo "go-test-packages self-test: $*" >&2
	exit 1
}

mkdir -p "$tmp/bin" "$tmp/repo/scripts"
cat >"$tmp/bin/go" <<'EOF'
#!/usr/bin/env bash
cat "$FAKE_GO_LIST"
exit "${FAKE_GO_STATUS:-0}"
EOF
chmod +x "$tmp/bin/go"
export PATH="$tmp/bin:$PATH" FAKE_GO_LIST="$tmp/list"

cp "$script" "$tmp/repo/scripts/"
cd "$tmp/repo"
git init -q
add() {
	mkdir -p "$(dirname "$1")"
	printf '%s\n' "${2:-package x}" >"$1"
}
add internal/a/a_test.go
add internal/b/c/c_test.go
add internal/a/testdata/mod/mod_test.go
add internal/tagged/t_test.go '//go:build tools'
add internal/gone/gone_test.go
git add .
rm -r internal/gone
add internal/new/new_test.go # not yet added

mod=github.com/ocman/ocman
full="$(printf '%s\n' "$mod/internal/a" "$mod/internal/b/c" "$mod/internal/new" "$mod/sdk/protocol")"
run() { ./scripts/go-test-packages.sh "$mod/sdk/protocol" 2>"$tmp/err"; }

printf '%s\n' "$full" >"$FAKE_GO_LIST"
got="$(run)" || fail "a complete list must pass: $(cat "$tmp/err")"
[ "$got" = "$full" ] || fail "stdout = $got"

for dropped in internal/a internal/b/c internal/new sdk/protocol; do
	printf '%s\n' "$full" | grep -v "/$dropped\$" >"$FAKE_GO_LIST"
	if run >/dev/null; then
		fail "a list without $dropped must fail"
	fi
	[ "$(tail -n 1 "$tmp/err")" = "$dropped" ] || fail "error does not name $dropped: $(cat "$tmp/err")"
done

printf '%s\n' "$full" >"$FAKE_GO_LIST"
if FAKE_GO_STATUS=1 run >/dev/null; then
	fail "a failing go list must fail"
fi

git rm -rq --cached . && rm -r internal
if run >/dev/null; then
	fail "a checkout without tests must fail"
fi

echo "go-test-packages self-test: ok"
