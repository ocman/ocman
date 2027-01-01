# Development and repository workflow

## Database isolation

Every development run that can write data or apply migrations must use a
disposable database isolated to the project and worktree or feature branch.
This includes startup, dev servers, scripts, migration commands and integration
tests. Startup may migrate automatically, so inspect resolved paths first.

- Never use the user's live database, a shared development database or another
  checkout's database. A different HTTP port does not isolate a database.
- The main checkout is the user's daily driver: its `make dev*` targets use the
  live application state and conversation history on purpose. Never start dev
  targets there; work in a linked worktree, where they default to
  `.dev/state.db` and `state_conv.db` in that checkout.
- Prefer existing database-path overrides. Use an ignored checkout-local path
  such as `.dev/<branch-key>/state.db`, with a collision-resistant branch key.
  Server databases need a separate database or schema for project, checkout and
  branch. Tests use temporary databases.
- Start empty with migrations and test fixtures. If realistic data is needed,
  use a database-consistent backup or export into the isolated target. Never
  blindly copy a running database or copy experimental state back to live data.
- Verify the effective paths of subprocesses and background services too. If
  there is no isolation override, add the smallest explicit override first.
  Never fall back to a shared default.
- Keep databases and credentials out of version control. Only migrate a live or
  shared target when the user explicitly requests that specific deployment.

## Dev ports are shared across checkouts

Database isolation does not isolate ports. The dev targets use fixed ports, and
`:8228` is also the default port of an installed ocman.

- `make dev`, `make dev-remote` and `make kill-dev` run `kill -9` on whatever
  listens on 8228, 8229, 8230 and the relay port (8231), and stop every `air`
  process on the machine, whichever checkout started it.
- `make dev-prod` and `make dev-prod-watch` skip that at startup, but on exit
  they also kill the listeners on 8228, 8229 and 8230.

Before running any of them, check the ports with
`lsof -nP -iTCP:8228-8231 -sTCP:LISTEN` and look for other runs with
`pgrep -lx air`. If either shows a process you did not start, ask the user
first. To run beside it, start a built binary with free `-addr` and `-mcp-addr`
ports and the isolated database paths described above.

## Tooling and commands

`mise.toml` pins the development tools, including `air`, `node`, `pnpm`,
`golangci-lint`, `protoc` and `hugo`. Run `mise install` if tools are missing.
Use `pnpm` for all Node commands. The Makefile and `make help` are authoritative.
Frontend dev targets install locked dependencies before starting. Direct
`pnpm build` or watcher-script runs require `pnpm install --frozen-lockfile`
in `frontend/` first after pulling dependency changes.

Frontend builds and lint use the pinned `tsrs` compiler in its default
compatibility mode. Keep `typescript` installed for tooling such as TypeScript
ESLint, for comparison checks with `pnpm exec tsc -b --force`, and for the
`make dev-prod-watch` type checker: `tsrs -b --watch` keeps memory from every
full rebuild, so do not switch the watcher back without measuring it.

`scripts/dev.sh` runs each job in its own session and process group and stops
the groups on exit. `scripts/dev-reap.sh`, run at every start and by
`make kill-dev`, stops what a killed run left behind in the same checkout. The
port and `air` cleanup around it is not limited to the checkout; see above.

```sh
make dev              # Air backend :8229 and Vite frontend :8228, with HMR
make dev-prod         # Air and Vite preview, manual frontend rebuild
make dev-prod-watch   # Air and Vite preview, automatic frontend rebuild
make dev-backend      # Air only
make dev-frontend     # Vite only
make dev-remote       # backend plus remote gRPC listener :8230
make kill-dev         # stop leftover dev jobs, every air process and all dev-port listeners
make build-desktop    # Wails desktop app in build/bin/
make proto            # regenerate gRPC stubs, requires protoc
make install-hooks    # pre-commit and pre-push hooks
make clean            # removes binary, tmp/ and static/assets/
make docs             # Hugo live reload, default :1313
make docs-build       # site/public
make otel-up          # local Grafana LGTM stack :3000/:4318
make otel-down
make otel-logs
make otel-reset       # also wipes persisted telemetry data
```

Conversation storage and ingestion are always enabled. In a linked worktree or
non-Git copy, backend dev targets default `OCMAN_STATE_DB` to `.dev/state.db`
(its directory also holds provider runtime state and artifacts) and
`OCMAN_CONVERSATIONS_DB` to `state_conv.db` in the checkout. In the main
checkout they set no default for either, so ocman uses `state.db` and
`state_conv.db` in `~/.local/share/ocman/`. Set either variable to override. Tests use temporary
stores; builds do not start ingestion. Native platform data is not covered:
`-db` pins the migrated OpenCode connection's database, but its other state is
still shared. Do not change `HOME` as a workaround.
Air must keep `clean_on_exit = false` in `.air.toml` (`make dev-remote` reuses
it): deleting `tmp/` also deletes history from older dev runs still using that
location. Preserve an existing `tmp/state_conv.db` with a SQLite-consistent
backup before changing its path; never silently replace it with an empty store.

Vite proxies `/api` to `localhost:8229`. Air rebuilds Go but does not rebuild
embedded frontend assets. Use Vite on `:8228`, or run `pnpm build` in `frontend/`
and trigger an Air rebuild to refresh the embedded bundle.

## Production build order

1. In `frontend/`, run `pnpm install --frozen-lockfile && pnpm build`.
2. At the repository root, run `go build -o ocman .`.

The frontend build writes to `internal/webui/static/`, which Go embeds. Build
the frontend first. Keep the tracked `robots.txt` placeholder so `go:embed
static/*` also works in a clean checkout. Hashed build assets stay gitignored.

## Forge and Git

Use the forge CLI that matches the `origin` remote: `tea` for Forgejo, `gh` for
GitHub. Run it inside the checkout so it detects the repository from `origin`;
do not hard-code a repository. With `tea`:

```sh
tea issues ls
tea issues create -t "title" -d "body"
tea issues close <id>
tea pulls ls
tea pulls create -t "title" -d "body"   # push the branch first
```

Before integrating a PR, select squash, rebase or fast-forward. Never use an
operation that creates a merge commit. Keep feature branches current by fetch
and rebase, not merge; do not force-push without explicit permission.
