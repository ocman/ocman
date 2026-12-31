# Project instructions

Ocman is a Go backend and React/TypeScript dashboard for OpenCode, Claude Code,
Codex, Antigravity, Grok, Junie, Kiro and GitHub Copilot sessions. It supports local and remote machines through
shared adapters.

## Rules for every task

- Use the forge CLI that matches the `origin` remote, `tea` for Forgejo or `gh`
  for GitHub, for issues and pull requests. Let it detect the repository from
  `origin`; do not hard-code a repository. Track engineering plans in Factory
  instead, as described in [docs/agents/issue-tracker.md](docs/agents/issue-tracker.md).
- Keep Git history linear. Fetch and rebase instead of merging. Never create
  merge commits, use `git pull` without `--rebase`, use `--rebase-merges`, or
  force-push without explicit permission. Integrate PRs by squash, rebase or
  fast-forward only.
- Never run development code against live, shared or another checkout's writable
  databases. Use disposable databases isolated to this project and worktree or
  branch, verify the effective paths before startup, and use temporary databases
  in tests. A different port is not database isolation. Read the development
  guide before starting any process that can write data or apply migrations.
- `make dev*` targets can kill processes outside your checkout, including the
  user's running ocman. Read the port warning in the development guide first.
- Use `pnpm` for Node commands, not `npm`. Versions are pinned in `mise.toml`
  and `frontend/package.json`.
- Keep changes small and consistent with surrounding code. New behavior needs
  tests; bug fixes need a regression test observed failing before the fix.
  Coverage must not drop. Do not lower the coverage baseline.
- **Required: keep the design records in `docs/adr/` current.** Before changing a
  feature, read its record. A new feature needs a new record; a change in
  behavior or in how something works must update the existing record in the same
  PR, whatever the commit type. The task is not done without it. Never invent
  the reasons: ask the user when they are not documented. Follow the
  [design record guide](.agents/design-records.md).
- Route session work through `platforms.Platform` and host/directory work through
  `hostsvc.Host`. Explicit remote owners must fail closed when disconnected.
- Keep the frontend platform-agnostic. Gate behavior through capabilities, not
  platform identity. Reuse shared UI components and existing design tokens.
- Never introduce rounded borders or corners unless the user explicitly asks for them.
- Never edit a shipped migration. Append new migrations to the owning sequence.

## Common commands

```sh
make help             # authoritative target list
make test             # Go and frontend tests
make lint             # Go, TypeScript, ESLint and repository guards
make build            # build frontend, then embed it in the Go binary
make docs-build       # build the documentation site
```

For code changes, run the relevant tests and `make lint`; run the coverage
checks described in the testing guide before committing. For documentation-only
changes, check links and build the site when changing published `docs/` content.
Always run `make adr-check` after committing; it must pass before you push or
open a PR.

## Read the guidance for your task

Before changing an area, read the matching files below. These are repository
instructions, not optional background. Paths are relative to the repository
root. Read only the files relevant to the task, following their links as needed;
do not load the whole folder. Markdown links do not automatically load files.

| Task | Read |
| --- | --- |
| Setup, dev servers, builds, database isolation, forge operations | [.agents/development.md](.agents/development.md) |
| Tests, coverage, CI or verification | [.agents/testing.md](.agents/testing.md) |
| Finding where code lives, data ownership or architecture documentation | [.agents/repository.md](.agents/repository.md) |
| Go modules, routes, workers, events or persistence | [.agents/backend.md](.agents/backend.md) |
| React, UI, routing, settings or browser state | [.agents/frontend.md](.agents/frontend.md) |
| Adding or changing a page's layout, actions or UX | [.agents/page-design.md](.agents/page-design.md) |
| Platform adapters (OpenCode, Claude, Codex, Antigravity, Grok, Junie, Kiro, Copilot) or runtimes | [.agents/platforms.md](.agents/platforms.md) |
| Session creation, drafts, worktrees, permissions, status or queues | [.agents/sessions.md](.agents/sessions.md) |
| Remote ownership, projects, PRs or issues | [.agents/remotes-and-forges.md](.agents/remotes-and-forges.md) |
| Plugin protocol, SDK, panes or conversation delivery | [.agents/plugins.md](.agents/plugins.md) |
| MCP, routines, webhooks, artifacts, sharing or security | [.agents/integrations.md](.agents/integrations.md) |
| Adding a feature, or changing behavior or how something works | [.agents/design-records.md](.agents/design-records.md) |
| Product copy, terminology or UI labels | [GLOSSARY.md](GLOSSARY.md) |
| Factory, permission or plugin concepts and design decisions | [CONTEXT.md](CONTEXT.md) and the relevant records in [docs/adr/](docs/adr/) |

## Maintaining these instructions

- Keep this file short. Put task-specific rules in the matching `.agents/` file
  and keep the reading table current when adding or renaming a guide.
- Keep each rule in one topic file. Root safety rules are summaries; topic files
  supply details, not conflicting exceptions.
- Link to existing `docs/`, `spec/`, package READMEs and build configuration
  rather than copying their full contents. Instructions describe constraints
  and non-obvious behavior, not a change log or an exhaustive feature catalog.
- Use explicit paths and runnable commands. Remove stale guidance when behavior
  changes. Do not add a wildcard instruction import that loads every guide.
- When architecture changes, update the affected diagram and bullet list in
  `docs/other/architecture.md`, or the companion or feature page it links to,
  in the same PR. This includes new or merged
  packages, external dependencies, adapter boundaries and browser/backend flows.
  Keep diagrams near ten blocks and put detail in the accompanying prose.
