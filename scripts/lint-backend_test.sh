#!/usr/bin/env bash
# Check the local Make recipe without starting the real linter.
set -euo pipefail

tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT
mkdir -p "$tmp/bin" "$tmp/sdk"
cp Makefile "$tmp/"

cat >"$tmp/bin/golangci-lint" <<'EOF'
#!/usr/bin/env bash
if [[ "$1" != run || " $* " != *' --allow-serial-runners '* ]]; then
	printf 'lint-backend: missing serial runner flag in %s\n' "${PWD##*/}" >&2
	exit 1
fi
printf '%s\n' "${PWD##*/}" >>"$LINT_CALLS"
EOF
printf '#!/usr/bin/env bash\nexit 0\n' >"$tmp/bin/go"
chmod +x "$tmp/bin/golangci-lint" "$tmp/bin/go"

PATH="$tmp/bin:$PATH" LINT_CALLS="$tmp/calls" make --no-print-directory -C "$tmp" lint-backend
printf '%s\nsdk\n' "${tmp##*/}" | diff -u - "$tmp/calls"
