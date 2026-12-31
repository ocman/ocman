# Repository map

This guide says where to start, which package owns shared data, and what is easy
to get wrong. It does not list every package. Get that list from the code:

```sh
go list -f '{{.ImportPath}}: {{.Doc}}' ./internal/... ./cmd/... | rg -i <word>
go doc ./internal/<package>
```

Give every new package a `// Package …` comment that states what it owns, and
document behavior there or in the topic guides, not here. Architecture diagrams
live in `docs/other/architecture.md` and the companion and feature pages it
links to; update them with changes to packages, dependencies, adapter boundaries
or browser/backend data flows.

## Where to start

| Area | Start in | Guide |
| --- | --- | --- |
| Startup, flags, DB selection | `internal/app/run.go`, `internal/configfile` | [development.md](development.md) |
| Feature registry, HTTP serving, wiring | `internal/server/modules.go`, `internal/module`, `internal/httpx` | [backend.md](backend.md) |
| Platform adapters | `internal/platforms/{opencode,claude,codex,antigravity,grok,junie,kiro,copilot}`, `internal/platforms/owned` | [platforms.md](platforms.md) |
| Backend protocol, managed runtimes | `internal/providerprotocol`, `internal/providersupervisor`, `internal/ocruntime` | [platforms.md](platforms.md) |
| Host, git, terminals, remotes | `internal/hostsvc`, `internal/remote`, `internal/gitexec`, `internal/term` | [remotes-and-forges.md](remotes-and-forges.md) |
| Session creation, sending, queues | `internal/sessionlifecycle`, `internal/sessionsvc`, `internal/queuesvc`, `internal/queuemod` | [sessions.md](sessions.md) |
| Side questions (`/btw`) | `internal/asides`, `internal/server/asides_module.go`, `internal/transcriptbrief` | [sessions.md](sessions.md) |
| Session identity, history, live events | `internal/sessioncatalog`, `internal/statev2`, `internal/conversationingest`, `internal/convstream`, `internal/sidebar` | [sessions.md](sessions.md) |
| Permissions and auto-approval | `internal/permissions`, `internal/autoapprove` | [sessions.md](sessions.md) |
| Projects, PRs and issues | `internal/projectsmod`, `internal/projectforge`, `internal/forge`, `internal/prworkflow` | [remotes-and-forges.md](remotes-and-forges.md) |
| Factory plugin | External plugin; Ocman hosts it through `internal/pluginsmod` | [Factory](../docs/features/factory.md) |
| Plugins | `sdk/protocol`, `sdk/plugin`, `internal/pluginsmod`, `internal/plugininstall`, `internal/pluginmanifest`, `examples/ocman-plugin-*` | [plugins.md](plugins.md) |
| MCP, routines, webhooks | `internal/mcp`, `internal/routines`, `internal/webhook` | [integrations.md](integrations.md) |
| Artifacts, sharing, previews | `internal/artifacts`, `internal/sharing`, `internal/share`, `internal/relay`, `internal/previews` | [integrations.md](integrations.md) |
| Analytics and telemetry | `internal/analytics`, `internal/analyticsdata`, `internal/telemetry` | [integrations.md](integrations.md) |
| Diagnostics report, log file, request IDs | `internal/diagnostics`, `internal/app/logfile.go`, `internal/httpx/requestid.go` | [backend.md](backend.md) |
| Dashboard | `frontend/src` | [frontend.md](frontend.md) |

## Ownership that package names do not show

- `internal/db` is read-only: OpenCode's database and analytics queries.
  `internal/state` is ocman's writable store.
- Favorites, archive, snooze, queue and plugin conversation tables stay
  in `internal/state`, although their feature modules own the routes and workers.
- `internal/sessionrecovery` has no workers and its queries stay in
  `internal/state`. Claude supervisor recovery stays in the Claude adapter.
- The projects index loop stays in `internal/server`, not `projectsmod`.
- `internal/remotesmod` owns only remote management over HTTP. The connection
  manager, gRPC transport and Host router stay in core.
- `internal/remote` receives a narrow webhook interface, never a module import.
- `internal/autoapprove` owns its routes, judge settings and headless watcher;
  the server composes its dependencies in `autoapprove_engine.go`.
  `internal/inbox` owns permission notifications and their resolution.
- `internal/share` holds sharing encryption and protocol, `internal/sharing` the
  feature module, and `internal/relay` the server run by `cmd/ocman-relay`.

## Traps

- `internal/sidebar` must not do accounting or platform RPCs during a request.
- Automatic session naming must never send a command into the conversation or
  overwrite a manual name.
- Wails links only with `-tags gui`.
- Regenerate gRPC stubs with `make proto`; never edit them by hand.
- `internal/webui/static` is generated; keep its tracked `robots.txt`.

## Documentation and deployment

- `docs/` contains the published documentation, organized as `introduction/`,
  `features/`, `configuration/`, `faq/` and `other/`. Chapters have `_index.md`;
  `title` and `weight` front matter drive navigation. `docs/adr/` (design
  records) and `docs/agents/` (agent skill docs) are excluded from the site.
- `site/` contains Hugo/Hextra config, templates and landing page. `hugo.toml`
  mounts `docs/` read-only; do not create a second copy of its content.
- `spec/` holds detailed designs and acceptance criteria. Link to it rather
  than copying specs into agent instructions.
- `deploy/` holds Caddy, the relay Dockerfile and OTEL Compose config. Relay
  Docker builds use the repository root as context. Caddy uses `tailscale cert`
  and `OCMAN_CADDY_HOST`; telemetry volumes point to `observability/`.
