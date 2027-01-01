---
title: Contributing
weight: 7
---

Ocman is developed at [github.com/ocman/ocman](https://github.com/ocman/ocman).
Submit pull requests there and check its
[issues](https://github.com/ocman/ocman/issues) before opening a new one.

## Reporting bugs and requesting features

For bugs, include steps to reproduce, expected and actual behavior, your
ocman and agent versions, OS, and browser. Mention whether you use the
web UI or desktop app and whether a remote machine is involved. Include
relevant logs or screenshots, with tokens and private session content removed.

For feature requests, describe the problem you want to solve, your proposed
behavior, and any workarounds you have tried. Discuss larger changes in an
issue before implementing them.

## Architecture

Ocman serves an embedded React SPA from one Go binary. Platform adapters own
agent execution and history ingestion; application browsing reads retained
conversation history. Host operations route to the machine that owns the
project. See [Architecture](architecture.md) for the full diagrams and
[Session and event architecture](architecture-events.md) for event contracts.

```mermaid
flowchart LR
    Browser[React SPA] --> Server[HTTP, SSE and feature modules]
    Server --> Platforms[Canonical platform adapters]
    Platforms --> History[(state_conv.db)]
    Native[OpenCode, Claude Code and Codex] -->|ingestion| History
    Platforms -->|live actions| Native
    Server --> State[(state.db)]
    Server --> Host[hostsvc.Host]
    Host --> Local[Local git, tmux and filesystem]
    Host --> Remote[Remote owner over gRPC]
```

## Project structure

| Path | Responsibility |
| --- | --- |
| `main.go`, `internal/app/` | Entrypoint, flags, startup, database selection and application composition |
| `frontend/`, `frontend/e2e/` | React/TypeScript/Vite SPA and mocked Playwright suite |
| `internal/server/`, `internal/module/` | HTTP/static serving, feature composition, module lifetimes and event bus |
| `internal/platforms/` | Shared contracts, canonical adapters and OpenCode, Claude Code and Codex integrations |
| `internal/hostsvc/`, `internal/remote/` | Owner-routed host operations and remote gRPC transport |
| `internal/sessionsvc/`, `internal/sessionlifecycle/` | Shared session mutations and prepare/start lifecycle |
| `internal/db/` | Read-only OpenCode queries and shared analytics query adapters |
| `internal/state/` | Writable application state, settings and module schemas |
| `internal/statev2/`, `internal/conversationingest/` | Durable conversations, ingestion checkpoints, search and analytics projections |
| `internal/sidebar/` | Compact stored session-list reads |
| `internal/ocruntime/`, `internal/tmux/` | Managed runtime lifecycle and tmux process control |
| `internal/tasksvc/`, `internal/taskmod/` | Background work and task progress APIs |
| `internal/plugins/`, `internal/pluginsmod/`, `sdk/plugin/` | Native plugin protocol, management and SDK |
| `internal/webui/static/` | Embedded Vite output; build frontend before Go |
| `docs/`, `site/`, `spec/` | Published documentation, Hugo configuration and feature designs |

Repository contributors and coding agents should also read `AGENTS.md` and
its task-specific `.agents/` guides before changing an area.

## Development

### Requirements

- The Go version required by `go.mod` (currently Go 1.26.12).
- Node.js and pnpm versions pinned in `mise.toml` and `frontend/package.json`.
- [mise](https://mise.jdx.dev/) for the pinned tools (`mise install`).
- tmux on the owning machine for managed agents and in-app terminals.
- Hugo for documentation builds, also pinned in `mise.toml`.

Use pnpm for Node commands and keep `pnpm-lock.yaml` current.

Fork the repository, clone your fork, and create a branch from the latest
`main`. From the repository root:

```sh
mise install
pnpm --dir frontend install --frozen-lockfile
```

### Database isolation before startup

Development must use disposable databases isolated to this checkout and branch.
A different port does not isolate data. Tests already use temporary stores.

In a linked Git worktree, backend `make dev*` targets default `OCMAN_STATE_DB`
to `.dev/state.db` and `OCMAN_CONVERSATIONS_DB` to `state_conv.db` in the
checkout. The main checkout sets no default and uses the live `state.db` and
`state_conv.db` in `~/.local/share/ocman/`, so develop in a worktree. Set either
variable to override. Native platform data is not isolated: point `-db` or
`OPENCODE_DB` at a disposable OpenCode database when the run may write to it.
See `.agents/development.md` for the repository's isolation rules.

#### Move history out of an older main checkout

Dev runs in the main checkout used to keep conversation history in
`state_conv.db` at the checkout root. Ocman no longer looks there: without the
steps below it starts a new history, which lacks conversations already deleted
from their platform. The old file is left alone.

To keep using the old file where it is, start with its path:

```sh
OCMAN_CONVERSATIONS_DB="$PWD/state_conv.db" make dev
```

To move it, stop ocman and run this from the main checkout. `lsof` must print
nothing, and `ls` must find no files:

```sh
lsof state_conv.db
ls ~/.local/share/ocman/state_conv.db*
```

Then copy it with SQLite, which includes data still in the `-wal` file. The
original stays as the backup, so this needs as much free disk space again:

```sh
(umask 077 && sqlite3 state_conv.db ".backup '$HOME/.local/share/ocman/state_conv.db'") &&
  sqlite3 -readonly ~/.local/share/ocman/state_conv.db 'PRAGMA quick_check'
```

It must print `ok`. Stop here if it prints anything else or nothing.

Start ocman and check that your older conversations are there before you delete
the original. If `ls` did find a `state_conv.db`, do not overwrite it or try to
merge the two. Keep using the old file with the override above, or, with ocman
stopped, first move the existing `state_conv.db`, `state_conv.db-wal` and
`state_conv.db-shm` together into another directory.

### Commands

The Makefile and `make help` are authoritative.

| Command | Description |
| --- | --- |
| `make dev` | Air backend on :8229 and Vite HMR on :8228 |
| `make dev-prod` | Air backend and Vite preview of a one-time production build |
| `make dev-prod-watch` | Air backend and Vite preview with automatic rebuilds; manually refresh the browser |
| `make dev-backend` | Air backend only, :8229 |
| `make dev-frontend` | Vite only, :8228; API calls proxy to :8229 |
| `make test` | Go, Vitest and development-script tests |
| `make test-e2e` | Build frontend and run the separate Playwright suite |
| `make test-all-fast` | Go, frontend and Playwright in parallel, each stopping at its first failure |
| `make lint` | golangci-lint (including govet), TypeScript, ESLint, Stylelint and repository guards |
| `make build` | Frontend build followed by Go binary build |
| `make docs-build` | Build the published documentation into `site/public/` |
| `make clean` | Remove the binary, `tmp/` and embedded frontend assets; older dev history may still be under `tmp/` |

Vite preview has no HMR. Air rebuilds Go but does not rebuild embedded frontend
assets. Use Vite for frontend iteration or rebuild the frontend before rebuilding
Go. Keep the tracked `internal/webui/static/robots.txt` placeholder so clean
checkouts can compile the embed declaration.

## Tests and coverage

Go tests live beside their code; frontend unit tests use Vitest. Playwright
specs in `frontend/e2e/` mock the API and run in parallel against a frontend-only
server, without starting the backend or real agents. CI runs all three suites.

New behavior needs tests, and bug fixes need a regression observed failing
before the fix. For code changes, run relevant tests and `make lint`; before
committing, collect coverage and compare it with the baseline as described in
`.agents/testing.md`. Coverage must not drop. Documentation-only changes need
link checks and `make docs-build` when published content changes.

### Homepage browser checks

The homepage has a separate Playwright suite. It starts only Hugo, not the
application backend or any agent processes, and needs no databases.

```sh
cd frontend
pnpm exec playwright test --config playwright.docs.config.ts
```

Install Chromium first with `pnpm exec playwright install chromium` if needed.
The suite checks feature-tab switching, deep links, image and link targets, keyboard access,
mobile layout, device motion preferences and navigation with JavaScript disabled.
Homepage styles live in `site/assets/css/home.css` and `home-motion.css` and
load only on the homepage. `site/assets/js/home-motion.js` updates the parallax
transforms once per animation frame during scrolling, including on phones and
shorter windows. The system's reduced motion preference disables parallax,
smooth scrolling and tab transitions. Anchor links work without JavaScript.
`site/assets/js/home-tabs.js` turns the chapter links into accessible tabs.
Only the selected feature is shown, without scrolling the page on selection.
Without JavaScript, the same links navigate to the complete feature tour.

## Pull requests

- Keep each pull request focused on one change and link the related issue.
- Follow the surrounding code's naming and structure. Keep the frontend
  platform-agnostic and route host operations through `hostsvc.Host`.
- Add tests as described above; coverage must not drop.
- Update user-facing documentation in `docs/` when behavior changes. Update
  [architecture diagrams](architecture.md) when their components or data flows
  change.
- Add a design record in `docs/adr/` for a new feature, and update the existing
  one when behavior or the way something works changes. `make adr-check` runs
  the check that CI applies to feature commits.
- Run `make test` and `make lint`. Run `make test-e2e` for browser workflow
  changes and `make build` for build or packaging changes.
- Describe what changed and how you verified it. Include screenshots for
  visible UI changes.

## Platform-agnostic frontend

Gate UI behavior through `/api/capabilities` and `useCapabilities()`, rather
than platform-name comparisons. Reuse the shared controls and design tokens.
Feature pages, navigation and settings register in `frontend/src/features/`.

## Forge workflow

Use the forge CLI that matches the `origin` remote, `tea` for Forgejo or `gh`
for GitHub, and let it detect the repository from `origin`. Keep history
linear: fetch and rebase; integrate pull requests by squash, rebase or
fast-forward. Never create merge commits or force-push without explicit
permission.
