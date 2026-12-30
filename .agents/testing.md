# Testing and verification

Tests live alongside code as `*_test.go` and `*.test.ts(x)`. Prefer table-driven
Go tests. Use temporary databases. Never launch a real agent binary in platform
tests. Reuse the shared helpers instead of writing new ones:

- `internal/platforms/platformtest.Fake` is a configurable `platforms.Platform`;
  the server's `fakePlatform` aliases it.
- `internal/module/moduletest` mounts a module (`Mount`, `Router`) and serves
  one request (`Do`). Server tests mount one module with the real guards
  through `serveModule`, or the full table through `mustRoutes`/`serveRoutes`.
- `internal/state/statetest` opens migrated state databases; server tests pass
  `ModuleSchemas()...`.

## Host isolation

`server.New`, `local.New` and `ocruntime.NewNativeRuntime` default to the real
tmux runtime on the `ocman-agents` server. An agent shell inside ocman inherits
`TMUX`, `OPENCODE_DB` and the real `HOME`, which name the live OpenCode
session, so an unisolated test's stop kills the user's server. Every package
whose tests build a real server, host or runtime must call
`testutil.IsolateHost()` first in `TestMain`. It points `HOME` and
`TMUX_TMPDIR` at a temporary directory and unsets `XDG_*`, `TMUX*` and
`OPENCODE_*`. Add it to any new package that does this.
`internal/server/tmux_isolation_test.go` is the regression test.

Provider-runtime tests use `testutil.InstallProviderTmux`, which puts each fake
supervisor and its children in a private process group and stops the whole group
at cleanup. Keep its immutable group PID records after simulating supervisor
crashes so cleanup can still find orphaned children. Probe-error tests must inject
a fake runtime, not rely on isolation to make launching a real agent safe.

## Required behavior coverage

- Test new functions, branches, loops, parsers and money/security paths in the
  same PR. Existing tests are not a substitute for new behavior coverage.
- For a bug fix, write a reproducer first and observe it fail on the unpatched
  code. Apply the fix, confirm it passes, and state the red/green result in the
  PR. A fix without the failing-first check is incomplete.
- Coverage must not drop. CI allows only 0.1% slack on total Go or frontend line
  coverage. Never lower the baseline to make a change pass.
- Before committing, run `make coverage-local SUITE=go` or `SUITE=frontend` for
  the touched side. It collects coverage, fetches the baseline from `gh-pages`
  and compares them; the pre-push hooks run the same command. If the output says
  the baseline is missing, nothing was compared. At minimum, run `go test -cover ./...` for Go or
  `pnpm test -- --coverage` in `frontend/`. Confirm a nonnegative coverage delta;
  add tests if coverage drops.

## Local commands

```sh
make test             # Go, Vitest and development-script tests
make test-backend     # go test ./... in the root and the nested sdk/ module
make test-frontend    # vitest run
make test-race        # go test -race ./internal/...
make test-fuzz        # every Fuzz* target for 10 seconds
make test-e2e         # build frontend, then Playwright
make test-all-fast    # backend, frontend and e2e in parallel; each stops at its first failure
make coverage-local SUITE=go        # collect, fetch the baseline and compare
make coverage-local SUITE=frontend
make coverage SUITE=go              # collect only
make coverage-check SUITE=go BASELINE_DIR=<baseline>   # compare only
make lint
```

`make lint` runs golangci-lint (which includes govet) for the root and `sdk/`
modules (including the rule keeping host helpers behind `hostsvc.Host`), `go mod
tidy -diff` in `sdk/`, TypeScript, ESLint (including repository rules against
platform-identity checks and raw settings rows), the React Compiler check,
Stylelint, the generated A2UI catalog check, the CSS token guard and self-tests
for the fuzz and SDK release scripts. Install golangci-lint.
See `.golangci.yml` and `spec/ci-coverage-ratchet/` for the configuration.
When checkouts share a temporary directory, golangci-lint runs one at a time.
`make lint` waits silently for the other checkout's lint to finish.

The React Compiler silently skips functions it cannot handle, so
`pnpm lint:compiler` compares skips per file with
`frontend/react-compiler-baseline.json`. Fix the construct it names rather than
raising the baseline; run `pnpm lint:compiler --update` after removing a skip.
Keep `@babel/core` on 7 until the compiler supports Babel 8, where it skips
every function that destructures a default value.

## CI

The authoritative workflow is `.forgejo/workflows/ci.yml`. Keep workflows in
`.forgejo/workflows/` so the GitHub mirror does not run them. The one exception
is `.github/workflows/release.yml`, which publishes nightly and stable releases
from the mirror; see `docs/other/releases.md`. Preserve Forgejo-aware setup and
`FORGEJO_API_URL` handling.

- Frontend checks ESLint, `pnpm exec tsrs -b`, guard scripts,
  Vitest coverage and the coverage baseline.
- Backend checks golangci-lint, production linking with `go build -o /dev/null
  .`, the packages outside `internal/`, internal package coverage and the
  coverage baseline. Coverage collection fails when `go list` leaves out the SDK
  protocol package or an internal package with a test file that has no
  `//go:build` line.
- Design Record runs only on PRs and requires a `docs/adr/` change for features;
  see [design-records.md](design-records.md).
- Playwright runs Chromium against the built Vite bundle.

The weekly `.forgejo/workflows/fuzz.yml` workflow runs `scripts/fuzz_test.sh`
before fuzzing. This self-test uses a fake Go command and does not run in
regular CI. On failure the workflow uploads `internal/**/testdata/fuzz/`, where
Go writes crashing inputs.

## E2e runs

Specs mock `/api` through `frontend/e2e/fixtures.ts` and run fully parallel,
so a spec must not depend on another's state. The Playwright server listens on
a port derived from the checkout path and never reuses a running server; see
`frontend/playwright.config.ts` for `E2E_WORKERS`, `E2E_PORT` and the other
overrides. Wait for the state a user would see, not a fixed delay.

## E2e locators

In `frontend/e2e/`, prefer these locators in order:

1. ARIA roles, labels and visible text through `getByRole`, `getByLabel` or
   `getByText`.
2. `data-testid` for structural or state elements without an accessible name.
3. CSS classes only as a last resort.

When repairing a class-based locator, replace it with a role or test ID rather
than patching the class name. Add test IDs for structural elements that e2e
tests need to target.
