---
title: Architecture
weight: 6
---

## Introduction

Ocman is a single Go binary that serves a React SPA and acts as a control
plane for coding-agent sessions. The main diagrams cover the system context
(what ocman talks to), the backend composition (the Go packages), the
session/event data flow, frontend composition, and plugin action flow. Detail
lives in the text below each diagram. [Session and event data
flow](architecture-events.md) and [Conversation history and session
identity](architecture-history.md) expand on the core data paths, and
feature-specific designs live on their feature pages.

[Usage collection](../features/usage-collection.md) describes opt-out daily
installation reporting, distinct from user-configured diagnostic OpenTelemetry.

```mermaid
flowchart LR
    UI[Foreground UI time] --> Analytics[analytics credit]
    Analytics --> Reporter[usagecollection worker]
    Settings[Privacy settings] --> Reporter
    Reporter -->|ID, UTC day, release version| Relay[relay /v1/usage]
    Relay --> Forwarder[usageforward OTLP logs]
    Forwarder --> Backend[Operator OTEL backend]
```

- `internal/usagecollection` owns the local ID, daily acknowledgement, pending
  date and opt-out setting. It reads no conversation or account data.
- `internal/usagewire` bounds and validates the three-field report.
- `internal/relay` rate-limits requests and forwards usage and separate IP
  security events through `internal/usageforward`, without local usage storage.
  The OTEL backend owns distinct-installation queries, access and retention.

[Named platform connections](architecture-platform-connections.md) describes
owner-local persistence, setup, startup composition and connection-scoped session
routing.

New conversations persist an application draft and accepted first prompt before
native setup. The same Ocman ID stays in the route and sidebar when the owner
binds a native execution. The [session/event flow](architecture-events.md)
describes asynchronous setup, delivery receipts and held follow-ups.

## 1. System context

Everything external that the ocman process touches.

```mermaid
flowchart LR
    Browser[Browser SPA<br/>REST + SSE] --> Ocman[ocman<br/>Go binary :8228<br/>embedded public assets]
    Agent[Local MCP clients] -->|/mcp| Ocman
    Ocman -->|HTTP/SSE or CLI protocols| Platforms[Local OpenCode, Claude Code,<br/>Codex, Antigravity, Grok,<br/>Junie, Kiro and GitHub Copilot]
    Platforms --> Native[(Native databases,<br/>transcripts and rollouts)]
    Native -->|owner-local ingestion| Ocman
    Ocman --> Stores[(state.db + state_conv.db<br/>runtime state, encrypted secrets and history)]
    Ocman <-->|startup migration and setting reads/writes| Config[config.yaml<br/>declarative settings and secret references]
    Ocman -->|owner-routed execution| Tools[git, tmux and host tools]
    Browser -->|virtual one-off project or Option+O, then normal draft| Ocman
    Browser -->|Activity resources, sidebar machine usage<br/>and durable session background-count reads| Ocman
    Ocman <-->|supervised NDJSON,<br/>UI bundles, scoped sessions and tool callbacks| Plugins[Trusted native plugins]
    Plugins -.->|standard asset/read: inert SVG icons| Ocman
    Ocman -->|bounded HTTP + Web Push| Services[Forge, preview, reviewer<br/>and notification services]
    Ocman <-->|authenticated gRPC:<br/>sessions, PR workflows, tasks,<br/>resource streams and machine stats| Remotes[Remote ocman instances]
    Ocman -->|encrypted shares + webhook poll| Relay[ocman-relay]
    Ocman -.->|OTLP when configured and allowed at startup| Otel[Telemetry collector]
```

- MCP session creation resolves hidden per-call caller context from the local
  session catalogue, separately from destination routing. OpenCode supplies native
  request metadata; managed Claude, Codex, Antigravity, Grok, Junie, Kiro and GitHub Copilot sessions use session-specific MCP
  headers. Indexed identity reads avoid conversation scans and runtime probes.
  Unproven context blocks creation. See [MCP caller provenance](../features/mcp.md#sessions).
  Every MCP tool call passes one middleware that accepts only Ocman session IDs
  in `session_id` and `parent_session_id`, except the caller's own native ID,
  which it replaces with the caller's Ocman ID.
  A second middleware applies the calling session's permission rules to ocman's
  own tools. See [withheld tools](../features/mcp.md#tools-a-session-may-not-use).
- **Plugin-owned session tools.** The session broker pins deny-all permissions
  with one MCP dispatcher exception. Short-lived bindings route bounded tool
  calls back to the owning plugin, rechecking grants before dispatch. Plugin
  code owns validation and operation semantics. See [session tools](../features/session-tools.md).
- **Plugin agent tools.** Approved `tool.v1` plugins declare tools that the
  plugins module mirrors into the shared MCP server before each list and call.
  Built-in tools win name collisions. Each call is validated against the
  declared schema, authorized under the plugin lifecycle lock and rechecked on
  return. Consent requests are held in memory and decided only in the browser,
  in a card under the tool call or in Settings. Tools are owner-local. See
  [plugin agent tools](../features/plugin-agent-tools.md) and ADR 0012.
- **Prepared source sessions.** Plugins may prepare source under their private
  model workspace and request a read-only session with the separately approved
  `session.source` grant. The owner resolves a contained subpath and pins exact
  file-read permissions before creation and prompt delivery. Approved plugins can
  follow up on their latest completed turn through the same session queue, with
  durable admission receipts and unchanged permissions. Queued follow-ups persist
  a preserve-selections policy so delivery does not apply project model defaults
  or provider fallthrough. Other tools remain
  denied. Creation receipts, platforms and the completion outbox are reused;
  the host does not interpret the source or its output schema.
- **Configuration.** `internal/configfile` owns the versioned YAML document,
  comment-preserving atomic edits and provider-based secret resolution.
  `internal/app` applies startup options before CLI parsing; `internal/state`
  migrates allowlisted settings once and routes existing setting APIs to the
  file while preserving old database rows as a backup.
  Canonical adapters pass an effective archive-policy loader to the compact
  sidebar reader, so local and remote views do not use the retained preference.
  Encrypted ocman-managed secret slots and their stable key remain owner-local database
  state; external credentials are never copied there. Dedicated feature tables
  still need provisioning adapters. See [configuration file](../configuration/file.md).
- **Browser SPA.** The only UI. It talks REST/SSE to the hub, never to
  remotes directly. `:8228` is the production `-addr` default; in dev the
  Vite server on :8228 proxies `/api` to the air backend on :8229.
  Embedded content-hashed `/assets/` files use immutable caching; HTML,
  client-route fallbacks and stable `/plugin-shared/` entries revalidate.
  The optional Caddy proxy compresses only public asset GET/HEAD requests,
  leaving API, SSE, signed resources and relay responses outside that scope.
  The mobile session list does not load the conversation route. In a thread,
  the composer and recent messages load first. Closed drawers and composer
  pickers load on demand, as do syntax-highlighting grammars and the tool-card
  renderer when their content is present. The production build splits the
  Bootstrap icon font into Unicode ranges so the browser only fetches the
  ranges it uses. Conversation code uses the system monospace font.
  Beta-setting and sidebar-draft periodic reads pause while hidden and
  reconcile on visibility return, focus and page-resume signals without
  overlapping reads. The session workspace owns draft autosave, so it remains
  active even before the phone sidebar opens. Cross-tab subscriptions stay active.
  Message-link safety scans existing content once, then coalesces added
  subtrees rather than rescanning the historical thread.
  The composer accepts text and attachments. Voice input belongs to external
  tools; ocman does not capture microphones or provide transcription endpoints.
  Answer read-aloud uses browser speech synthesis independently.
  Hub-local plugins may add in-app UI: the SPA imports their checksum-verified
  bundle from `/api/plugins/ui/bundle`, and the bundle shares the SPA's React,
  router, query client and `@ocman/plugin-ui` through `/plugin-shared/` entries
  (ADR 0009).
  Optional plugin navigation icons are metadata. Built-in names use the bundled
  Bootstrap font. SVG reads use the standard no-grant `asset/read` method over
  supervised NDJSON and authenticated owner routing. The host validates bounded
  inert geometry before serving it; the SPA uses an image-backed `currentColor`
  mask, never inline plugin SVG. See [plugins](../features/plugins.md).
- **One-off sessions.** The virtual `one-off` project choice and Option+O allocate a private
  temporary directory through `POST /api/sessions/one-off` and the explicitly
  selected `hostsvc.Host`. Remote allocation uses the authenticated Call RPC
  and fails closed when disconnected. The browser opens a normal durable draft
  in that directory; no project selection, Git initialization or agent launch
  happens during allocation. Archiving does not remove its files. The operating
  system may clean temporary directories, so move files elsewhere to keep them.
  See [one-off sessions](../features/one-off-sessions.md).
- **Owner-local background work.** `prworkflow` routes session PR operations
  through the resolved Platform's optional `PullRequestWorkflow` interface.
  The session owner stores links, polls the forge and queues updates; the hub
  reads watch counts by platform for session completion indicators. Composer
  counters use `GET /api/session/{id}/pull-requests?background=true`
  for an owner-local database-only read, without forge refreshes or the sweep
  mutex. Each link exposes a derived `backgroundTask` flag using the sidebar's
  lifecycle: active watch or an undelivered update for a nonterminal PR, counted
  once. Native task counts still come from the conversation stream. Details
  distinguish watching from queued delivery; private prompt content stays hidden.
  Legacy hub links transfer with durable import receipts before polling, preserving
  checkpoints and preventing retries from resurrecting owner-deleted links.
  Watch readiness and queue delivery resolve saved native-kind references to
  the session's recorded owner/source connection, never the current default.
  `taskmod` aggregates read-only `tasksvc.Reader` observations through the
  owning Host's optional `BackgroundTaskHost` interface. Remote RPCs expose
  only closed PR operations and task reads, never arbitrary HTTP forwarding or
  task submission. See [multi-remote](../features/multi-remote.md).
- **Live process resources.** Selecting an online machine in the session
  sidebar opens the Activity modal on its Resources, next to the Background
  tasks tab. Offline
  rows show connection details without requesting another owner's resources.
  `resourcemod` resolves the owning
  `hostsvc.Host` and reads its optional `ResourceViewer` interface. The local
  host samples `ps` CPU-time deltas and resident memory for ocman's descendants,
  the dedicated agent and browser-terminal tmux trees and the registered OpenCode service.
   Executable names, full command lines, PIDs and parent PIDs are returned.
   `resourcemod` matches explicit session identity arguments against the owning
   machine's canonical session catalogue; ambiguous, unknown or purged bindings
   have no link. Child processes inherit a known parent's session association,
   title and directory-derived project name. Managed worktree directories fold
   back to the project root before deriving its name.
  Samples are request-driven, shared for 750 ms and retained in memory for up to
    60 points, including each process's CPU and memory for stacked area graphs.
    Missing process samples and collection gaps remain blank; isolated samples
    render as dots, not fabricated full-width areas.
   Selecting an area or process isolates its graphs and pins its current row;
   selection, sorting and the flat/tree toggle are URL-backed. Tree mode keeps
   parents above children and sorts siblings; missing parents become roots and
   cyclic ancestry is broken so every sampled process appears once.
   Background tasks use a stable five-group table with URL-backed pagination,
   status filters and selection. A selected group's adjacent panel holds progress,
   counters, schedules and recent run details, stacking below the table on phones.
   The Resources tab polls once per second only while mounted and the
  document is visible. A URL-backed machine selector, shown when remotes are
  configured, sends an explicit `remoteId`; switching machines clears its
  project, session and process filters. Remote hosts forward the read through
  the closed `Resources` RPC to the owner's local sampler, and the hub links
  sessions against its catalogue for that owner. Disconnected remotes, and
  older owners without the RPC, return 503 rather than falling back.
- **Machine usage.** The session sidebar footer lists this machine and every
  enabled remote with whole-machine CPU and memory, polling every five seconds
  only while the sidebar and document are visible. `GET /api/machines` in
  `resourcemod` reads each published Host's optional `MachineStatsViewer` in
  parallel; remotes forward it through the closed `MachineStats` RPC. Rows bind
  to the Host the remote manager published for that configuration row, never
  the router's instance-ID key, so a refused duplicate stays offline. The local
  host reads only OS counters through `gopsutil` (no cgo), never the process
  table, derives CPU from deltas between reads, shares a sample for two seconds
  and re-samples a baseline older than thirty seconds. Offline rows carry their
  last-seen time; older owners report `unsupported`; unexpected failures are
  logged once per outage.
- **Remote published resources.** Transcript embeds and artifact links retain
  their session owner. Authenticated `/api/remote-resources/<owner>/…` reads
  resolve the owning Host's optional published-resource seam and stream over
  gRPC. A closed route allowlist permits artifact metadata/files and signed-file
  refresh only; remote cookies and arbitrary HTTP routes never cross it. File
  signatures are checked on the owner, with inert/interactive CSP and range
  semantics preserved. Disconnected owners fail closed.
  [STL previews](../features/artifacts.md#stl-previews) fetch model bytes through
  this path only after a click, then parse them in a browser worker.
- **Conversation session references.** The header and sidebar preview copy the
  canonical Ocman ID. In dashboard conversations, standalone IDs in user and
  assistant text become links labeled with the target session's title. The
  browser shares a read-only session peek per ID and lets the hub resolve its
  owner. The stored prompt is unchanged, and public shares don't look up titles.
- **Conversation PR previews.** The backend caches metadata by viewer, owner and
  resource; cards for that resource share updates in the browser. Merged cards
  stop background revalidation, but their per-card refresh still works. The browser bundles simultaneous lookups
  by owner, deduplicates identical requests, and cancels a shared request only
  after its last reader leaves. `/api/previews/resolve` accepts up to 32 lookups
  per batch with independent results. Provider calls still use bounded concurrency,
  grant budgets and backoff. GitHub also retains its credential-scoped request
  budget; batching browser requests does not bypass GitHub's limits or turn REST
  reads into one upstream call. Other provider metadata keeps its normal cache.
  If a remote owner is disconnected, its visible cards share a temporary
  `/api/previews/availability` probe against ocman only. Once connected, each
  waiting card can retry once through the normal provider budget and backoff.
- **Public web pages.** The hub reads Open Graph metadata on delayed markdown
  link hover and proxies preview images. Provider-specific cards take priority.
- **Browser push services.** Opt-in device subscriptions receive encrypted Web
  Push alerts even with the page closed. The browser service worker displays
  session-context notifications and opens an owner-qualified session route on click.
- **Telemetry collector.** Optional OTLP/HTTP export of traces, metrics,
  and batched Logrus logs through `internal/telemetry`. The Privacy & usage
  settings page saves the export preference to `state.db` through `internal/otelsettings`.
  Startup reads it before creating exporters. Logs retain structured
  fields and span context, console output stays enabled, and shutdown flushes
  all three signals. The bundled LGTM stack routes logs to Loki. SQLite handles
  opened after startup explicitly disables telemetry use the unwrapped driver.
  Callers supplying their own OTel providers before startup retain instrumentation. Enabled SQL
  instrumentation caches immutable fingerprints and summaries in a bounded
  256-entry cache, without caching statements longer than 4 KiB.
- **UI usage.** Authenticated browsers send active foreground intervals once
  a minute and on focus/visibility changes. The hub unions overlapping tabs
  and devices in one state.db transaction, retains two minutes of deduplication
  history, and stores UTC daily totals. Newly committed seconds increment
  `ocman.ui.active_time` through the existing OTel exporter without client or
  date attributes. Dashboard graphs read SQLite, so collector outages cannot
  erase their history. Five minutes without interaction stops counting; long
  timer gaps do not count sleep. This is installation-wide, not named-user data.
- **opencode.db.** Foreign data, opened read-only. Ocman never writes it.
  Ocman requires OpenCode v2. Each connection gets TEMP views named `session`,
  `message` and `part` over v2's `session_v2`/`session_message` tables, so
  every query keeps its v1-shaped SQL (`internal/db/v2views.go`). A database
  OpenCode has not migrated yet is read through its physical v1 tables.
- **state.db.** Ocman's own state: archive flags, routines and run history,
  permission approval provenance, live session commit observations, settings,
  historical Factory records, Inbox items, artifact metadata, remote tokens, and canonical
  session identity bindings. Artifact file bytes sit beside it in a
  SHA-256 content-addressed `artifacts/blobs/` directory. Inbox sends are owner-local and persist until recalled or archived
  by the user. [Permission Inbox routing](../features/inbox.md#permission-identity-routing)
  resolves named connections separately from the stable notification namespace.
  Legacy `workflow_*` rows remain inert for manual recovery.
- **state_conv.db.** `internal/statev2` owns a separate
  conversation schema with immutable platform-instance identities, historical
  sessions/messages/parts, ingestion checkpoints and a change outbox. Storage, ingestion and historical reads are always enabled;
  development targets in the Makefile use isolated paths in linked worktrees. The file sits beside
  `state.db` unless `-conversations-db` or `OCMAN_CONVERSATIONS_DB` names another
  path. `-statev2-db` and `OCMAN_STATEV2_DB` remain compatibility aliases.
  Owner-local ingestion supplies settled conversations, project statistics,
  plugin project-directory evidence, local text search and analytics. Native
  reads belong to platform ingestion or live execution, never application
  fallback readers. Agent and model catalogues are live configuration and go
  through platform capabilities rather than native database queries.
  The persisted project-list cache lives here too, not in application state.
  On first use of this filename, startup preserves an adjacent `statev2.db`
  through a SQLite-consistent snapshot, retaining the original. A per-path
  adoption marker in `state.db` prevents a later explicit reset from importing
  the retired file again. An existing destination always wins.
  Source deletion retains history. Supported upgrades apply append-only migrations;
  unsupported schema versions fail closed and never reset stored history.
  Stream ingestion classifies display metadata, attention inputs and accounting
  facts separately. Metadata-only updates copy compact sidebar/analytics fields
  without rescanning message attention or rebuilding hourly accounting. Missing
  projections are repaired synchronously; all projection writes, revisions and
  checkpoints remain in the same FULL-durability transaction.
  The read-only sidebar reader exposes the ready-catalogue nonempty native-ID
  invariant to SQLite's partial binding index for live/prompt joins. Eligibility
  stays before pagination; browsing never runs `ANALYZE` or maintains statistics.
  Database-size analytics include this store as a separate conversation-history
  series, including while its initial import is pending.
- Application analytics and background token/cost metrics use validated
  statev2 snapshots. Startup no longer creates or syncs `analytics-cache.db`;
  existing cache files are unused and left untouched. Database-size sampling
  measures Ocman's state and conversation stores plus the local platforms that
  advertise `StorageSizer`, as described below.
- Every Analytics section except Subscription waits for
  `/api/analytics/calendar` to supply the hub-local `today`. Initial failure shows Retry before mounting the section.
  Refresh failures keep the last date and section mounted with a retry warning.
  The Analytics dashboard requests current and previous calendar windows
  independently. The hub bounds retained facts before pricing and ranking,
  and returns daily spend by the requested dimension. Request search and
  duration ordering run before pagination. Session links use public IDs.

```mermaid
flowchart LR
    View[Analytics URL] --> Calendar[Hub calendar]
    Calendar -->|today| Windows[Current and prior metrics]
    Windows --> History[Validated history snapshot]
    History --> Spend[Daily spend groups]
    Spend --> Logs[Filtered request log]
    Logs --> Session[Public session route]
```

- **Claude Code**. Ocman reads the transcripts under
  `~/.claude/projects` (or `$CLAUDE_CONFIG_DIR`) into the disposable
  `claude-index.db` beside state.db and drives sessions it starts or adopts by
  spawning the user's own `claude` binary with pipes (stream-json and the
  control protocol), so every call runs under the user's own account. Ocman
  installs or refreshes its hook plugin at startup with `claude plugin`.
  History hooks journal transcript changes in every session; status hooks run
  ocman only for the injected `OCMAN_MANAGED=1` marker. Hooks have a 1 s
  timeout and always exit 0.
  Sending to an external root session records
  ownership and resumes its transcript through its project supervisor. Owner
  observations are shared as advisory files under `claude-external` beside
  state.db; they produce non-blocking session warnings, not admission locks.
  See [Claude Code](../platforms/claude-code.md).
- **Codex.** A separate read-only app-server supplies
  native history and catalogs for ingestion. A machine-wide tmux supervisor
  hosts another app-server for live thread operations; it starts on first use.
  Only rollout token accounting reads native files. Execution uses the user's
  own Codex login. Browsing uses retained history after ingestion, just like
  other platforms. See [Codex](../platforms/codex.md).
- **Antigravity** (one connection per machine).
  A read-only index lists conversations from the native `agy` store. An
  owner-local tmux supervisor runs `agy acp` for sessions Ocman creates in its
  private store; standalone conversations stay read-only. It uses the machine
  user's current `agy` sign-in and cannot pin or isolate an account.
- **Grok** (one connection per machine).
  `grok agent stdio` lists and replays the user's sessions over ACP with their
  own settings and sign-in. An owner-local tmux supervisor runs sessions in the
  same Grok home: those Ocman starts, and those from the CLI once a message
  continues them.
- **Junie** (one connection per machine).
  `junie --acp=true` serves history and turns the same way as Grok, in the user's
  own Junie home. Ocman reads Junie's list of open sessions there, because Junie
  itself lets several processes open one session.
- **Kiro** (one connection per machine). Works like Grok, through
  `kiro-cli acp` and the user's own Kiro home.
- **GitHub Copilot** (one connection per machine).
  Ocman reads the session files in the user's Copilot home, without starting
  Copilot. An owner-local tmux supervisor runs `copilot --acp` with the user's
  own settings and sign-in, for sessions Ocman starts and for those from the CLI
  once a message continues them.
- **Provider usage.** `/api/provider-usage` asks enabled platform adapters for their
  account and quota windows. Codex reads its running ACP adapter, or its installed app-server; Claude reads
  its own CLI account and observed rate-limit events. OpenCode V2 reads its own
  Go allowances and Console budgets through the running service's
  `/api/experimental/usage/limits`, including spent and remaining USD.
  Unsupported versions omit the account. Unavailable apps report unavailable;
  Ocman never reads provider credentials or falls back to another platform's login.
  Each connection has at most one live-usage refresh in flight, and its result
  is fresh for one minute. The request waits at most one second for the batch,
  then returns the last successful snapshots or an unavailable status for
  connections without a snapshot. `refreshedAt` records when it was fetched.
  Refreshes can complete after the response; failures leave cached usage intact.
  Removed platforms disappear immediately. The browser receives usage, not
  credentials or workspace IDs.
  An analytics worker also probes each enabled local platform at startup and
  every five minutes, independent of the dashboard and telemetry. Fresh
  normalized account snapshots are stored in the analytics-owned
  `subscription_usage_samples` table in state.db, one row per platform and
  five-minute bucket for the latest 30 days. Older complete UTC hours keep only
  their latest actual snapshot indefinitely, without averaging across resets.
  Each response identifies the resolution of its samples. Failed probes retain
  only their status, not error details
  or fabricated zero usage. Unsupported platforms and remote adapters are skipped.
  `/api/provider-usage/history?days=7` is localhost-only and accepts 1 to 365 days,
  or 0 for all history.
  Analytics → Subscription plots the quota left per account against even use
  until the reset, with a projection once a seventh of the period has passed.
  Windows shorter than a day are strips below it, or the chart itself when an
  account has no longer quota. Quotas unused in the range are only named.
  The second view compares the same quota window across accounts. Lines have gaps at
  failures, unreported metrics, resets, plan changes and extended downtime.
  Reported reset times jitter, so the browser only treats a changed one as a
  reset when usage or elapsed time confirms it.
  The Provider usage popover and account settings retain their live progress
  indicators. Their color uses the same projection: a warning means the average
  pace runs out before the reset. Without a known period, or in its first
  seventh, a warning means more than 80% used. The pace is rated at the time of
  the reading (`refreshedAt`), and a reading older than five minutes is marked.
  History is per platform on this machine, not a cumulative token estimate.
  `/api/provider-usage` also reads
  the analytics-owned `provider_usage` ledger in state.db. The server injects
  a recorder into auto-approve so keyed requests to TypeSafe's hosted System
  One API retain only model, timestamp, token counts and estimated USD. The
  popover shows a rolling seven-day local estimate at the documented Jev 1.13/1.14
  input price, not account-wide billing. Unknown prices or missing counts stay
  unpriced, not zero. Other apps and pre-update requests cannot be backfilled.
  The TypeSafe lookup shares the response budget; a failed lookup does not
  prevent platform usage from being returned.
  Old records expire on the next recorded request. Provider tokens and account
  identifiers never reach the browser.
- **Custom reviewer APIs.** `internal/autoapprove` can send permission judgments
  directly to a user-configured OpenAI-compatible chat-completions or
  TypeSafe-compatible System One endpoint instead of a temporary OpenCode
  session. The endpoint's own Bearer key stays in this instance's `state.db`
  and is never returned by settings reads. These calls use a separate HTTP
  client from OpenCode authentication, reject redirects, bound response sizes,
  and fall through to human review on failures. TypeSafe requests separate
  environment facts, retained user messages, and untrusted tool input. Named
  Noul probabilities feed a Go rule evaluator with hard-deny precedence and
  soft-deny exceptions or exact consent. Missing context or failed history reads
  require human review before sending any endpoint request, with a specific
  context failure reason. Stored user prose is scanned without a message-count
  cutoff. A 32,000-byte window keeps the newest text for oversized histories and
  explicitly marks omissions. Limited-context reviews may grant approval under
  the same rules; their explanations warn that earlier instructions may be omitted.
  Jev bypasses command-cache reuse and rechecks context
  before approval. Each authorization read awaits a bounded session-specific
  ingestion refresh receipt. A full-history digest detects changes outside the
  submitted window; missing ingestion or refresh failure cannot reuse
  retained consent. Other endpoint verdicts retain their configuration-scoped cache.
  Jev approval records are context-bound, so they never become
  standing allow rules. Existing approvals retain their previous behavior.

  ```mermaid
  flowchart LR
      Call[Pending tool call] --> Rules[Static and manual rules]
      History[Freshness receipt<br/>and stored user prose] --> Context[Context and byte-budget check]
      Rules --> Context
      Context -->|Complete or explicitly windowed| Jev[Named Noul questions]
      Context -->|Unavailable| Human[Human review with reason]
      Jev --> Policy[Go precedence evaluator]
      Policy --> Check[Recheck current context]
      Check --> Decision[Approve once<br/>or human review]
  ```

- **Native plugin executables.** Startup and explicit rescans describe direct
  executables from the local plugin directory. Each describe has a fresh token,
  minimal environment, bounded output, and a fifteen-second deadline. Duplicate
  identities conflict; a changed binary waits for review while the running version
  continues, or loses approval if none is running. Discovery itself executes
  trusted code. Grants minimize brokered context, not operating-system access.
  `ui.v1` plugins stream an approved browser bundle over the same NDJSON
  connection; the hub serves it only for its own installations.
  The owner installs plugins from their git repositories: it reads
  `ocman-plugin.yaml`, asks the GitHub API for the latest release, and downloads
  its checksummed executable or runs the manifest's build in a temporary clone.
  A local checkout is built in place instead.
  Nothing from the source runs before the user confirms.
  See [Plugins](../features/plugins.md) for installation and operations.
- **Remote ocman instances.** The hub dials remotes over gRPC and re-exposes
  their sessions and hosts transparently. `Hello` is always sent uncompressed
  for mixed-version compatibility; remotes that advertise
  `x-ocman-compress: gzip` in the `Hello` response header opt into gzip
  compression for subsequent unary RPCs, while legacy peers remain uncompressed.
  Unary JSON operations share one generic `Call` RPC dispatched by method name
  on the owner; typed RPCs remain for the handshake, typed session reads and
  streams. The owning remote enriches session
  detail with its persisted approvals and tees synthetic approval events into
  the gRPC event stream before the hub forwards them to the browser.
  Plugin catalog, management, health, actions and artifact reads use the same
  authenticated connection. Each machine discovers its own binaries and stores
  its own configuration and secrets. The hub never installs remote binaries.
  A remote started with `-remote-managed` instead uses the auto-approve
  settings the hub sends over `Call` on connect and after each change. It
  stores them in `state.db` as a separate layer above its own values.
- **Project identity.** Each owner enriches its project snapshot with Git fetch
  remotes inside the existing singleflight refresh. Loaded snapshots return
  immediately while background discovery runs; inventory projection reuses the
  enriched rows without running Git. Per-directory discovery also coalesces
  concurrent callers and caches successful results for five minutes. A failed
  refresh preserves the previous keys and snapshot and can retry immediately.
  Credential-free upstream keys normalize SSH and HTTP
  transport syntax, `.git` suffixes, host casing and default ports. The hub assigns
  a shared `projectKey` to checkouts connected by any common upstream, including
  chains through a checkout with multiple remotes. `/api/projects` returns one
  final project per group, with summed counts and costs, latest activity, and
  archive state true only when every member is archived. Checkout rows and merge
  metadata stay private to the backend. The browser resolves its existing session
  and draft directories through `POST /api/projects/resolve`, which returns final
  identities in request order. Project detail includes sessions from every
  matching host. Actions still target a specific owner and directory. Repositories
  without network remotes fall back to owner-scoped directories, with the existing
  worktree folding. Local filesystem remotes never identify cross-host projects.
  The dashboard's merge action saves owner-qualified source-checkout to target-checkout mappings in
  the hub's `state.db` setting `projects.merges`. `/api/projects` applies it after
  upstream grouping, resolving the checkouts' current keys so Git remote changes
  do not undo saved merges, and uses the selected target checkout for display.
  Dashboard totals, sidebar groups and project session lists share this identity.
  Merge chains follow the final target, and a transaction rejects cycles.
  Upstream memberships and saved checkout edges form connected components, so
  crossed upstream groups keep all saved merge members together. If a component
  has multiple saved destinations, the lowest stable checkout key selects its
  display representative independently of inventory order.
  Session directories, owners and transcripts stay intact. The MCP `projects`
  tool and `sessions` create follow saved merges to a target on the same machine,
  so agents start new work in the merged project. Successful merges
  publish `ocman.projects.changed` so other browsers refresh their project list
  and identity lookups. Directory scopes filter final projects, not private
  checkout rows. Archiving a final project updates every member on the backend.

```mermaid
flowchart LR
    Inventory[Owner project snapshots] --> Catalog[Hub project catalog]
    Merges[(Saved checkout mappings)] --> Catalog
    Catalog -->|GET /api/projects| Projects[Final projects and totals]
    Directories[Session and draft directories] -->|POST /api/projects/resolve| Catalog
    Catalog -->|final identities only| Browser[Selectors and session grouping]
    Projects --> Browser
```

The hub retains checkout membership for merges and archive operations. Neither
project response requires the browser to reconstruct upstream or manual merges.

- **Encrypted webhooks.** Providers submit plaintext to the relay's ingestion
  URL, where ocman encrypts a versioned age X25519 envelope. The envelope
  format lives in `internal/share`, which both the relay server and the
  `webhook` poller use; the poller never imports the relay server. The relay
  persists ciphertext plus visible size/timing metadata; the owning local or
  remote ocman decrypts it, durably accepts it in `state.db`, claims routine
  dispatches, then acknowledges the relay. A lost acknowledgment is retried
  without duplicate scheduling. Successful delivery polls renew the inbox's
  30-day inactivity window, including when empty. Separate plaintext receipt
  timestamps let the relay expire unacknowledged ciphertext after 48 hours;
  acknowledgment removes ciphertext and its timestamp immediately.

### Relay enrollment

```mermaid
flowchart LR
    Dashboard[Ocman dashboard] -->|start and poll connection| Owner[Owner-local webhook module]
    Owner -->|private polling credential| Relay[Relay relayauth]
    Dashboard -->|open sign-in link| Browser[Relay sign-in page]
    Browser -->|choose provider and sign in| Relay
    Relay -->|OAuth code and PKCE| Identity[Configured GitHub or Google apps]
    Relay -->|hashed user and credential| Store[Relay disk store]
    Relay -->|enrollment token, once| Owner
    Owner -->|token and relay binding| State[Owner state.db or configured secret storage]
```

`internal/relayauth` owns the relay's configurable provider list, short-lived
connection requests, browser-bound OAuth state and PKCE, automatic enrollment
after successful sign-in,
credential hashing, expiry, revocation and sign-in rate limits. It does not
retain provider access tokens. `internal/relay` accepts either these credentials
or the operator's legacy enrollment token when registering an inbox.
`internal/webhook` starts and polls enrollment through owner-local guarded routes
and persists the returned credential with its relay binding. The dashboard sees
only the sign-in link, expiry and connection status, never the polling or
enrollment token. Relay SSO providers do not depend on the owner's coding-tool
accounts or link-preview grants.

Remotes advertise enabled local platform ids in `Hello`. The hub registers
one adapter per platform under `r-<instanceId>:<platform>`, sharing one host
adapter and connection. Older remotes without the list remain OpenCode-only.
Duplicate instance ids are rejected for the whole remote, even when the
advertised platforms differ.

### Browser resource boundaries

```mermaid
flowchart LR
    Policy[httpx browser policy] --> Hub[Hub dashboard]
    Policy --> Relay[Relay viewer]
    Hub -->|local and embedded images| Gallery[Native image gallery]
    Hub -->|per-image user consent| Wrapper[previews external-image wrapper]
    Wrapper --> Frame[Opaque script-free iframe]
    Frame -->|image requests to one origin only| Image[External image origin]
    Hub -->|user drops a web image| Import[Opaque composer import frame]
    Import -->|credential-free CORS fetch to one origin| Image
    Import -->|bounded image bytes| Hub
    Hub -->|owner host and port only| Socket[Ocman WebSocket]
    Relay -->|remote images blocked| Shared[Read-only shared content]
```

- `internal/httpx` owns the shared browser CSP and validates URL authorities
  before adding origin-scoped WebSocket sources. Forwarded headers cannot widen
  the browser's connection policy. Hub and relay responses block external images
  by default; local, data and blob images remain available.
- `internal/previews` serves an authenticated, stateless external-image HTML
  wrapper after frontend consent. It performs no server-side fetch. The frame
  has no script or same-origin grant, sends no referrer, and its own CSP allows
  images only from the selected origin. The UI warns about IP/cookie disclosure
  and does not persist consent. Public shares disable this private-endpoint path.
- Composer drops prefer actual files. For a webpage image URL, a separate
  authenticated frame runs one pinned script and fetches only from the dropped
  origin, without cookies, a referrer or redirects. The hub never fetches the
  image; it receives only the origin when serving the frame. If the site blocks
  the browser from reading the image, save the image and drop the saved file.
- Inert HTML file responses use a separate default-deny CSP, including for
  external subresources and forms. Interactive artifact previews retain their
  existing script-only sandbox and documented self-navigation limitation.

### Provider account usage

```mermaid
flowchart LR
    UI[Desktop Provider usage popover] -->|one-second wait| Cache[Live usage cache]
    Cache -->|one refresh per connection| Registry[Enabled platform adapters]
    Cache --> Ledger[Local TypeSafe estimate ledger]
    Analytics[Analytics sampler] --> Registry
    Registry -->|quota, when it can answer| CodexACP[Running Codex ACP adapter]
    Registry -->|plan, and quota otherwise| Codex[Installed Codex app-server]
    Registry --> Claude[Claude CLI account and observed limits]
    Registry --> OpenCode[OpenCode service usage limits]
    Analytics -->|five-minute snapshots, hourly after 30 days| History[Subscription history in state.db]
    Subscription[Analytics → Subscription] -->|selected history period| HistoryAPI[Local history endpoint]
    HistoryAPI --> History
```

Account reads stay inside each platform integration. The analytics module only
normalizes the returned quota windows and budgets; it has no provider tokens
or direct provider HTTP clients. Local API estimates remain explicitly separate
from account-reported allowances and budgets.

The Subscription burndown shows one forecast at a time. **Average pace**
uses the consumption rate since the quota period began. **Recent pace**
estimates the rate from the latest uninterrupted set of readings in the
current period and gives newer readings more weight. The selected pace also
drives the quota summary.

### Feature architecture

Feature-specific designs live with their feature documentation:

- **Conversation sharing.** Owners seal completed turns and artifact snapshots
  with AES-256-GCM and publish them to the standalone `ocman-relay`, which
  stores only ciphertext; keys stay in URL fragments. See
  [Conversation sharing](../features/sharing.md#how-sharing-works).
- **Native permissions and ocman review.** Native platform approval modes and
  ocman's auto-approval judge are separate controls. See
  [Session permissions](../features/session-permissions.md#native-permissions-and-ocman-review).
- **Agent-generated results.** `internal/agentui` validates restricted A2UI
  `render_ui` results that the browser renders with shared controls; actions
  only send user-confirmed messages. See
  [MCP](../features/mcp.md#how-results-are-rendered).
- **Session PR workflow.** `sourcecontrol` owns forge credentials and
  `prworkflow` owns session PR links, feedback drafts and opt-in watches that
  queue follow-ups. Durable changes invalidate browser PR and task views through
  the existing owner-qualified session-change SSE channel.
  The sidebar reads saved links from SQLite or the hub's remote snapshot before
  requesting live forge metadata asynchronously.
  Explicit linked-PR refreshes reuse fetched metadata to process active watches
  immediately on the session owner, without waiting for the periodic sweep.
  Checks and due feedback are refreshed too; forge rate-limit deadlines still apply.
  When a local session goes idle, its owner scans the stored turn and native
  subagents for PR create commands and links PRs whose forge creation time
  matches. A subagent that ends later is scanned for its root session.
  A separate owner-local worker rereads unfinished, unwatched PRs in small
  batches so saved statuses do not go stale.
  The Pull requests page reads `GET /api/pull-requests`, which merges local links
  with the hub's remote snapshots and answers from saved state. It then rereads
  outdated statuses and checks in one bounded background run and announces the
  result with `ocman.pr.metadata`. Checks are summarized as counts, for GitHub in
  one GraphQL request per run; the page reads a PR's individual checks on demand.
  `POST /api/pull-requests/unlink` removes a PR's links here and, through the
  `unlink-all` owner operation, on every connected machine.
  Analytics → Pull requests reads `GET /api/analytics/pull-requests`, daily
  counts from the same links and snapshots. Session start dates come from the
  retained history; owners send theirs with the snapshot. The status worker also backfills
  creation dates and changed lines missing from links saved by older versions.
  Owner-local invalidations cross the authenticated `StreamSessionChanges`
  gRPC stream before the hub publishes them with connection-qualified identity.
  A newly loaded link missing from its matching project PR list triggers one
  cache-bypassing list fetch, scoped by owner, forge host and repository.
  See [Pull requests](../features/pull-requests.md#how-the-pr-workflow-works).

### Conversation history and session identity

Each owner imports its platforms' history into `state_conv.db` through
`internal/conversationingest` and `internal/statev2`; settled conversations,
analytics and the compact sidebar read that retained history, while live
execution stays platform-owned. `internal/sessioncatalog` and
`internal/platforms/owned` give every session a stable `ocm_<uuid>` identity
and keep native IDs behind the adapter boundary. `internal/tasksvc` reports
ingestion and preparation progress as background tasks. See
[Conversation history and session identity](architecture-history.md).

```mermaid
flowchart LR
    Browser[Conversation URL] --> H[Hub sessionhandoff]
    H --> S[(state.db segments)]
    H --> A[Active catalogue binding]
    H --> P[Previous bindings]
    P --> R[Canonical history]
    P --> T[Stored accounting]
    T --> R
    A --> R
    A --> E[Owner execution and stream]
```

- Choosing another platform's model in the composer's model picker only
  selects it. The switch happens when the message is sent:
  `POST /api/session/{id}/message` with `switchTo` switches platforms on the
  same machine and delivers the message, in one request under the
  conversation's mutation lock. Provisioning requires a privileged peer and
  a model accepted by the selected connection. Ctrl/Cmd+Enter queues the switch. Enter also
  queues it when the active provider cannot interrupt and restart its turn.
  HTTP 202 leaves the current execution active until idle dispatch. The queue
  stores the target and its model options and rechecks the head before commit.
  Preparation uses the worker deadline. The destination queue lock covers
  its pre-send watermark, cutover, delivery, dequeue and notification.
  The original Ocman ID stays in the URL. Each execution keeps its own
  immutable owner catalogue entry. The hub stores segment boundaries and the
  active entry in `session_segment` and projects a single sidebar row.
  Seen, pin, archive and snooze state is stored under the original platform and
  the Ocman ID, so it survives every switch.
- Earlier segments read from the retained `state_conv.db` copy, also after
  their local platform is disabled. If an earlier read fails on opening, the
  thread shows the readable recent messages and a retry warning. The response
  preserves the total and reports `historyRetryOffset` at the first unreadable
  range. Older-page failures never advance the offset.
- For composer costs, the hub reads a stored summary for each earlier binding
  from its owner. The summary uses persisted usage without contacting a runtime.
  Retained local bindings use the shared pricing table. When a connected remote
  owner lacks the stored summary method, the hub uses that owner’s existing
  session summary.
- Scheduled and deferred archives use the original conversation key. Only the
  active execution supplies the inactivity timestamp or completes an idle request.
- `internal/sessionhandoff` pages history within the target's byte budget,
  prioritizing the first request and recent complete messages. The brief
  marks omissions and excerpts and includes tool statuses without raw output. Returning
  to a previous platform includes the segments since its last confirmed delivery.
  History reads precede any stop. The last active page is refreshed afterward.
  Each new segment blocks follow-ups until the initiating prompt or an explicit
  retry succeeds, even when there is no history to transfer. While that prompt
  streams, `convstream` checks `sessionhandoff.MatchHandoff` against the active
  segment's pending or acknowledged delivery in committed state, marks at most
  one delivery message per activation, emits `message.upserted` with
  `handoff: true` before its part (buffering the part if it arrives ahead of the
  header), and history reads annotate the same delivery message on
  `GET /api/session/{id}`.
- Open conversation streams close on their next keepalive after a switch and
  reconnect to the active platform. MCP sends to the conversation ID reach the
  active platform on the same machine and carry any pending context. Hub-queued
  work, such as PR watch notices and plugin prompts, also goes to the
  active platform, even when it names a retired execution. PR links and watches
  are keyed by the conversation ID alone, so a switch leaves them in place;
  they are shown and counted on the platform the conversation is active on.
  A remote owner has no switch history, so the hub sends the conversation and
  its active execution with every PR request and pushes the new execution
  after each switch. The owner keeps that delivery route and sends notices
  to the execution it names.
  Dispatch refuses any send to a retired execution.
- A queued switch waits for running work and never stops it. A direct switch inventories the previous
  execution: the running turn, pending permissions and questions, busy
  subagents, background tasks and services, native work the platform runs on
  its own (`platforms.NativeWorkController`), held follow-ups and
  session-scoped permission and auto-approve rules. A non-empty inventory
  answers 409 with `platforms.SwitchConfirmation`, whose token hashes the items,
  conversation and active execution; resending with that `confirm` token
  stops the listed work and moves the rest. Ocman's queue moves to the new
  execution in order, in the same transaction as the switch; platform-held
  follow-ups are staged under a stable ID before cancellation. An uncertain
  cancellation or first queued delivery leaves a blocked copy for inspection.
  A retry resumes native transfers in order. The destination receives the
  source's permission rules, including an explicit reset to defaults.
- The switch fails closed. Work the platform cannot stop (no `Abort` or
  `BackgroundTaskStop`), background work it cannot list, native work it cannot
  report, follow-ups with images held by the platform and rules the destination
  cannot hold refuse the switch before anything stops. After stopping, the hub
  re-reads the execution and refuses if anything still runs. Queue drains for
  the conversation are deferred while a switch stops its work. Remote owners
  report and stop native work over the generic `Call` RPC; an owner too old to
  answer refuses the switch.
- The brief lists what was stopped, with its cadence, inside the quoted history
  so the destination recreates only what is still needed and checks the working
  tree after an interrupted turn. When delivery fails after the switch
  committed, the response carries `X-Ocman-Switched` and the brief stays pending
  for the next send. Platform-specific commands and shell input do not carry
  history.

The switch-on-send flow, from the composer's staged target to delivery:

```mermaid
sequenceDiagram
    participant C as Composer
    participant H as Hub message route
    participant O as Previous execution
    participant D as Destination execution
    C->>H: send with switchTo
    opt Queued or waiting for turn
        H-->>C: 202 accepted
        O->>H: idle, dispatch queue head
    end
    H->>O: inventory work
    opt Direct switch with work
    H-->>C: 409 SwitchConfirmation (stop / move items)
    C->>H: resend with confirm token
    H->>O: verify history, stop listed work and re-read until idle
    end
    H->>D: create or reuse, copy rules
    H->>H: commit segment and move queue
    H->>D: send message with brief
    H-->>C: 204 + X-Ocman-Switched for direct send, stream reconnect otherwise
```

An empty inventory skips the confirmation round trip. Any stop that cannot be
confirmed ends the flow before the commit with a plain-text 409 or 503.

Scheduled maintenance uses inline, owner-local task observations without consuming
bounded execution slots. The Background tasks page shows the latest recurring
receipt and next-check hint. See [Scheduled maintenance](../features/scheduled-maintenance.md)
for tracked jobs and excluded internal timers.

## 2. Backend composition

Archived checkout maintenance belongs to `internal/worktreecleanup`. Its hourly
worker reads the owner's sessions from `state.db` and the conversation history, so
removed platforms still count, and uses owner-side safety checks and
a mutation fence scoped to the checkout and its sessions. Dedicated Host/gRPC cleanup and restoration
operations retain branches and conversation history. See
[archived worktree cleanup](../features/worktree-cleanup.md).
The module also serves the `worktrees` MCP tool. Its removals run through a
separate Host/gRPC operation that has no force option, so an owner too old to
check the guards rejects them.
Session/terminal directory admission records an owner-scoped directory watermark
without reading platform inventories. The sweep and final owner-side removal
check apply that watermark under the same fence.

Native safety probes use `platforms.WorktreeRuntimeReader` through the canonical
adapter, separately from startup identity migration. Missing native history or
unreachable supervisors block cleanup without changing fresh-install migration.
OpenCode's probe leaves out creation times, which are slow to read for its whole
database; the canonical adapter looks one up when it binds an unknown session.
An adapter with `platforms.OpenCheckoutReader`, now GitHub Copilot, also names the
checkouts its agent has open. Both removal paths ask it right before they remove one.
The shared provider transport reads persisted runtime handles from state and
checks liveness through `ocruntime` before omitting an unreadable endpoint.
Both attached and persisted supervisors are checked; draining owners block
maintenance. Ordinary Codex lifecycle reads retain complete native message
identity through the history converter without starting an execution supervisor.

Server shutdown cancels and joins its owned background loops before returning,
so closing the databases cannot race a pending refresh.

The Go package graph, collapsed to the seams that matter.

```mermaid
flowchart TD
    Main[main.go<br/>build version] --> App[internal/app<br/>startup + composition]
    Skills[internal/mcpskills<br/>bundled MCP skills] --> Main
    App --> Server
    App --> Registry
    App -.->|opt-in -pprof-addr| Profiling[internal/profiling<br/>loopback-only Go profile listener]
    Server[internal/server<br/>HTTP, SSE, handlers] --> Registry[platforms.Registry<br/>session seam]
    Server --> Router[hostsvc.Router<br/>host/dir + runtime seam]
    Server --> AutoApprove[internal/autoapprove<br/>session rules, safe-command cache + Judge seam]
    Browser -->|/permissions: session policy + request history| AutoApprove
    AutoApprove -->|per-permission backend selection| Judge[OpenCode judge, else<br/>claude -p haiku judge]
    Server -->|"modules(): routes, Start, Run, Finalize, tools, Bus"| Modules[feature modules<br/>autoapprove, queuemod, asides, pluginsmod, routines, sessiontitles, webhook, artifacts, inbox, sharing, notifications, snooze, favorites, sessionmodels, projectsmod, autoarchive, tmuxmod, diagnostics, filesystem, projectforge, previews, analytics, termmod, gitmod, remotesmod, platformsettings]
    Modules --> Lifecycle[internal/sessionlifecycle<br/>prepare, start + direct actions]
    Lifecycle -->|mutations + first delivery callback| Sessions[internal/sessionsvc<br/>shared agent mutations]
    Modules -->|"queuemod: bounded preparation, then admitted delivery"| Sessions
    Lifecycle -->|creation, streamed attachments, inventory restart + reload| Router
    Lifecycle -->|"local connection restart: hostsvc.RuntimeRestarter, idle-checked"| Registry
    Server --> Recovery[internal/sessionrecovery<br/>interruption history + replacement fences]
    Recovery -->|owner-local lifecycle reads| Registry
    Recovery --> State
    Modules --> Routines[internal/routines<br/>saved prompts + schedules<br/>fixed or launch-time project]
    Server -->|injects project catalog + owner/account selection| Routines
    Routines --> Registry
    Routines --> Router
    Modules -->|"tmuxmod, termmod, gitmod, worktreecleanup: host operations"| Router
    Routines --> State
    Server --> MCP[internal/mcp<br/>MCP tools]
    Modules -->|module tools| MCP
    Modules --> Inbox[internal/inbox<br/>state + owner routing]
    Modules -->|notifications: subscriptions + durable delivery receipts| State
    Modules -->|snooze: archive deadlines + atomic wake-up| State
    MCP --> Registry
    MCP -->|agent envelope via existing-session direct send| Sessions
    MCP -->|creator provenance before first prompt| State
    State -->|creator reference on REST and MCP detail reads| MCP
    State -->|batched creator links for sidebar nesting| Browser
    Registry --> OC[platforms/opencode/provider + internal/db<br/>adapter and read-only queries]
    Registry --> ClaudePlatform[platforms/claude/transport<br/>native-session runtime bindings]
    ClaudePlatform --> Provider[platforms/provider<br/>per-instance socket adapter]
    Provider -->|providerprotocol: HTTP + SSE over unix socket, leased snapshot + replay| Supervisor[providersupervisor<br/>sequenced spool, ack, drain]
    Local -.->|ocruntime.BackendRuntime in tmux, one per project| Supervisor
    Modules -->|idleprojects: idle timeout through hostsvc.IdleProjectRuntime| ClaudePlatform
    Supervisor --> Claude[platforms/claude/provider + launch<br/>index, converter, SDK-compatible claude children]
    Registry --> CodexPlatform[platforms/codex/transport<br/>machine-wide supervisor + history app-server]
    CodexPlatform -->|execute and drain idle owners| Provider
    Supervisor --> Codex[platforms/codex/provider + appserver<br/>ACP execution, native history + converter]
    Registry --> AntigravityPlatform[platforms/antigravity<br/>read-only native index + owner-local supervisor]
    AntigravityPlatform -->|execute through agy acp| Provider
    Provider -->|Codex, Antigravity, Grok, Junie, Kiro and Copilot| ManagedACP[Shared ACP session setup]
    ManagedACP -->|Bearer token and caller headers| OwnerMCP[Owner-local MCP listener]
    AntigravityPlatform -->|history only| Readers[History readers without MCP credentials]
    Registry --> GrokPlatform[platforms/grok, junie and kiro] -->|history only| Readers
    GrokPlatform -->|execute through the CLI's ACP mode| Provider
    Registry --> CopilotPlatform[platforms/copilot] -->|session files| Readers
    CopilotPlatform -->|execute through copilot --acp| Provider
    CodexPlatform -->|history only| Readers
    Registry -->|SessionEventSink: status + idle| Server
    Modules -->|routine usage via platforms.UsageReader| OC
    Modules -->|"analytics: Stats/Usage reads, size samples, OTel gauges"| OC
    Registry -->|session detail, summary, lifecycle + usage reads| RP[internal/remote<br/>platform adapter + owner RPCs]
    Router --> Local[hostsvc/local + composerattachments<br/>host operations, canonical roots + attachments]
    Browser -->|semantic host capabilities| Server
    Browser -->|platform settings catalog + setup notes| Modules
    Modules -->|platform setup: local-only check/install| Router
    Router -->|streamed attachment writes on owner| RP
    Server --> State[internal/state<br/>state.db]
    Modules --> HistoryImport[internal/conversationingest<br/>owner-local import + repairs]
    HistoryImport --> HistoryStore[internal/statev2<br/>state_conv.db]
    Inbox --> State
    Inbox -.->|remote RPC| Router
    Server --> Forge[forge + integrations<br/>GitHub/Forgejo clients]
    Modules -->|"projectforge: PR/issue lists, checks, handle via owner Host"| Forge
    Modules -->|"previews: forge credentials only (Deps.Forges)"| Forge
    State -.->|registration types| Plugins[sdk/protocol<br/>protocol, supervision, capability brokers]
    Modules -->|"pluginsmod: routes, supervision, conversation + session outboxes"| Plugins
    Plugins -->|token-bound NDJSON + private configuration fd| PluginExec[External plugin process]
    Modules -->|owner-routed PluginOperation RPC| RP
    Modules -->|"remotesmod: /api/remotes CRUD, remote-access settings, inventory loop"| RP
    PluginSDK[sdk/plugin<br/>public Go SDK module] -->|canonical DTO aliases + validators| Plugins
```

- MCP session sends retain an `agent-message` envelope in native history through
  the normal owner-routed send path. The browser displays these as agent messages
  without treating the envelope as authentication or user authority. See
  [MCP](../features/mcp.md#tools).
- MCP session creation saves a platform- and machine-scoped creator reference
  in the serving instance's `state.db` before first delivery, for both worktree
  and regular launches. This application provenance can cross projects and is
  independent of native subagent hierarchy, permissions and lifecycle.
  REST and MCP detail reads expose this serving-instance provenance as an
  optional `creator` reference without changing native `parentId` or the tree.
  Compact sidebar reads batch creator references for the returned rows. The
  browser uses these links only for display nesting and filtering, preserving
  native ancestry and keeping independent sessions as full nested cards.

- **internal/app.** Application startup owns flags, database selection,
  authentication, logging, platform registration and HTTP/desktop composition.
  The startup gateway can serve auth and background-task status before the
  canonical session cutover finishes. `/api/startup` stays `starting` until
  session preparation and deferred service startup open the application fence.
  On preparation failure, it reports `failed` and the fence remains closed.
  It disables the OpenCode platform when the installed binary is older than v2.
  The root entrypoint supplies the `mcpskills` catalog and the build version.
  `internal/gui` links Wails only under the `gui` build tag, which
  `make build-desktop` and `wails.json` pass; headless builds reject `-gui`.
- **platforms/claude/transport.** The Claude adapter composes the browsing and
  per-project supervisors, routes session operations by native session ID, and
  recovers/drains project runtimes. Creation chooses a project runtime; after
  binding, SSE, sends and prompt replies use the same session-to-supervisor
  association, even when the working directory changes. Recovery discovers
  active native IDs from process-owned status, never shared transcript listings,
  and rejects conflicting active claims or incomplete discovery. Failed probes
  permit recovery only when an independent check proves the tracked supervisor
  is dead. Local deadlines never authorize fallback execution. Verified
  corrections persist under the shared ownership lock without changing session
  metadata, so restarts keep the
  corrected association. Correcting a binding ends that session's
  old stream so it reconnects. Its constructor receives skills and the MCP address
  explicitly. Provider and hook subcommands live in the same module.
- **platforms/opencode/provider.** Creation or a successful native-ID probe pins the
  session's runtime port. Reconstruction checks the native session identity before
  using a runtime; directory metadata alone cannot select an SSE or mutation
  target. Both platforms retain the owner/source-scoped Ocman-to-native mapping
  in `platforms/owned`; a project change never allocates another identity.
- **platforms/codex.** `platforms/codex/appserver` is a JSON-RPC client for
  `codex app-server` over stdio. It reads history, catalogs and the account,
  sets titles and refuses server requests. An in-process fake lives in
  `appserver/codextest`. `platforms/codex/provider` converts Codex thread items
  into v1 messages and parts through one converter shared by stored and live
  items. Its supervisor drives a shared installed `codex-acp` process through
  `platforms/acp` by default, which also hosts the shared ACP-to-v1 elicitation,
  permission, and tool/text update translation used by Codex, Antigravity,
  Grok, Junie, Kiro and GitHub Copilot.
  `platforms/acp` supplies the owner's MCP listener to all their execution
  clients, and syncs embedded skills into the skill directory of Codex,
  Antigravity, Grok, Junie, Kiro and GitHub Copilot. All but Codex wait for the listener to bind or report that it is disabled
  before checking a surviving supervisor's launch identity. The client reads
  the bearer token for each session setup and sends the draft
  ID on creation or the native ID on resume. History clients omit MCP setup.
  Native app-server connections supply history and
  account metadata and persist title changes. They never resume ACP-owned threads
  for execution. An explicit creation title is used for ingestion while the
  native name is absent. The supervisor attempts to save it when the first user
  item is readable, without waiting for assistant output, and retries at settlement.
  ACP chunks
  preserve native item IDs, seed the native reply group and reconcile the final
  stored turn and rollout accounting before idle. Approvals and scoped form
  questions use Ocman's prompt lifecycle; their resolution is published before
  the ACP callback returns. Steering opts into `promptRequired`, preventing an
  idle steer from starting an untracked turn. A
  message or tool event the supervisor refuses fails the turn, which still ends
  with one idle edge; a refused prompt suggestion is only dropped.
  `codex/transport` still
  registers the `codex` platform, launches its machine-wide supervisor
  through `ocruntime.BackendRuntime` and reattaches after dashboard restarts.
  `hostsvc/local` removes a supervisor's runtime directory, with its spool, after
  a confirmed stop; its startup sweep covers crashes. Neither touches one with a
  managed row, a tmux session or a listening socket.
  Browsing uses a separate native reader and never starts execution. All paths
  share the captured canonical Codex home; `CODEX_PATH` selects the same CLI.
  Adapter executable, home, CLI, backend identity and MCP listener form the
  supervisor launch identity. Startup recovery and launches wait until the server
  has settled that listener. Changing the identity drains and replaces the
  supervisor while prompt replies and abort remain routed to the old one. ACP offers no raw shell,
  fork-at-message or native loaded-writer probe. Those capabilities are disabled,
  not implemented through a second native writer. Native execution routes,
  notifications and loaded-writer recovery have been removed. Other owners,
  including older Ocman supervisors, are never stopped. Adapter errors never
  trigger native execution fallback or automatic prompt replay.
- **internal/server.** The HTTP mux, SSE broadcast and fanout, around 60
  handler files, plus tmux launcher and terminal host wiring. Its session paths (SSE tee,
  notify, permission replies) still drive the auto-approve pipeline. It is the
  composition root for feature modules.
- **Feature modules** (`internal/module`). Auto-approve (`internal/autoapprove`:
  per-session toggle, approved-permission notices, judge settings, judge-delay
  seed and the headless watcher), follow-up delivery (`internal/queuemod`:
  queue routes, native inbox coordination, idle flush and sweep workers,
  model quota cooldown, continuation notices and fallthrough settings),
  plugins (`internal/pluginsmod`), the `/api/tmux` controls (`internal/tmuxmod`:
  sessions and launches through the owner's `hostsvc.Host`, client list and
  switch on this machine's tmux), the browser terminals (`internal/termmod`:
  window controls and the WebSocket bridge, attached through the owner's
  `hostsvc.Host`), remote management
  (`internal/remotesmod`: `/api/remotes` CRUD + reconnect, this instance's
  `/api/settings/remote-access` status and token reveal, and the inventory
  refresh loop among the joined workers; the `remote.Manager`, its gRPC
  transport and `Start`/`Stop`, the registry, the host router and owner
  resolution stay core), routines, webhooks,
  artifacts, the Inbox, conversation sharing and read-only file browsing
  (`internal/filesystem`: directory picker, signed `/api/file/` embeds,
  owner-routed repository previews and download streams), link previews (`internal/previews`:
  `/api/previews/*`, link rules and sign-in apps; it
  sees the hub forge clients only as credentials through `Deps.Forges`, and
  app access through `Deps.Access`), git and worktrees
  (`internal/gitmod`: status, branches, checkout, diffs and worktree
  list/base ref/remove/create-and-launch through the owner's `hostsvc.Host`;
  the first send is an injected server path) each own
  their routes, background loops, MCP tools and event subscriptions. The
  server lists them once in `modules()` and hands each narrow `Deps` (store,
  guards, lookups); modules never import the server or each other. Webhooks
  dispatch to routines through an interface. Modules are built once on first use via
  the server's generic `lazy[T]` field. Sharing reacts to the typed, synchronous `module.Bus` `SessionIdle` event.
  `sessionsvc` publishes `FirstPromptAdded` once after a new conversation's
  first successful input. `sessiontitles` handles it only on the owning machine:
  Claude's adapter runs a tool-free, non-persisted Haiku helper, then a guarded
  rename updates the title without adding a turn or overwriting a manual name.
  Analytics (`internal/analytics`) owns
  the Stats/Usage endpoints, UI-usage recording, provider usage and its cost ledger, and the
  database-size sampler, stats gauges and LLM-turn scanner, all joined in its
  `Run`. Accounting reads use statev2 projections through `internal/db`.
  The session snapshot, client-activity demand leases, `/api/system/stats` and the
  server's own OTel instruments stay in core.
- **Platform settings** (`internal/platformsettings`). The backend catalog supplies
  selectable platform IDs, labels and setup eligibility. Setup notes and install
  commands come from `hostsvc.PlatformSetup`; the browser renders these without
  platform identity checks. Host flags gate worktree launches, judge model
  selection and MCP configuration. Remote capability exchange retains the
  `opencodeLaunch` alias for `sessionLaunch` on the current protocol.
  Selecting Codex in Settings
  first checks prerequisites through the local host's optional
  `hostsvc.PlatformSetupManager`. Localhost-guarded setup/install routes delegate
  to `hostsvc/local`; only an explicit install POST runs the fixed pinned adapter
  command, with a timeout, bounded output and serialized installation. The modal
  rechecks on dismissal and enables the toggle only when prerequisites pass.
  Settings saves
  the local startup selection in state.db. Startup uses it, or the
  deprecated `-platforms` flag, only to seed the first connections. Saving fences new local turns while active
  turns, pending prompts and existing queues drain. `internal/app.reloadBackend`
  then rebuilds the backend on the same address and process, including databases,
  analytics and prompt watchers. The desktop window stays open; browser SSE
  reconnection refreshes capabilities and session data.
  HTTP/SSE and inbound gRPC contexts belong to that composition; listener cleanup
  is joined before its databases close. Explicit or generated OpenCode credentials
  are resolved once per process and reused by every replacement composition.
  Claude's `platforms.ReloadIdleReader` checks project supervisors independently
  of best-effort browsing, including persisted supervisors still recovering.
- **Idle projects** (`internal/idleprojects`). An owner-local module holds the
  configurable idle timeout and minute sweep. It checks archive state, live
  sessions, queued messages, and active background work before calling
  `hostsvc.IdleProjectRuntime` on the provider adapter. Membership uses the
  launch resolver, including arbitrary linked worktrees and subdirectories.
  Deleted session directories use historical identity in the existing
  `claude-sessions.json` ownership snapshot; unmanaged retained transcripts
  cannot disable cleanup for unrelated projects.
  Only Claude supervisors are stopped. OpenCode's server is machine-wide, so it
  is excluded. Claude fences new turns with
  `/drain-idle` before stopping its supervisor. Token-scoped rollback and
  recovery preserve replacement drains if cleanup is cancelled.
  Routine dispatch already ensures its runtime before creating or reusing a
  session, so future schedules do not keep idle projects running.
- **Snooze** (`internal/snooze`). Owns `POST /api/session/snooze` and a joined
  minute-interval worker that wakes expired conversations immediately on startup
  and during operation. Validation and SSE broadcasting are injected from core.
  The MCP `sessions` tool calls the same mutation. A new snooze supersedes an
  archive still waiting for its session's turn to end.
  Archive rows, snooze deadlines and auto-archive protection remain in
  `internal/state`, shared with manual archive and unarchive operations.
- **Favorites** (`internal/favorites`). Owns `/api/favorites`, the per-platform
  favorite models. The platform registry check is injected from core; the
  `model_favorite` rows remain in `internal/state`. A favorite change makes
  the cached model lists stale.
- **Session models** (`internal/sessionmodels`). The cache behind every model
  picker: `GET /api/session/{id}/models`, and `POST /api/sessions/prepare` with
  `modelsOnly` for an account without a session. The browser keeps no list of
  its own, apart from the last prepared catalog of a new conversation
  (`lib/newSessionCatalogCache`). Memory holds up to 256 lists, one per session or directory (least
  recently read evicted). `platform_model_list` in state.db holds the last
  complete list of each platform connection. A session or directory not read
  before borrows that saved list, without another session's default and recent
  models or another directory's reasoning levels and availability, while its own
  is read. Only a platform without any list makes the request wait, or a session
  ID the platform has not claimed: only the platform can say whether it exists.
  A remote adapter remembers the IDs its owner confirmed, so a session outside
  the hub's listing waits once. It forgets one on reconnect, when the hub removes
  the session or when a later read fails.
  Five minutes is a staleness threshold, not a schedule: the next read of an
  older list is answered from the cache and starts one background read. A
  different result is announced as `ocman.session.models` with the session ID or
  the directory, and open pickers read again, also after an event-stream
  reconnect. A failed background read keeps the list and is tried again by a read
  at least 30 seconds later. `?refresh=1`, sent after `/reload` and `/restart`,
  and preparing a new conversation read the platform now and announce a
  different list too. A favorite change or a connection check makes every list
  stale, saved ones included. A read that started before the one behind the
  current list never replaces it. Favorites
  and cooldowns are applied per request, outside the cache. Checks that decide
  whether a model can run, such as routine launches, never use the cache.
- **Auto-archive** (`internal/autoarchive`). Owns `/api/settings/auto-archive`
  and a joined daily worker, started with the other session consumers, that
  archives sessions and local projects inactive beyond the configured TTL. A
  slow platform read is cut off after ten seconds so the project pass still
  runs; recent unarchives and concurrent snoozes are preserved. Composer upload
  cleanup is its own joined daily worker (`composerattachments.Sweeper`).
- **Project forge** (`internal/projectforge`). The PRs & Issues pane:
  `/api/project/{upstreams,prs,issues,pr-checks,pr-mergeability,forge-user,
  handle}` and `/api/settings/prompt-templates`. Every `/api/project/*` route
  takes an explicit owner, resolved by the server's `resolveOwner` (503 `remote_not_connected`
  for a disconnected remote); the owner's `hostsvc.Host` detects upstreams and
  fetches cross-fork heads, while the hub classifies remotes and calls the
  forge with its own clients (`ResolveForge`, `KnowsForgejo`, read at call
  time). The module keeps the bounded, collapsed upstream-detection cache and
  launches through the shared session path on the owner's compound platform.
  It contributes the `forge_issues` MCP tool, which calls the same issue list and
  launch handlers.
  Prompt templates stay hub-wide settings, not owner-scoped. Project archive
  and quick settings belong to `internal/projectsmod`. Session start belongs to
  `internal/sessionlifecycle`.
- **Projects** (`internal/projectsmod`). Owns `GET /api/projects`,
  `POST /api/projects/resolve`, `POST /api/project/{archive,merge}` and
  `/api/project/settings`. It lists the local host's projects plus the remote
  inventory, applies archive state, worktree folding, upstream keys and saved
  merges, and builds the final project catalog. Owner resolution, the remote
  inventory, broadcasts, the default agent and the queue's project-model cache
  are injected from core. It also contributes the read-only `projects` MCP tool,
  which lists checkouts per machine; core supplies configured machines and their
  registered platform IDs, without addresses. The projects index loop stays in the server; rows
  stay in `internal/state`.
- **Session lifecycle** (`internal/sessionlifecycle`). Owns prepare/start,
  progress broadcasts, first delivery, attachment uploads, direct mutations,
  reload and confirmed restart. Preparation reads catalogs without launching;
  creation validates the owner and backend before launch and applies permission
  defaults before publication or delivery. Host operations use the owning
  `hostsvc.Host`; shared mutations stay in `sessionsvc`. Direct send is an
  injected callback, shared with the queue. The server retains list/detail/SSE
  transport, auth, owner resolution, permission/question audit orchestration and
  queue/cooldown/idle ordering. Compatibility handler wrappers delegate to the
  module, whose routes are registered through `modules()`.
  Submitted setup can be archived through
  `POST /api/session-drafts/{id}/archive` without discarding its payload or
  stopping its worker. An injected archive callback writes the normal session
  marker for the stable Ocman ID. Draft reads expose that marker across tabs
  and reloads. A versioned failure acknowledgement allows an existing delivery
  error to be dismissed without hiding a later identical error. Archival and
  durable completion share bounded outcome locks; terminal sessions read their
  update watermark from the owner rather than borrowing the hub's clock.
  Archive resurfacing, including compact local and remote reads, checks setup admission before treating a
  newly bound idle session as complete; permission and question prompts still
  resurface immediately.
  Compactions started through the MCP `sessions` tool run on its joined workers,
  because a platform may answer only once the summary is written.
- **Conversation stream** (`internal/convstream`). Serves
  `GET /api/session/{id}/stream`, the Ocman conversation event (OCE) stream
  from `spec/conversation-events/design.md`. One `Hub` keeps one upstream per
  session for every subscriber, a bounded and compacted replay log with an
  `epoch:seq` cursor, and the live overlay that `stream.hello` restates. It
  settles idle edges through `LifecycleReader`, derives `waiting` and turn
  edges, and resets slow consumers. It is the only per-session browser stream.
  A suggested next prompt (`prompt.suggested`) is overlay state only: it ends with
  the next turn and never reaches canonical history. `internal/promptsuggestmod`
  owns the opt-in and hands it to supervisors through a file; see
  [Suggested prompts](../architecture-platform-connections/#suggested-prompts).
  [Conversation load resilience](../backend-load-resilience/) describes bounded
  lifecycle and display readers, transactional projection checks, reconnect
  backoff and pool/work diagnostics.
  Until native sources exist, its live source runs the owner pipeline:
  `ProxyEvents` through the auto-approve tee and sinks, then
  `internal/convevents/v1map`. Remote sessions are bridged on the hub from the
  owner's forwarded bytes, where the hub also observes git command hints.
  Sequence admission occurs before mapping, once per source frame. Mapper
  anchors keep bounded UTF-16 lengths rather than full conversation text. A
  cursorless refresh is display-only; unpositioned deltas wait for an ordered
  upstream upsert. Descendant prompts resolve through the owning platform's
  metadata, never the hub's local database. Reconnect seeds invalidate pending
  settle generations before opening the new epoch, and
  every browser write/flush has a deadline. Upstream failures are visible even
  when browser keepalives continue. Every non-resumed hello, including the first,
  triggers fenced recovery. The browser replaces REST-owned history, preserves
  the separate stream-owned live content and prompt/task ledger, and replays
  events received after the request fence. Failed history reads retry with
  exponential backoff capped at 15 seconds, retaining the recovery fence until
  success. Authentication and permanent client errors require explicit retry.
  A busy conversation with no content events for five seconds reconciles history
  even if transport keepalives continue. Content resets this timer; waiting and
  terminal states stop it. A hidden page holds this check, and only this one,
  until it is visible again. These repairs only read history, never resend input.
  Stored history is ingested after the live stream, so the browser-facing hub
  composes conversation reads; the browser never merges the two by guesswork:

  ```mermaid
  flowchart LR
      Source[Live source] --> Hub[convstream hub]
      Hub --> Ledger[Unconfirmed ledger]
      Ingest[History ingestion] --> History[(state_conv.db)]
      History -->|commit observer| Owner[Owner stream:<br/>ocman.history.committed]
      Owner --> Hub
      History --> Read[GET /api/session/id]
      Usage[(Owner's latest usage report)] -->|newest page only| Read
      Ledger --> Read
      Read -->|snapshot + stream.cursor| Browser
      Hub -->|events after cursor, ID replacements, history.committed| Browser
  ```

  - The hub's per-session ledger holds streamed messages and parts that history
    has not stored. It survives idle edges, source restarts and detaching. A
    turn's entries settle at its idle edge, terminal status, an idle reconnect
    seed, a settled lifecycle read or detach. Stream removals leave tombstones;
    rewrites discard ended turns.
  - Streamed values are kept once and appended in place, with their UTF-16
    length tracked, so a chunk costs constant work. Each ledger caps settled
    parts and messages by count. All ledgers share a 64 MB budget counting
    messages and parts: ended message groups go first (confirmed ones, then
    sessions nobody streams, oldest first). Running turns are evicted only past
    a hard ceiling of twice the budget. Ten minutes without change is a
    backstop expiry for content no read confirms.
  - `GET /api/session/{id}` (newest page) begins a read before querying history,
    lays the ledger over the stored read and returns `stream.cursor`, the hub
    position it covers, and `stream.composedMessageIds`. Older-history paging
    offsets count only messages a read returned as stored history. Only the
    cursor is read under the session lock; merging runs on a ledger capture,
    and only entries unchanged since the capture are confirmed.
  - A read that stores a settled entry at least as completely, or stores its
    message as completed, confirms it. History only moves forward, so reads
    that begin later skip confirmed entries, reads that began earlier still
    overlay them, and they leave once no earlier read is open. Tombstones clear
    the same way once a read no longer holds the row, so history can re-add it.
    No timer is involved. A settled message missing from a read that stores
    later messages is forgotten, not tombstoned, since ingestion order is not
    guaranteed. Remote owners return history uncomposed; the hub that streams
    the session composes it once.
  - The newest page also carries the owner's latest reported context and optional
    cumulative cost. The composer refreshes them on open and when it rereads the
    conversation after a turn. A usage-only update does not trigger a new read.
    The composer never requests the full Session Info projection for these values.
  - `statev2.DB.OnCommitted` notifies the owner after each commit. Owner session
    streams forward a coalesced `ocman.history.committed` synthetic frame,
    mapped to `history.committed`, including through remote tunnels.
  - When Antigravity confirms a saved step mid-turn, `message.removed`
    carries its `replacementId`. The browser moves the live message and
    its parts to the saved ID in one update, preferring already loaded rows.
  - Every browser read replays only the content events after its cursor, so
    older stream copies never overwrite newer stored metadata. Metadata, child
    and status events always replay; the read does not compose them. A settled conversation rereads
    on `history.committed`, which backfills content the stream missed.
- **Session recovery** (`internal/sessionrecovery`). A workerless service owns
  interruption history, replacement membership, admission and stop fences, and
  confirmed-stop reconciliation. Runtime hooks and history reads call it through
  thin server adapters. Persistence stays in `internal/state`; callbacks resolve
  the current local host and platform. OpenCode machine-server replacement uses
  this service, and every OpenCode session is a member of a replacement; Claude supervisor recovery stays in `platforms/claude/transport`.
- **autoapprove.Judge.** The safe-command cache runs before backend selection.
  Each uncached permission selects a judge through `Deps.SelectJudge`, defaulting
  to the registered OpenCode adapter's port discovery. When no OpenCode instance is reachable and
  `claudecode` is enabled, `autoapprove.ClaudeJudge` runs `claude -p --model
  haiku` with no tools. With neither, an explicit `needs-user` verdict leaves the
  prompt unanswered.
- **Session approval rules.** `/permissions` reads request history and edits
  Ocman-only allow/ask/deny patterns through the auto-approve module. Rules are
  keyed by platform and session in state.db, apply to native nested subagents,
  and precede native-mode auto-approvals, cached verdicts and the AI judge.
  A final reply check serializes with saves so an older judge cannot bypass a
  newly saved ask/deny. Remote platform adapters forward policy reads and writes
  to the owner over `SessionPermissionPolicy` RPC. Rules and rule-based replies
  never enter native agent settings or other sessions.
- **Session summary reads.** Pinned sessions outside the recent window use
  `platforms.SummaryReader`, served from the statev2 list projection. Remotes
  return the owner-local row through `SessionSummary` and stamp its compound
  platform on the hub. Older owners fall back to session detail. Session-list
  SSE invalidations trail by 150 ms with a 500 ms maximum wait, finish existing
  reads before refreshing, and retain one follow-up when another event arrives
  during the refresh.
- **Owner-local session usage.** Routine statistics read
  `platforms.UsageReader`. Remote adapters forward to the owner's `SessionUsage`
  operation over the existing token-authenticated connection, returning the
  owner's recorded and estimated costs keyed by session ID, including
  descendants. Owners that answer Unimplemented report
  usage unsupported without falling back to hub-local sessions. Routine stats
  retain all-run counts and average duration and refresh billing at most every
  30 seconds while their tab is open.
- **Follow-up queue.** `internal/queuemod` owns delivery coordination over
  `internal/queuesvc`, which drains one held message per turn. Queueing remains
  an explicit composer gesture. Native backend inboxes are preferred only when
  no durable hub backlog exists; uncertain native sends are surfaced without
  replaying into the hub queue. Direct send and runtime recovery are injected
  server functions shared with the other session paths.
  Each decision uses `platforms.LifecycleReader` for settled status and the
  latest message identity. The local adapter reads one session and its newest
  message, without parts, tree or costs. Remotes settle on the owner and return
  that same bounded DTO through `SessionLifecycle`. Older owners without the
  RPC fall back to session detail. A guarded sweep reads lifecycle under the
  session lock and checks guard generation before reusing that read.
  Idle-edge flushes still trust the edge regardless of the status read.
  The server records model-provider cooldown through the module before admitting
  a flush and publishing `module.SessionIdle` to ordered bus subscribers. A
  continuation consumes that edge so held follow-ups wait for its turn to end.
  Plugin completions ask the queue module whether a failed turn is being
  continued, and report the failure only when it is final.
  Retry resets and notices use compound platform/session identities. The module's
  `Run` stops admission on cancellation and joins accepted sends and the worker
  dispatcher, allowing durable dequeue receipts to finish before state.db closes.
  Owner-side cooldown reads run outside the admission mutex with a lifetime-bound
  deadline. Shutdown joins admitted idle handlers before closing the dispatcher;
  a cancelled read leaves its queued payload held for recovery.
  Sweep iteration and pre-send lifecycle/model reads stay cancellable and bounded.
  Only actual admitted delivery and durable dequeue/failure receipts detach
  cancellation, so a stalled owner read cannot hold shutdown open indefinitely.
  `sessionsvc.PrepareSendMessage` resolves the adapter, model and first-prompt
  metadata before returning a mutation-only delivery callback. Shared runtime
  recovery still reads through the preparation lifetime, including before retry.
  Project model settings and provider cooldown persistence retain their existing
  state tables; the combined project-defaults route invalidates the module cache.
- **platforms.SessionEventSink.** The registry installs status and idle callbacks
  on lifecycle-producing adapters, including adapters registered later. OpenCode's
  watcher feeds the same server callbacks. Adapters update their live view before
  calling the sink; idle means a completed turn. A `limited` session carries
  `resetsAt` in Unix milliseconds and stays non-idle for queue sweeps, routine
  completion and plugin replies. The status patch updates the browser's list and
  header without a new protocol or polling loop.
- **platforms/provider.** The generic adapter negotiates capabilities and protocol
  versions through `/hello`. Shared DTOs in `internal/providerprotocol` define the
  socket contract. Each adapter owns its session, live-status and pending-prompt
  caches; `WatchEvents` replays sequenced v1 events and feeds the shared status and
  idle sinks even without a browser. Runtime management owns the watch context.
- **providersupervisor / ocruntime.BackendRuntime.** A supervisor wraps a
  platform backend and serves it on a private unix socket. `PromptStore` in
  `providersupervisor` owns shared pending-prompt bookkeeping across Claude,
  Codex, Antigravity, Grok, Junie, Kiro and GitHub Copilot backends. It refuses an answer too large to record
  before delivering it. No backend retries a publish: the spool refuses only an
  event it would refuse again. Claude
  browsing runs inside the ocman process, one per machine. Sessions ocman launches run
  in `ocman provider claudecode`, which `ocruntime.BackendRuntime` hosts in
  tmux, one per repository root, persisted in `managed_provider` and re-probed
  with `/hello` on recovery, so turns and prompts survive an ocman restart.
  Out-of-range versions stop new turns through `/drain` and are replaced only
  after all sessions settle. The supervisor sequences each outbound event and
  retains it in a per-session in-memory spool, which a restarted dashboard
  replays; it does not outlive the supervisor. The headless watcher
  acknowledges completed turns; browser snapshots pin replay cursors until their stream attaches, so
  truncation cannot erase the REST-to-SSE gap.
- **platforms/claude/provider.** The `claudecode` platform's backend. The in-process
  browsing supervisor indexes `<CLAUDE_CONFIG_DIR or ~/.claude>/projects`
  into the disposable `claude-index.db` beside `state.db` (path, mtime and size
  keys; list projection, per-message byte offsets, subagent links), kept current
  by directory watches plus a 5 s mtime sweep. Detail pages read only their byte
  range through the single Claude to v1 converter; subagents are child sessions
  linked from their Task/Agent part, or listed on the Workflow part whose run
  started them. Sessions ocman launches are driven by pooled
  `claude` children in the project supervisors (pipes, cap 20 across the
  machine, 10 min idle, `--resume` on the next send)
  started with `--permission-prompt-tool stdio`: each `can_use_tool` becomes a v1
  `permission.asked`/`question.asked`, decided first by the adapter's ocman-side
  `provider.Rules` store, then by the autoapprove pipeline and the user. Their
  children initialize before the first prompt and acknowledge model/interrupt
  controls. `internal/platforms/claude/launch` supplies the shared Agent SDK environment to
  sessions and helpers. Their status follows Claude's foreground session-state
  and result events, independently of delegated background tasks;
  terminal sessions use the transcript tail settled by
  `db.SettleSessionStatus`.
- **sdk/protocol.** External wire DTOs, bounded NDJSON, version negotiation,
  handshake and stream-order validation, executable discovery, and description
  validation. It lives in the public `github.com/ocman/ocman/sdk` module (nested
  in `sdk/`, standard library only, tagged `sdk/vX.Y.Z`); the host imports it
  directly, so the protocol has a single definition. `internal/pluginsmod` mounts it: its `Start` scans once (right
  after auto-approve seeds the judge delay, before the other modules); `RescanPlugins` repeats the scan and records identities, checksums,
  and conflicts in state. Its `Run` drives the conversation reply pump and
  reconciliation; the server stops its processes after the listeners close, before workers are joined. The module supervises
  one serve process per enabled local plugin from its private data directory, with
  bounded calls/output, cancellation, restart cutoff and process-group shutdown.
  Process health is durable; sensitive stderr stays bounded in local memory.
  Authenticated management routes expose catalog, health, grant approval and
  revocation, configuration validation/update, restart/retry, and data removal.
  Mutations and redacted stderr reads require localhost and safe browser origins.
  Configuration reaches the child on a private inherited descriptor before
  readiness; failed activation restores the last working public and secret values.
  Authenticated action list/invoke/download endpoints use the action broker. It
  filters context by each action's approved grants, requires host-issued confirmation
  tokens when declared, and returns only typed results. Grant changes serialize with
  dispatch and are checked again before results or artifact bytes are returned. See the
  [wire contract](https://github.com/ocman/ocman/blob/main/sdk/protocol/README.md).
  The remote `PluginOperation` RPC accepts a closed set of host operations, never
  raw stdio messages. Both transports use the same lifecycle and action broker.
  Catalog identities are `(ownerId, description.id)`; nested capabilities and
  instances inherit that owner. Management and artifact endpoints take `ownerId`.
  Project-scoped workspace homepages read typed documents for known projects.
  Plugin-local homepages instead list configurations with one owner-routed read,
  without enumerating projects. Editors reuse the app project picker for
  owner-local multi-project fields; plugin responses remain data, never UI code.
  Action requests distinguish the installation `ownerId` from `context.ownerId`.
  Project/session listings combine the owner's owner-scoped actions with the hub's
  hub-scoped actions. Owner-scoped actions run on the owner; hub-scoped actions run
  only on the hub. Global placements always resolve to the hub. Explicit disconnected
  project owners fail closed. Remote secret updates pass through without hub
  persistence, and responses contain secret presence only.
  Configuration writes are capped at 1 MiB of canonical JSON; catalog responses
  are capped at 16 MiB on both transports.
- **sdk/plugin.** Optional public Go lifecycle and action helpers reuse the canonical
  protocol DTOs and validators. `sdk/plugin/conformance` runs black-box executable
  tests, including host-broker grant checks. `sdk/examples/ocman-plugin-fixture` is the
  deterministic executable used by the supervisor integration tests. Plugins in
  other languages can implement the same NDJSON contract directly.
- **Plugin persistence.** `internal/state` stores discovered identities, capability
  instances, enablement, grants, health and public configuration in schema v91.
  Schema v92 adds operation receipts committed before action dispatch, preventing
  replay after a host restart even when the original outcome is unknown.
  Secret snapshots use separate `0600` files beside the configured database;
  plugin-owned data uses its own directory. Configuration checkpoints restore
  public values and secret references together. Disable and removal retain data;
  permanent deletion is explicit. Catalog reads expose secret-presence flags only.
- **Factory plugin.** The external Factory plugin owns the Epic graph,
  dispatcher, database and browser UI. It launches and controls sessions
  through the managed-session broker and exposes its tools through the plugin
  tool broker. The core retains legacy Factory tables and session provenance
  for existing installations. See [Factory](../features/factory.md).
- **platforms.Registry.** The session-scoped seam. One adapter per platform;
  remotes register as compound-ID platforms so handlers can't tell local from
  remote. `platforms/identity` holds built-in IDs without depending on adapters
  or databases; the compound-ID helpers and `ErrRemoteOffline` live in
  `internal/platforms`, so modules never import the gRPC client to parse one.
- **hostsvc.Router.** The directory-scoped seam (git, worktrees, tmux,
  projects and forge-repository detection/fetch). It resolves the owning host
  and delegates, the same transparency
  trick as the registry. Create requests carry a platform, defaulted from
  `platform.default` independently of the model. Routines
  persist that choice. `EnsureRuntime(ctx, platform, dir)` selects the
  owner's runtime; adapters can implement `hostsvc.RuntimeEnsurer` for
  non-OpenCode runtimes. Optional `hostsvc.RuntimeAvailability` reports native
  launch prerequisites separately from browsing. Claude requires its resolved
  CLI and tmux; missing either leaves transcript browsing available.
  `EnsureRuntimeResult` carries an endpoint and an
  opaque `ocruntime.Instance`; `Port()` is empty for non-TCP endpoints.
  OpenCode worktrees still share one project instance, or the v2 machine
  server, with a per-session working directory. There is no process per
  worktree. The old `EnsureProjectOpencode` gRPC method remains an OpenCode
  alias for one release. Only tracked instances are reused; persisted entries
  must pass an API identity probe after restart. The only external instance
  adopted is OpenCode v2's registered background service, and only when reading
  the default database. Ocman authenticates it using the service configuration's
  password unless credentials were explicitly configured. Authentication rejection
  returns an error without launching a competing server; a busy service is awaited.
  The service is never persisted, stopped or restarted by ocman. A healthy
  server ocman launched before the service registered is kept, because OpenCode
  has no admission fence and an automatic stop could interrupt a turn; the host
  logs a throttled warning and `/restart-opencode` switches to the service.
  Platforms that own their runtime, such as platform connections, expose
  `hostsvc.RuntimeRestarter`, which that command uses for local sessions
  instead of the host's managed inventory. Unless a forced restart was
  confirmed, the connection's host reads the outgoing server's own active turns
  (`ocruntime.IdleReader`) inside the restart flight and returns
  `hostsvc.ErrRuntimeBusy` on running or unknown activity; only a refused
  connection counts as a definitely stopped server. Without an
  admission fence, a turn admitted between that check and the stop is still
  interrupted; this is an accepted limit. Checked and confirmed restarts share
  one singleflight key, so overlapping requests stop the server once and share
  the result. A confirmed request that joined a declined check retries bound
  to the server that check kept, and stays bound to it; if another restart
  already replaced it, the retry returns the currently routed server without
  changing any runtime, even when a check of the replacement declines. A
  recorded restart result is reused only while its endpoint is still routed. Without configured credentials, `ocapi.Auth.WithRegisteredService` sends the
  registration's endpoint its own password per request and every other server
  ocman's, so a late service is authenticated without rebuilding clients.
  The local Host probes the machine runtime at startup and every minute, with
  a two-second deadline. Inventory reads use the validated
  in-memory routing map without network probes. Definite failures revoke routing
  but retain cleanup handles; inconclusive probes preserve warm authorization.
  Launches and routing changes invalidate discovery immediately through the
  Host's `RuntimeInventoryChanged` hook (`internal/tmux` knows nothing about
  the adapter), and stale scans cannot repopulate an invalidated port cache.
  Discovery state is an `opencode.Discovery` owned by each OpenCode adapter,
  so a backend reload's new adapter starts with no stale ports or affinity. The server joins the health worker
  before closing databases. `RestartProjectOpencode` stops and relaunches the tracked
  instance. Owner-local replacement callbacks use machine-wide membership:
  replacing the shared OpenCode server affects sessions in every project and
  worktree, without launching a server or requiring a new RPC.
  `ReloadOpencode` requires a readable, matching server-default v2
  location directory for managed servers. The registered service uses its
  registration and credentials instead, since ocman did not choose its launch
  directory. Reload calls the owning machine's v2
  `/api/location/reload` endpoint through the same Host/gRPC seam, retaining
  the process and running turns while refreshing configuration and the owner's
  cached catalogs. Pending permission and question prompts are cancelled.
  Terminal hook installation and removal target the local Host through the
  optional `HookPluginManager` seam; hook status events still reach the platform.
- **internal/composerattachments.** Owner-local attachment cache storage and
  seven-day cleanup. HTTP uploads stream through `Host.SaveComposerAttachment`;
  remote owners receive a metadata packet followed by bounded byte chunks over
  gRPC, avoiding the unary message limit. Only the owner writes the file, and
  its returned path is referenced in the prompt. Interrupted/oversize uploads
  remove their partial file; multipart bodies are not spooled on the hub.
- **internal/ocruntime.** The runtime abstraction behind the managed launch
  path. A `Runtime` interface (`Launch`/`Probe`/`Stop`) hides how a project's
  opencode is hosted; the native-tmux implementation runs headless
  `opencode serve --port N` on `tmux -L ocman-agents -f /dev/null`,
  isolated from the user's tmux server and configuration. One server runs
  per machine, kept up by `RunMachineSupervisor`,
  preferring the registered service on the default database. A managed launch
  whose health probe stays inconclusive is retained and probed again, not killed.
  The runtime uses an ocman-allocated loopback port and
  probes authenticated `GET {endpoint}/config` for health. It is where the container runtime (epic
  #375) plugs in as a second implementation.
- **platforms/opencode/apiv2.** OpenCode v2 compatibility. `ocapi.Auth.Transport` wraps
  every OpenCode HTTP client in `ocv2.Wrap`. On a machine whose `opencode` is v2,
  the wrapper answers v1 routes (sessions, messages, prompts, permissions,
  questions as v2 forms, catalogs, `/event` and `/global/event`) with v2
  `/api/*` calls. The SSE translator re-projects v2's typed events into v1
  `message.*`/`session.*` events. `ConvertMessage` is the single v2→v1 message
  converter: the HTTP layer, the event translator and `internal/db`'s TEMP
  views over `session_v2`/`session_message` all use it, so part ids agree
  everywhere. v1 servers are never probed.
- **platforms/opencode.** Wraps the read-only DB queries (`internal/db`) plus
  an HTTP client that attaches to managed instances or the registered v2 service.
  The local Host supplies the tracked runtime inventory after API identity
  validation; other external processes are never scanned or adopted.
  One process-wide `/global/event` stream
  per instance keeps pending permission and question state in memory across
  all session directories. The same live stream captures completed bash parts
  containing Git commit summaries and stores immutable observations in
  `state.db`; transcript reads never trigger capture.
- **internal/routines.** Validates and stores manual, timeout, one-time and
  cron routines. Manual and scheduled dispatch share the durable occurrence
  claim, launch a fresh managed session through `hostsvc.Router` and
  `sessionsvc`, and leave the run active until platform-neutral session status
  reports success or failure. Startup resumes observation of linked runs.
  Timeout schedules become an absolute due time when saved. Cron schedules
  use a five-field expression and IANA timezone. Webhook polling is an
  independent owner-local/remote delivery loop. Unbound routines resolve a
  launch-time directory or repository URL against the owning Host's project
  index. Canonical keys use the projects module's final catalog through an
  injected callback, preserving merge representatives and owner checks. Runs atomically
  snapshot its directory in the run claim. The dashboard prompts for a project;
  webhook subscriptions can extract it from a configured JSON pointer. Fixed
  routine projects cannot be overridden, and webhook targets stay owner-local.
- **internal/notifications.** Authenticated, same-origin push subscription routes
  and joined observation/delivery workers. Slow sends do not stall snapshots;
  failed or stale owner reads preserve the baseline. It reuses the server's notification projection,
  identifies completions by the bounded platform lifecycle read, and persists
  VAPID keys, subscriptions and delivery receipts under its module schema.
  Delivery and retries reread the owner-scoped notification page, but only
  probe lifecycle for due completion keys. Payload and badge come from the queue.
  Each send adds the tags of that device's earlier alerts which the last complete
  snapshot no longer lists, and the service worker closes them after showing the
  new alert. Alerts of sessions the snapshot did not read are left alone.
  Snapshots reuse settled lifecycle reads for unchanged rows until an event names
  the session or the two-minute check runs; delivery never reuses them.
  `webpush-go` handles encryption and signing. Known browser push-service hosts
  are allowlisted, redirects are refused, and transient sends have bounded retries.
  The page confirms server subscription state before suppressing local alerts.
  Shared notification snapshots and push payloads update the installed app's
  numeric attention badge. Notification routes carry an explicit owner and reveal
  the conversation even when a mobile overlay was already open.
  The owner's `ListPermissions` RPC annotates cloned prompts with its judge
  deferral decision, so the hub does not guess remote notification eligibility.
  See [Notifications](../features/notifications.md).
- **Legacy Workflow storage.** The `workflow_*` tables remain in `state.db` as
  inert historical data. No API, MCP tool, UI, or scheduler reads them. A DAG
  cannot be converted losslessly to one routine prompt, so recovery is a
  manual read-only SQLite export.
- **internal/mcp.** The MCP server exposes read-only session inspection,
  session creation, existing-session messaging, bounded waiting, creator-only
  stopping and `embed_file`, plus the tools modules contribute:
  `inbox`, `webhooks`, `routines` and `artifacts`. File embedding uses signed tokens
  whose key is persisted in `state.db`; `internal/filesystem` mints and serves
  them. Session messaging resolves the recipient's canonical identity or
  unambiguous platform, then uses the shared `sendNow` and `sessionsvc` path,
  which never creates a session or touches the held queue. With `queue: true` it
  goes through `queuemod` and `queuesvc` instead, which record the verified
  calling session with the held message. Agents can list a session's held
  messages, but cancel only those queued through this tool.
- **internal/mcpauth.** The dedicated loopback MCP listener (`/mcp`, `/hook`)
  requires a per-install bearer token. `mcpauth` generates it once, seals it
  in `state.db` and publishes it 0600 as `<state dir>/mcp-token`. OpenCode's
  installed entry references that file through `{file:...}`; the Claude and
  Codex supervisors and `ocman hook` read it themselves, so the token never
  appears in argv, URLs or `opencode.json`.
- **internal/profiling.** The opt-in `-pprof-addr` listener serves Go CPU and
  memory profiles on loopback only. `internal/app` starts it once per process,
  outside the server composition, so it has no route on the dashboard, MCP or
  remote listeners. See [profiling](profiling.md#capture-go-profiles-from-a-running-backend).
- **internal/diagnostics.** `GET /api/diagnostics` builds the text report users
  attach to bug reports: version, setup checks, platform kinds, remote health and
  the newest log lines, with known credential formats removed. It is made on
  request, needs a login and is never sent anywhere by ocman.
- **Request IDs.** Every HTTP request gets an ID, returned as
  `X-Ocman-Request-Id`. `httpx.LogContextHook` adds it, and the trace ID, to log
  lines made with the request's context. `internal/remote` passes both on over
  gRPC, so a remote's log lines name the hub's request.
- **Inbox.** The `inbox` MCP tool is deliberately limited to `help`, `send`, and
  `recall`. Sends write the owning host's `state.db`; remote sends and recalls
  cross the owner-routed gRPC seam. The browser alone lists, reads, and
  archives Inbox state through REST. Messages carry Permission, Factory, Routine,
  or Primary categories. The headless permission watcher creates owner-local
  actionable messages even when auto-approval is disabled. Successful replies,
  including TUI and automatic replies, archive them; a periodic reconciliation
  handles missed events and aborted requests. Permission replies use the existing
  session service with an explicit platform, including remote compound IDs.
  Routine completion writes its notification in the same transaction as the run
  outcome. Historical Factory messages retain their category.
- **internal/mcpskills.** Embeds the shared MCP user skills. Platform adapters
  consume this catalog separately from the repository's `.agents/` guidance.
- **internal/opencodeskills.** Extracts the bundled skills into
  the connection's native data home and links them under its config directory.
  A conflicting path or redirected `skills/` directory prevents provisioning
  and is reported in Settings. An adopted shared service is left untouched;
  Settings explains where to add the skills manually.
  Provisioning unlinks verified copies of the retired Factory skill. An unlink
  failure is logged and active skills still provision. The managed Claude
  marketplace removes verified copies when refreshing its bundle.
  An already provisioned managed connection does not rewrite its skills when
  restarting its OpenCode server.
- **internal/state.** Ocman's writable SQLite store: migrations, settings,
  routines and their immutable run snapshots, legacy inert Workflow rows,
  and historical Factory rows. `Open` runs two batches.
  The core sequence (`schema_version`, append-only, v1 onwards) covers every
  table whose queries live in this package, including the tables of today's
  feature modules. Each module's own tables use a `state.ModuleSchema` and the
  `module_schema_version (module, version)` ledger. The server lists these
  schemas in `ModuleSchemas()`. Each batch is transactional and fails closed.
  An existing database is backed up once per `Open` before anything changes:
  module migrations reuse the core batch's backup when it ran and take their
  own only when the core schema was already current. A fresh database gets
  none. The daily `internal/statebackups` worker starts after every migration
  has succeeded and keeps the newest three backups through `RotateBackups`.
- **forge and integrations.** Forge-agnostic types in `internal/forge`, per-forge
  HTTP clients in `internal/forge/{github,forgejo}`. PR/Issue handlers obtain repository
  identity from the owner Host, then use the hub clients for metadata.
- **internal/previewauth.** Machine-level credentials for private link
  previews. ocman is a personal tool, so every token and grant belongs to the
  hub machine (one fixed viewer ID, `machine`, keyed by this instance's ID),
  usable by any request with app access (auth cookie, or a direct un-proxied
  loopback client when auth is off). Personal tokens are pasted in Settings
  (`POST /api/previews/token`), checked with the provider's identify call and
  stored without expiry; OAuth sign-in (Slack, Jira, or any provider with an
  app) uses a one-time state, PKCE when supported, one exact redirect URI
  (`<public base>/api/previews/oauth/callback`) and same-origin return paths.
  Client secrets stay server-side; tokens are AES-GCM sealed per
  owner/provider/workspace with the row key as associated data, refreshed
  under a per-grant singleflight, and deleted on `invalid_grant`, a 401 or
  removal.
- **Preview ownership across remotes.** The hub holds every credential and
  makes every provider call, also for a remote's sessions; nothing is routed
  to the remote. An explicit `remoteId` that is not connected fails closed
  with a bare 503 before any credential or cache is touched.
- **internal/linkpreview.** Normalized previews behind
  `POST /api/previews/resolve` (text in, `Preview` list out; TS mirror in
  `frontend/src/lib/previews.ts`). Only *configured* providers register a
  `Resolver`; resolvers recognize known direct URLs and custom link rules
  carrying a `provider` (the rule's replacement link stays the client-side
  fallback), deduped by resource and capped at 20 per text. Metadata fetches go
  through `linkpreview.API`: the resolver's fixed API hosts, validated path
  segments, the stored token, no redirects, 1 MiB bodies, 10 s timeouts.
  Results are cached per owner/provider/workspace/resource with in-flight
  dedup, 4 concurrent fetches, a 60/min per-grant budget and `Retry-After`
  backoff. With several workspaces for one provider the service tries each
  and returns the first that previews. `GET /api/previews/providers` is the
  browser's whole view: each supported provider, whether it is configured,
  its link hosts, account display names, and the rule patterns routed to a
  configured provider. `useProviderPreviews` only posts text with a link on
  a configured host or a routed-rule match, so unconfigured links never cost
  a request. Explicit markdown-link hover requests can also resolve public
  Open Graph metadata, as described below. Cards carry no connect flow; Settings → Link previews manages
  tokens and sign-ins, and `ocman:preview-auth-changed` reloads previews.
- **Open Graph hover previews.** Markdown links wait 500 ms on hover or keyboard
  focus, then resolve through the same endpoint with `openGraph: true`. A rich
  provider result wins; otherwise one public HTTP(S) page supplies `og:title`,
  `og:description`, `og:site_name` and `og:image`. This explicit fallback requires
  app access and shares the metadata cache, aggregate fetch budget and concurrency
  limit. Upstream backoff is origin-scoped and honors bounded `Retry-After` values.
  Its credential-free client validates DNS addresses before dialing and on every
  redirect, rejects private networks and nonstandard ports, and bounds HTML to
  1 MiB. Images go through `/api/previews/image`, with the same address checks,
  a 2 MiB limit and raster-only responses. The browser never fetches the image
  host directly. Missing metadata leaves the original link alone.
- **Forge previews** (`linkpreview.Forge`, `internal/previews/forges.go`).
  GitHub, every https Forgejo host (tea logins, saved-token hosts and app
  hosts) and GitLab hosts (`gitlab.com`, saved-token and app hosts) resolve
  PR/issue/commit links. A saved token or sign-in wins; without one the
  resolver is a `linkpreview.Fallback` with the machine's env/CLI token
  (anonymous for GitLab), which previews private repositories for any
  request with app access (`WithOwnerAccess`) and public ones otherwise
  (repository visibility is checked before the resource is read).
  GitHub/Forgejo PR metadata includes `headSha`. A resolve request with
  `checksSha` accepts exactly one recognized PR URL and a validated SHA,
  then uses the same forge checks clients as the sidebar with the preview's
  selected credential and redirect-disabled HTTP client. These checks calls
  use the clients' 8 MiB response bound instead of `linkpreview.API`'s 1 MiB.
  The preview service caches checks for 15 seconds and retains its per-grant
  budget, concurrency limit and rate-limit backoff.
  Visible unfinished checks poll every 5 seconds with a cache bypass.
  Explicit refresh reloads PR metadata and bypasses the checks snapshot for
  its current head while retaining grant and
  rate controls. Checks HTTP 401 and ordinary 403 retain their status for token revocation
  and denial classification, and provider retry deadlines reach the backoff.
  Quota/secondary-limit 403 responses are classified as rate limits instead.
- **Slack previews** (`linkpreview.Slack`, opt-in via
  `OCMAN_SLACK_PREVIEW_CLIENT_ID/_SECRET`). A dedicated OAuth app yields a
  machine-wide *user* token (`user_scope`, bot tokens refused); conversation.v1
  bot tokens and grants are never used. `/archives/{channel}/p{ts}` links
  (plus `thread_ts` replies) resolve only when `auth.test`'s workspace URL
  matches the link host, and channels Slack reports private/DM/MPIM are
  denied before any message is read. Slack `ok:false` codes map onto the
  shared 401 (grant forgotten) / 403 / 404 / 429 handling.
- **Notion previews** (`linkpreview.Notion`, opt-in via
  `OCMAN_NOTION_PREVIEW_CLIENT_ID/_SECRET`). A public connection
  (`owner=user`, JSON token/revoke bodies with Basic auth) stores one grant
  per Notion workspace (or an internal integration token, identified via
  `GET /v1/users/me`); the shared pages are the whole permission model. Page links on notion.so / notion.com / app.notion.com /
  `*.notion.site` resolve by page ID to the API-returned URL; routed ticket
  identifiers run `POST /v1/search` and match titles by whole token. If no title
  matches, bounded data source discovery reads the `unique_id` prefixes from
  the shared schemas and queries matching sources by exact ID number. Several
  matches become `Choices` (state `ambiguous`), none is `not_found`. An
  unshared page is a 404 once the cache expires; a removed connection is a
  401 and forgets the grant.
- **Linear previews** (`linkpreview.Linear`, opt-in via
  `OCMAN_LINEAR_PREVIEW_CLIENT_ID`). Authorization code + PKCE with the
  `read` scope; the rotating refresh token is stored per Linear organization; a
  personal API key (`lin_api_…`, sent without `Bearer`) works without an app. One GraphQL query returns the organization and the issue;
  a link whose workspace `urlKey` differs from the grant's is `not_found`.
  GraphQL error codes (`AUTHENTICATION_ERROR`, `FORBIDDEN`, `RATELIMITED`,
  often on HTTP 400) map onto the shared 401 / 403 / 429 handling.
- **Jira previews** (`linkpreview.Jira`, opt-in via
  `OCMAN_JIRA_PREVIEW_CLIENT_ID`). Atlassian 3LO authorization code with
  `read:jira-work read:me offline_access`; one grant per
  Atlassian account (one rotating refresh token spans its sites). Each fetch
  lists `oauth/token/accessible-resources` and calls
  `api.atlassian.com/ex/jira/{cloudid}` for the site matching the link host,
  which is never contacted itself. An identifier found on several sites
  becomes `Choices`.
- **GitLab previews** (`linkpreview.GitLab`; `gitlab.com` by default, other
  hosts once they have a token or an `OCMAN_GITLAB_PREVIEW_APPS` app). One provider `gitlab:<host>` per instance
  (authorization code + PKCE, `read_api`), so grants never cross instances.
  Project paths are sent as one `%2F`-escaped segment
  (`API.WithEncodedSlashes`). Public projects preview anonymously after a
  visibility check; every call dials through a resolve-once, address-checked
  dialer (no loopback/link-local; no private ranges for gitlab.com).

### Platform package dependencies

```mermaid
flowchart LR
    App[Application] --> Claude[claude/transport]
    App --> OpenCode[opencode/provider]
    App --> CodexT[codex/transport]
    App --> Agy[antigravity, grok, junie,<br/>kiro and copilot]
    Claude --> Socket[platforms/provider]
    CodexT --> Socket
    Agy --> Execution[acp/execution] --> Socket
    Supervisor --> ACPB[acp/backend]
    Supervisor --> CodexB[codex/provider]
    CodexB --> AppServer[codex/appserver]
    Socket -->|Unix socket| Supervisor[providersupervisor]
    Supervisor --> Backend[claude/provider]
    Backend --> Launch[claude/launch]
    OpenCode --> API[opencode/api]
    OpenCode --> V1[opencode/apiv1]
    API --> V2[opencode/apiv2]
```

**Tool-free helpers.**

```mermaid
flowchart LR
    Caller[Owner-local caller] --> Owned[owned.Adapter]
    Owned --> OpenCode[opencode/provider]
    OpenCode -->|deny-all session, then delete| Server[OpenCode server]
    Owned --> ClaudeT[claude/transport]
    ClaudeT --> Helper[claude/provider ToolFreeHelper]
    Helper -->|one process, no supervisor| CLI[claude CLI]
    Owned --> Copilot[copilot]
    Copilot -->|one process, then delete over ACP| CopilotCLI[copilot CLI]
    Owned -->|tokens and cost only| Store[(statev2 helper usage)]
    Store --> Analytics[analytics]
```

`platforms.ToolFreeHelper` answers one question in a
temporary native session that the platform itself keeps from using tools.

- OpenCode denies every permission when it creates the session. The prompt is
  sent only after the server returns that rule as stored. The session's marked
  ID is dropped where events, history changes, status and database rows enter
  ocman.
- Claude runs one process with every tool denied, outside the supervisor, and
  discards the run unless its first event lists no tools. The process has its own
  process group, and keeps its helper slot until nothing in that group runs
  (`internal/procgroup`).
- Copilot runs one process with an empty tool list, outside the supervisor, and
  discards the run if its version can't enforce that or a tool call shows up. The
  session it saves is hidden by its working directory, then deleted by Copilot itself.
- Codex, Antigravity, Grok, Junie and Kiro don't guarantee this, so they don't offer it.
- `owned.Adapter` stores the helper's tokens and cost, but not how it ended, in
  `statev2` under a separate source, linked to the conversation that asked.
  Analytics adds that usage to tokens and spend only, never to sessions, requests,
  latency or outcomes.
- A run whose session can't be removed returns `ErrHelperNotCleaned`, with its
  answer if there is one. The caller keeps the helper ID and cleans up later.

**Side questions.** `internal/asides` answers `/btw` with a tool-free helper. The
server reads the conversation the way the browser sees it, across platform
switches and with live output, and `internal/transcriptbrief` shortens it to a
byte budget (shared with `internal/sessionhandoff`). The owner of the session
stores the question, runs the helper and stores the answer in `state.db` under
the conversation's root ID. Nothing passes through sending, the queue or the
conversation lock. Remote sessions use the `Asides` RPC, which carries the
transcript snapshot and fails when the owner is disconnected or too old. The
owner publishes `ocman.asides.changed`; browsers refetch on it, poll while an
answer is pending, and poll slowly for sessions on another machine that have a side
question, because its events don't reach them. Helpers are recorded before
they start and removed after success, failure, stop or the next start. The owner
bounds waiting and running questions per conversation and per machine, and the
size of the list it returns.

`@btw-N` in a message the user typed is the one way into the main thread.
`prepareSendNow` asks the owner for the quoted block just before delivery, adds
it to the message, and records what was shared once delivery succeeds. Queued
rows keep the token and wait while the answer is pending. Text from other senders
is never expanded. The browser folds the block back into a chip.

**Continue as session** returns the aside and the bounded conversation as a first
message. The browser starts an ordinary session with it through
`/api/sessions/start`; the main session isn't involved.

```mermaid
sequenceDiagram
    participant Browser
    participant Hub as internal/asides on the hub
    participant Owner as internal/asides on the owner
    participant Lifecycle as internal/sessionlifecycle
    Browser->>Hub: POST asides/N/continue
    Hub->>Owner: quote btw-N (local, or Asides RPC)
    Hub->>Hub: read the conversation
    Hub-->>Browser: title, first message, directory, model
    Browser->>Lifecycle: POST /api/sessions/start
    Lifecycle-->>Browser: new session
```

```mermaid
flowchart LR
    Card[Card and composer] -->|/asides| Hub[internal/asides on the hub]
    Hub -->|read only| History[Conversation + live output]
    Hub -->|local, or Asides RPC| Owner[internal/asides on the owner]
    Owner --> Store[(state.db asides)]
    Owner --> Helper[Tool-free helper]
    Owner -->|ocman.asides.changed, same machine only| Card
    Card -->|poll while answering, and slowly for a remote session that has one| Hub
    Send[prepareSendNow] -->|quote @btw-N, then mark shared| Hub
```

- Platform-specific packages live under `internal/platforms/claude`,
  `internal/platforms/codex`, `internal/platforms/opencode`,
  `internal/platforms/antigravity`, `internal/platforms/grok`,
  `internal/platforms/junie`, `internal/platforms/kiro` or `internal/platforms/copilot`. The platform IDs
  are `claudecode`, `codex`, `opencode`, `antigravity`, `grok`, `junie`, `kiro` and `copilot`; persisted identities, commands and wire formats
  are unchanged.
- Antigravity's package reads native history through `antigravity/history`,
  those of Grok, Junie and Kiro through the `platforms/acp` history reader, and Copilot's from its
  `events.jsonl` files. Each runs one
  owner-local supervisor: `acp/execution` launches it and routes to it, and
  `acp/backend` drives the agent through `platforms/acp`. Antigravity's connection inspector checks only `agy`,
  its version and tmux; those of Grok, Junie, Kiro and Copilot check the same for `grok`, `junie`,
  `kiro-cli`, which must be version 3 or later, and `copilot`.
- Codex's transport has no per-project routing: one supervisor serves every
  directory, and its history reads go to Codex directly, not through the socket.
- Claude's transport selects the owning backend and retains session routing,
  runtime recovery and history-ingestion orchestration. The provider owns native
  child execution and transcript indexing. Shared socket serving and durable
  event replay stay in the generic protocol packages.
- OpenCode's provider uses `apiv1` for bounded HTTP operations and error decoding.
  Shared authentication in `api` composes the v2 compatibility transport from
  `apiv2`. The v2 translator is not a standalone replacement client.
- Shared runtime operations still go through `ocruntime` and the owning Host.
  Native data access supplies ingestion and live execution; application browsing
  reads continue to use the canonical history store.

Codex uses the shared ACP execution transport inside its existing supervisor:

```mermaid
flowchart LR
    Executor[codex/provider<br/>ACP execution + policy] --> ACP["platforms/acp<br/>transport + shared v1 translation"]
    ACP --> SDK[coder/acp-go-sdk<br/>JSON-RPC framing + subagent extension]
    SDK -->|stdio| Adapter[Installed codex-acp]
    Adapter --> Writer[Codex execution app-server]
    Executor --> Reader[Native history + title metadata]
    Executor --> Converter[Single Codex converter]
    Reader --> Converter
    Converter --> Spool["providersupervisor<br/>PromptStore + sequenced spool"]
    ACP -->|verified native child identities + live status| Spool
    ACP -->|available_commands_update| Executor
    ACP -->|usage, plans, compaction| Spool
    Spool -->|usage, plans, compaction| Store[Owner conversation database]
    Store -->|session detail and info| UI[Browser]
    ACP --> Live[Supervisor live notice feed]
    Live -->|opt-in, no replay| UI
```

- `platforms/acp` launches an explicit executable, negotiates capabilities and
  supports new/load/resume, prompts and cancellation. It preserves native IDs.
- Codex, Antigravity, Grok, Junie, Kiro and GitHub Copilot publish ACP usage, plans, and compaction observations
  through the provider spool. The owner stores them separately from messages
  and per-turn accounting. Provider clients opt in to live notices so legacy
  clients continue receiving only sequenced frames. Notices are not replayed.
- `platforms/acp` also reads account quota from agents that advertise it. The
  Codex, Antigravity, Grok, Junie and Kiro supervisors serve it on `GET /account`. Codex falls back
  to its app-server when no adapter runs or the adapter cannot answer.
- Slash-command catalogs stay owner-routed through the Platform. Codex's existing
  supervisor caches ACP command announcements, scoped to loaded sessions and
  their directory; transport merges these with read-only skills without starting
  execution for browsing. Claude uses an attached supervisor verified against
  the session's recorded execution owner to include its session-init command
  names; shared runtime-directory membership alone never grants ownership.
  Without an attached owner it uses the browsing probe.
  OpenCode supplies its command and skill APIs. The composer refreshes on menu
  open and reserves Ocman built-in names, descriptions and execution over all
  platform catalogs. Terminal-only commands are not synthesized.
- Its event callback must finish recording each update before returning. A failed
  callback disconnects execution; permissions fail closed without a handler.
- When an agent exits during a prompt, the prompt waits until the updates that
  arrived before the exit are handled, its context is canceled or five seconds
  pass. Updates still unhandled after a cancellation or timeout can be lost.
- The wire dispatcher retains session/tool fields on form elicitation requests
  that the SDK's generated form union omits. Questions cannot borrow another
  session's context. Only supported, non-secret form fields reach the UI.
- Codex negotiates ACP v1 `subagent_update` notifications. The supervisor decodes
  the adapter's child-session wrapper and verifies each native thread's immediate
  parent through the read-only app-server before publishing its identity. Native
  child status enters the existing spool, runtime inventory and canonical sidebar
  observations. A root turn ending does not settle its children; losing the ACP
  connection interrupts their live observations. Child permission and question
  requests use native IDs, and native children cannot be resumed as root sessions.
- The client does not register a platform, install adapters, ingest history or
  replace owner routing and supervisor recovery. Codex retains these native
  integrations; OpenCode and Claude execution are unchanged. Tests use the
  disposable `codex/acptest` peer and native history fixture.

## 3. Session and event data flow

See [Session and event data flow](../architecture-events/) for the sequence
diagram covering session reads, SSE activity updates, remote streams, and
routine dispatch. Sidebar activity updates arrive over global SSE without
changing row order. `internal/sessionupdates` coalesces owner-qualified compact
row reads before fan-out; complete row events include durable ordering times
and avoid browser sidebar/detail refetches. Older owners and failed compact reads
retain invalidation/reconciliation. Sidebar and count reads share committed
process-local observations for sparse live state, with indexed SQL retained for
dense snapshots and durable facts. See the companion event-flow page for bounds,
generation fences and recovery behavior.

```mermaid
flowchart LR
    Tabs[Browser tabs] -->|stable relative windows + conditional GET| Snapshots[Bounded HTTP snapshots]
    Tabs -->|Sessions: empty recent list, one all-time row| Snapshots
    Lineage[Open Lineage pane] -->|compact global page| Snapshots
    Detail[Conversation detail and stream] -->|native session tree| Lineage
    Snapshots -->|one request-owned refresh per query| Sidebar[Authoritative sidebar reader]
    Sidebar -->|directory or global recency index| Local[Local compact projection]
    Sidebar --> Remotes[Owner-routed remote reads]
    Mutations[Session/project/preferences writes] -->|fence publication + invalidate| Snapshots
    Events[Global session/state events] -->|invalidate| Snapshots
    Events -->|compact rows| Tabs
    Push[Strict Web Push snapshot] -->|bypasses partial browser cache| Sidebar
```

- Browser sidebar and notification HTTP responses share immutable serialized
  snapshots per exact query. Relative `sinceHours` windows produce stable keys;
  explicit `since` values retain exact semantics. Entries expire five seconds
  after the authoritative read starts, independently of event delivery. Refreshes
  run in the initiating request, join concurrent consumers, and never return
  stale content on error. Retention is bounded to 64 entries and 32 MiB.
- On `/sessions`, an empty recent list triggers a compact all-time read limited
  to one row. This distinguishes first use from an empty time window without
  loading the full history. Failed reads offer Retry instead of onboarding.
- ETags combine a server-local epoch and content digest. Conditional reads skip
  unchanged response bodies. Mutations and state broadcasts invalidate snapshots;
  a mutation during a read prevents that response acquiring a reusable version.
  Missing backend invalidations still recover through expiration. Browser partial
  owner results are never reused by strict Web Push delivery.
- Large compact session-list responses can use gzip. Both representations
  use a weak validator for the same JSON snapshot, so encoding doesn't change
  page contents, invalidation, or lifetime.
- Complete compact events update eligible existing cached list rows without another
  SQL read. Unknown rows and native child membership reconcile authoritatively;
  bounded lists also reconcile removals and backwards moves;
  accounting queries retain authoritative reads. Request-scoped fences prevent
  older HTTP responses overwriting newer event rows. List/notification polling
  retain their five-/ten-second freshness budgets: the server reports snapshot
  age, which is subtracted from the next polling delay rather than adding another
  full interval. Retries have a 250 ms floor. Existing reconnect/resume
  reconciliation remains unchanged.
- PR-watch archive overlays read only watched archive identities and the
  resurfacing mode, not the full historical seen/pinned preference maps.
- Bounded local directory pages seek `(directory, updated_at DESC, id)` rather
  than walking unrelated global history. Global pages keep global recency;
  unbounded inventories retain their existing query plan. Owner/publication,
  visibility and origin filters still run before pagination. The directory index
  is added by an append-only history migration without rewriting stored content.
- The Lineage pane combines the active conversation's native tree with the most
  recent 500 compact catalog rows, fetched only when the pane is open. It uses
  a recorded creator when a session has no native parent, matches relationships
  by connection and session ID, and keeps native links visible if the catalog
  lookup fails. Older catalog-only relatives may not appear. The catalog is a
  shared session list, so status and read changes reach the pane live. Finished
  native subagents never show as unread. Each visible row
  reads its saved PR links with `pull-requests?background=true`, which skips
  forge lookups. The row uses shared PR status when available and names the
  project only when it differs from the active conversation's project.

Session list/detail responses carry `factoryAttemptId` from a single state.db
attempt lookup. The sidebar filters these tagged rows and their descendants
as historical Factory sessions. On mobile, closed drawers disable sidebar list/git reads
and unmount the closed mobile details drawer. Document visibility pauses reads
without unmounting open panes, preserving fullscreen diffs,
pagination, expanded previews and unsent guidance. Resuming refreshes the visible
content, including the artifact pages already opened by the user.
Activity's Resources view polls backend uptime through `/api/system/stats` every
five seconds while visible, independently of process sampling. The session sidebar
does not poll or display runtime stats.
Sidebar branch/worktree metadata batches checkouts per owner rather than the
active conversation's machine, retaining known same-owner labels during refreshes.
Conversation archive and keyboard navigation load their candidates on demand
when the mobile sidebar is closed, without restarting sidebar polling. Archive
changes broadcast to every client and close the affected open conversation;
browser reloads preserve the archive instead of treating it as a reopen. Artifact
pagination and resume refreshes share a serialized read chain.
Settled agent bash commands also produce `ocman.git.command` refresh hints for
the owning project's PR/Issue pane.

## 4. Frontend composition

An existing conversation does not load the draft-only composer module. The
session route loads it on demand when opening a draft, with the shared loading
and error boundary while the module arrives.

Each production frontend build embeds the same build hash in its JavaScript and
`/build-hash.json`. The authenticated shell checks this static file with browser
caching disabled every three visible minutes and on visibility/online recovery.
A different valid hash opens a persistent update notice with Refresh now and a
60-second wall-clock countdown to reload. Missing files, malformed responses and
network errors do not trigger reloads. Development HMR does not run the checker.

```mermaid
flowchart LR
    Chunk[Failed lazy import] --> Recovery[preloadRecovery]
    Recovery --> Probe[build-hash.json]
    Probe --> Budget[sessionStorage retry budget]
    Budget --> Safety[automaticReload]
    Notice[BuildUpdateNotice countdown] --> Budget
    Drafts[Draft stores and automaticReloadGuards] --> Safety
    Safety -->|safe| Reload[Page reload]
```

- `preloadRecovery` probes the deployed hash after `vite:preloadError`. Only a
  different valid build can trigger recovery. Its tab-local history keeps eight
  attempts, refuses repeated source or target builds, and permits at most two
  reloads per minute. Unavailable or malformed session storage fails closed.
  The update countdown shares this budget so it cannot bypass loop protection.
  The obsolete lifetime-wide `ocman:preload-reloaded` marker is ignored.
- `automaticReload` blocks both chunk recovery and the update countdown while
  composer text, prepared drafts, pending attachments, full failed-send payloads
  or an unsaved-editor unload guard need the current page. The countdown then
  pauses with a save/send reminder. Explicit Refresh now remains user-controlled.
  Recovery checks safety again after its asynchronous probe and leaves import
  errors visible to the existing ErrorBoundary when it cannot safely reload.
  Mounted composers register live readers through `automaticReloadGuards`:
  textarea values are checked before the autosave debounce, and existing-session
  attachment snapshots update synchronously before reads/uploads or React
  commits. Removal/send releases the attachment blocker; unmount unregisters
  that local owner. Controlled prepared drafts keep their existing store-owned
  lifetime, including protection after the composer unmounts.

```mermaid
flowchart TD
    Shell[App routes, MainNav, routeTitle, Settings] -->|routes, navigation, settings sections by category| Features[features/<br/>static registry]
    Features --> Pages
    Shell --> Pages
    Pages[pages/<br/>routes] --> Comp[components/<br/>shared controls + feature UI]
    Pages --> Stores[Client state<br/>TanStack Query + Zustand]
    Pages -->|pending prompt, before HTTP acknowledgment| Comp
    Stores --> Persistence[Browser persistence<br/>IndexedDB drafts, text + receipts]
    Comp -->|shared forge item status + repository/SHA checks persistence| Stores
    Comp -->|plugin Settings + palette actions: explicit ownerId| API
    Comp -->|delayed markdown hover: provider or Open Graph card, proxied image| API
    Comp -->|first execution: resolve workspace, then dispatch on same owner| API
    Stores -->|visible pane reads and session rows| API[lib/ API client]
    Stores --> SSE[SSE subscription]
    Stores -->|recent Home badge: intersect notify with current eligible sidebar rows| Shell
    Pages --> Scopes[Ref-counted activity scopes]
    Comp --> Scopes
    Scopes --> Reporter[Client activity lease reporter]
    Reporter --> API
    API -->|/api| Hub[ocman backend]
    Hub -->|state.db beta flag: UI sync + MCP tool filtering| Stores
    SSE -->|events| Hub
    Hub -->|ocman.settings.changed: advance settings query generation| Stores
    Hub -->|foreground status + independent background shell/agent details| Stores
    Hub -->|GET /api/keybindings: shared cached binding catalog| Stores
    Comp -->|owner-routed task stop + task/service override| API
    Comp --> Caps[useCapabilities<br/>capability gating]
    Comp --> Speech[Browser speech synthesis<br/>local or online voice]
    Comp -->|diff highlighting: ES module worker pool| DiffWorkers[Web Workers<br/>@pierre/diffs + Shiki]
    Comp <-->|image preview query, Back/Forward| Shell
```

The API client and the live streams share one liveness check, which separates a
backend outage from the failure of a single endpoint:

```mermaid
flowchart LR
    Client[lib/ API client] -->|cannot connect or 5xx| Monitor[Liveness monitor<br/>backendStatus]
    Events[Global SSE stream] -->|dropped or silent| Monitor
    Monitor -->|probe /api/auth/me| Hub[ocman backend]
    Monitor -->|outage: hold GET and HEAD| Client
    Monitor -->|two failed probes| Notice[Offline notice]
    Client -->|any answer ends the outage| Monitor
    Events -->|stream opened ends the outage| Monitor
    Monitor -->|outage ended: reconnect now| Streams[Global and conversation SSE]
```

- **Backend outages.** A failed request or stream triggers a probe. While probes
  fail, `fetchResponse` holds reads and repeats them afterwards, and
  `withDeadline` gives those held reads their full time again. Writes fail at once and are
  never repeated. The end of an outage wakes the streams through `pageResume`,
  except a global stream that just opened. Reasons are in
  [ADR 0105](https://github.com/ocman/ocman/blob/main/docs/adr/0105-wait-quietly-while-the-backend-is-unreachable.md).
- **Diff syntax highlighting workers.** `DiffView` and `RawDiffView` wrap
  `@pierre/diffs` in `DiffWorkerPoolProvider`, which initializes a shared
  two-worker ES module pool (`worker: { format: 'es' }` in `vite.config.ts`) so
  Shiki diff highlighting runs off the main thread while staying lazy-loaded
  with the first diff chunk. In environments without `Worker` support, rendering
  falls back cleanly to main-thread highlighting.
- **Shared query cache.** PR checks and review status use the application
  QueryClient for request deduplication, polling and last-reader cancellation.
  Inactive rows unsubscribe; poll deadlines survive viewport and tab changes.
  Settled checks retain the bounded repository/SHA localStorage cache. Project
  settings use owner/project/generation query keys, so invalidation cannot let
  an older in-flight read restore stale settings.
- **Forge item status.** A successful conversation popover refresh publishes
  the status by owner, forge host, repository, item kind and number. Upstream
  rows and linked PR views use that observation with their existing list or
  link data. Linked PR metadata reads also publish PR status. A popover refresh
  updates rendered rows immediately, with list membership and pagination still
  supplied by the upstream list reads.
- **Keyboard bindings.** `internal/keybindings` serves the hub-owned catalog at
  authenticated `GET /api/keybindings`. `defaults.json` is embedded in the binary;
  reading an external user config file is not implemented yet. The browser loads
  the catalog through one shared QueryClient entry, cached for the page lifetime.
  React components register action IDs, handlers, scopes and availability, not
  key combinations. Dispatch, shortcut help and hints use the loaded bindings.
  The response maps stable action IDs to arrays of physical-key bindings such as
  `{"code":"KeyJ","alt":true}`. Only `code`, `alt` and `shift` are supported.
  Missing IDs and empty binding arrays disable actions; unknown IDs cannot add
  handlers. Plugin header notices add their own binding to the same browser
  registry, below every ocman scope. Until loading succeeds, shortcuts stay inactive. Failed requests use
  the shared retry and focus/reconnect recovery policy, with no frontend defaults.
- **Conversation derivations.** Immutable part snapshots share a WeakMap parser
  in `lib/parsePart.ts`. Conversion caches belong to one platform/session and
  depend only on referenced task snapshots and that message's failure fields.
  Turn accounting retains unchanged aggregates and attaches them to converted
  message metadata. Existing assistant-ui message selectors publish accounting,
  lifecycle and content together, without a separate full-map context or store.
  Returning to a saved reading position waits for the fetched window to render
  before deciding that a saved row was hidden or filtered out.
  The browser's optional collapsed activity view keeps user-facing Markdown
  inline and groups tool calls and reasoning between replies and questions.
  Question wait time is excluded when answer timing is available. A pending
  send can start the timer before the first reply; the
  acknowledged prompt keeps the same disclosure identity. Questions, interactive
  results and turn errors stay outside the work disclosure. A background shell
  result after a completed reply starts a separate follow-up turn. The shell
  result belongs to that turn's disclosure when it has a reply.
  Transcript text does not invalidate sidebar project/draft
  derivations or row actions; list, prompt, owner and live-status inputs still do.

```mermaid
flowchart LR
    Stream[Immutable conversation snapshots] --> Parse[Shared parsed parts]
    Parse --> Convert[Per-message conversion]
    Parse --> Stats[Per-turn accounting cache]
    Stats --> Convert
    Convert --> Select[Existing per-message runtime selectors]
    Select --> Thread[Conversation UI]
    Thread --> Activity[Optional work disclosure and timer]
    Stream --> Answers[Indexed completed answers]
    Answers --> Text[Markdown tree to speech text]
    Text --> Speech[Browser speech synthesis]
```

- **Session attention.** The sidebar query includes unarchived and resurfaced
  sessions outside the history window but never injects notification-only rows.
  Desktop and phone Home badges intersect the notify snapshot with
  the current owner-qualified sidebar rows and shared visibility filters. Missing,
  hidden, viewed or now-running rows cannot leave an orphaned completion count.
  Finite background tasks defer completion counts; declared services do not.
- **Feature registry.** `src/features/index.tsx` is a static list in which
  routines and artifacts contribute their routes, with layout tier and
  header titles, plus their main-nav link. Plugins, auto-approve, sharing and
  webhooks contribute Settings sections alongside the core sections. Each declares
  its category and stays mounted either always or only while its category is active.
  Settings has seven categories with visible section headings; legacy tab links map
  to their new category, and search opens the category before revealing the row.
  `App`'s routes, `MainNav`, `routeTitle` and `SettingsTab` iterate the registry at
  fixed slots between their core entries. Heavy pages use `lazyComponent` to defer imports. Plugins contribute their
  own navigation, pages, panes and palette actions. The command palette and the
  session right-panel tabs still keep their own lists.
- **Background task notice.** OpenCode v2's session-owned running shells and active
  native child agents, plus managed Claude Code's tracked background tasks,
  publish absolute counts through
  `ocman.session.background`, including live task IDs and descriptions. The
  composer shows the count only above zero. Click opens the
  shared popover with individual Stop buttons gated by `backgroundTaskStop`.
  OpenCode restores counts in `server.connected.backgroundTasks`; Claude includes
  the count in its leased session snapshot. REST refreshes preserve live counts,
  and foreground idle preserves them. OpenCode also restores descriptions through
  `server.connected.backgroundTaskDetails`. Counts are not inferred from transcript tools.
  Task stops go through sessionlifecycle and sessionsvc as task-scoped Abort
  requests, preserving the compound platform owner over gRPC. Every adapter
  boundary rejects task stops without the capability, including older backends.
  OpenCode verifies shell ownership before deleting that shell; Claude verifies
  the live task ledger before sending the SDK `stop_task` control request.
  Neither falls back to aborting the whole session, and completion events remain
  authoritative for removing rows.
  OpenCode's disposable live activity tracker follows native parent links from
  active sessions, restores them before stream headers on reconnect, and reports
  session status from foreground execution only. Shells and child agents do not
  hold an idle session Working. Finite background tasks do prevent completion-based
  archive resurfacing; explicitly declared persistent services do not. Managed Claude
  likewise settles foreground results independently of its background-task ledger.
  It never uses ocman's independent worktree links. Child completion updates
  ancestor counts without changing ancestor status; a running parent
  stays Working while it processes the result. Agent rows carry `kind: "agent"`
  and do not offer the shell-only Stop action.
  Unknown lifecycle declarations default to `task`, without command-name or
  duration heuristics. OpenCode shell `metadata.lifecycle: "service"` declares a
  persistent service. The popover's Task/Service control, gated by
  `backgroundTaskLifecycle`, saves an owner-local per-session/task override through
  sessionlifecycle, sessionsvc and the owning Platform, including over gRPC.
  Only headless event consumers update archive activity; browser replay cannot
  resurrect completed tasks. Each owner/source adapter shares one derived task
  snapshot across conversation reads and sidebar ticks. Background events and
  committed lifecycle override changes invalidate it. The sidebar still samples
  foreground state and availability every 500 ms, and renews unchanged leases
  without rebuilding or rewriting observation rows. The worker checkpoints task/service counts
  before broadcasting their changes, including the final task finishing without
  a foreground status change. Lists, conversation reads, remote overlays and
  notification polling share `db.ShouldResurfaceSession`; pending permissions
  and questions bypass background completion gating. Activity-based resurfacing
  is unchanged.
- **Shared controls.** `Control` provides buttons, button groups, text inputs,
  textareas, search inputs, and selects with native form semantics and shared
  focus, disabled, and invalid styles. `IconButton`, `RefreshButton`, and
  `CopyButton` add action feedback; copying is confirmed only after success.
  `Pagination` shares previous/next controls while callers own indexing, page
  boundaries, totals, and requests.
- **Image previews.** Markdown images and conversation attachments register with
  the app's `ImagePreviewProvider`. The `image` query parameter selects a mounted
  image using message/source fingerprints and a within-message duplicate number, never
  an arbitrary image URL. Links reopen when the matching image mounts. Previous
  and next buttons and arrow keys follow page order, retain owner parameters and
  URL fragments, and replace the preview history entry. The shared zoomable modal
  retains wheel/pinch zoom and Escape-to-close. Linking a preview does not grant
  access to the conversation or its files.
- **Existing-conversation sends.** `usePendingSend` records the prompt immediately.
  `OcmanRuntimeProvider` appends its text and images to the display messages only,
  leaving the server transcript untouched. The pending prompt stays visible until
  the server user message has parts; failed sends retain the retry controls.
  Backend send preparation shares its project-model session read with first-input
  detection, avoiding a second transcript-page request after restart.
- **New-conversation settings.** Settings → Sessions → Default agent starts at
  `build` and uses the shared searchable agent picker. Options come from agent-only
  reads of running local instances, scoped to their discovered directories and
  the ten most recently used local projects that still exist. Worktrees count as
  their project. This includes project-defined agents on v2's single machine
  server without launching an instance. The limit matters because each read can
  make that server load the directory and its MCP servers for an hour. Hidden helpers and
  subagent-only agents are excluded. With no reachable instance, `build`, `plan`,
  and the saved preference remain selectable; remote-only catalogs are not read.
  Catalog discovery uses up to eight concurrent waiters within a five-second overall
  deadline, with a four-second per-target wait, and stops scheduling directories on
  cancellation. A stalled target
  does not block healthy catalogs or fallback choices. Shared port scans have an
  independent ten-second deadline;
  canceling a caller only cancels its wait, preserving other clients' live status.
  Shared agent fetches acquire one of eight global slots inside the singleflight
  leader and hold it through the HTTP response. Their two-second fetch deadline
  is independent of callers; slot admission waits at most ten seconds. Leaving
  Settings cannot cancel a composer's joined catalog read. Direct catalog callers
  also cancel only their own singleflight wait, without waiting for admission or
  the shared fetch to finish.
  A failed scan preserves the last successful snapshot for liveness readers and
  the auto-approval watcher for at most one minute without renewing the cache TTL.
  Sustained failure then expires old membership so stopped sessions lose stale
  busy status. A successful empty scan still removes disappeared instances.
  An explicit composer selection wins.
  `projectSettingsCache` shares the project settings fetch across conversations
  and sibling worktrees, keyed by owner and project root. Successful global or
  project setting saves broadcast `ocman.settings.changed`, which clears every
  cached project setting and refreshes mounted composers. Reconnecting SSE also
  clears the cache to recover missed saves; in-flight reads cannot restore stale
  settings after invalidation. The preference is stored in the hub's `state.db`.
  The header's project button opens `ProjectQuickSettings`, which reads the
  directory catalog without launching an instance and saves model, agent, and
  worktree defaults through `/api/project/settings`. These defaults use a
  separate owner-and-project-root setting key, preserving the ordered model
  fallback list. New conversations apply them after preparation; explicit
  composer selections win, including selections made while preparation waits.
- **Selection and overlays.** `SegmentedControl` uses native radios for filters.
  `Popover` shares the usage popover's compact, square-cornered shell with
  project quick settings. It portals to the document body, focuses the panel,
  handles outside-click and Escape dismissal, and restores trigger focus on
  Escape. Each caller positions the shell beside its trigger.
  `Tabs` and `DropdownMenu` wrap Radix UI for keyboard navigation, focus, and
  accessible associations, styled with the app's CSS. Tabs activate on click,
  Enter, or Space and unmount inactive content by default. Menu actions that open
  dialogs wait for the menu to restore focus so the dialog records a stable
  opener. `ModalHeader` and `ModalFooter` compose the existing `Modal`,
  `IconButton`, and `ButtonGroup`; `Modal` retains dismissal and focus handling.
- **Loading and errors.** `LoadingState` pairs a decorative `Spinner` with one
  status announcement and respects reduced-motion preferences. Structured
  skeletons remain separate. `InlineAlert` announces errors and can show a
  busy-aware retry button; `EmptyState` renders empty messages. Callers own
  loading, stale-data, error, and empty-state decisions.
- **Capability gating.** The UI never branches on platform identity. Features
  toggle via `/api/capabilities`, enforced by a lint script.
- **PR checks.** `lib/usePRChecks` polls only visible rows/cards until every
  check settles, or three empty reads spaced 30s apart confirm no CI. Errors
  back off from 5s to 60s across viewport changes. Sidebar polls respect forge
  rate-limit deadlines; cards rely on resolver-side upstream backoff. Hidden
  documents pause polling. Both views use `lib/prChecksCache`'s
  bounded localStorage cache, keyed by host/repository/SHA. Sidebar refresh also restarts checks
  on mounted conversation cards. Preview checks use the existing preview
  resolver endpoint so the conversation owner and preview credentials remain
  authoritative, including PR links outside the active project's repository.
- **New session target.** A new conversation gets an Ocman draft ID at
  `/session/{id}?dir=…`. Autosave can create a draft record, but it never
  creates a native session or worktree. `NewConversation`
  calls `POST /api/sessions/prepare`, which reads the directory's agent, command and model
  catalogs (`Platform.DirectoryCatalog`, routed over gRPC for remotes). The
  composer's `useDraftCatalog` requests `selectedOnly` to open the submission
  gate, then loads the full model inventory from the cache independently, and
  reads that list again when a change is announced. Optional failures
  cannot block submission, and late inventory only enriches the picker, never
  replaces the prepared defaults. Changing owner or directory cancels both reads.
  Until the first answer, a directory not prepared before shows the backend's cached model list, which never
  decides defaults or opens the gate.
  `POST /api/session-drafts` creates a child draft for Option/Alt+Shift+C. The
  parent is stored apart from editable metadata, so autosaves and machine switches
  keep it, and it becomes a `creator` link before the first prompt is delivered.
  `POST /api/session-drafts/{id}/start` stores the first prompt and its chosen
  target together. It creates the draft record if autosave never succeeded and
  does not wait for an autosave or draft revision check. Initial file uploads
  also use the chosen target rather than requiring saved draft metadata.
  Native OpenCode creation receives permissions and initial agent/model/variant
  together through the owner-routed `CreationIdentity`. Its acknowledged
  configuration receipt avoids the permission PATCH/readback; the initial send
  still checks live selections before prompting, skipping unchanged switches.
  The preparation flow is:

  ```mermaid
  flowchart LR
      Child["Option/Alt+Shift+C: POST child draft with parent"] --> Composer
      Composer --> Selected[Selected catalog + project settings]
      Selected --> Ready[Submission ready]
       Ready --> Admit[Persist first prompt and target]
       Admit --> Create[Owner-local configured creation]
       Create --> Prompt[Live selection check + first prompt]
       Create -->|Child draft| Link[Save creator link] --> Prompt
       Create -->|Proven pre-allocation failure| Saved[Saved message + explicit retry]
       Saved -->|retry-setup, same ID and payload| Create
       Create -->|Archive during setup| Archive[Stable session archive marker]
       Prompt -->|Completion or pending prompt| Resurface[Normal archive resurfacing]
       Archive --> Resurface
      Composer --> Preview[Cached model list preview]
      Preview --> Picker[Model picker]
      Selected --> Inventory[Optional cached full model inventory]
      Inventory --> Picker
      Change[ocman.session.models] -->|Read again| Inventory
  ```

  Durable setup failures keep the submitted message and attachments visible,
  with long error details collapsed and a copy action for the message text.
  `POST /api/session-drafts/{id}/retry-setup` atomically claims an explicit retry
  only after a persisted clone, worktree or runtime failure proves native
  allocation was not reached. It preserves the ID, complete request and held
  queue; duplicate retries cannot start a second worker. Aggregate remote
  worktree errors and uncertain allocation are not replayed. A confirmed session
  instead uses `retry-delivery`, so first-message retry never allocates again.

  `useWorktreeEligibility` reads the git-info branch, the owner's worktree
  list, and its verified default base ref to decide whether "New worktree"
  is offered. A repository without a usable base commit uses the current
  checkout, and automatic creation rejects it before launching OpenCode.
  Named bases use fully qualified refs to avoid branch/tag name collisions.
  Git probe failures propagate to the eligibility retry controls.
   `useSessionCreation` prefetches the owner's main checkout while an existing
   session or draft/setup route is open, reusing that promise for Option/Alt+C
   and Option/Alt+T without requiring a native session or running platform, rather
  than starting a worktree-list request on each press. Directory or owner changes
  and unmounts cancel the lookup and suppress stale navigation; an early press
  shares the in-flight lookup so external worktree layouts still resolve correctly.
  A detached default uses verified local `main` or `master` for delivery,
  otherwise preparation requires an explicit named target. Legacy recovery
  uses the same preparation path.
  The machine selector
  re-points the route; the target selector changes client state. Neither
  creates a session. All browser-local draft state lives in one IndexedDB
  database, `ocman.drafts.v1` (`lib/draftDb`), with three stores: composer
  text per session or draft id (`lib/composerDraft`), prepared-conversation
  metadata (owner, directory, target, selections; `lib/newConversationDrafts`),
  and start/first-delivery receipts (`lib/draftStartClaims`). Every lifecycle
  step is one readwrite transaction over the stores it touches. IndexedDB runs
  overlapping readwrite transactions one at a time in creation order, so each
  check and its write are atomic across tabs, and an aborted transaction leaves
  nothing half-applied. Each tab keeps a synchronous in-memory snapshot (a Map for
  text, Zustand for drafts and receipts), hydrated in one transaction before the
  app renders. Startup shows the app after two seconds without it, because WebKit can
  hold the transaction after an app switch. Until hydration settles
  (`lib/draftHydration`), `DraftHydrationGate` keeps composers and draft editors
  closed, and server draft import and legacy text migration wait. After a commit, BroadcastChannel tells other tabs which keys
  changed and they re-read them; a per-key local edit counter stops a database
  read from overwriting a newer local edit. Hydration imports the pre-IndexedDB
  `ocman.composerDrafts.v1` localStorage map once without overwriting stored text.
  Failed autosaves retain the unsaved live text across refreshes and report the
  failure in the composer; another edit retries persistence. Synchronizing an
  untouched composer updates presentation without dispatching input or saving.
  Without IndexedDB, drafts live in memory only and starts fail closed.
  Text records carry a revision that only grows. An autosave writes only if the
  stored revision is not newer, so a stale autosave cannot land after a discard
  in another tab. Clearing sent text clears only the exact text and revision this
  tab saw. Discard increments the revision, and emptying the composer applies it
  at the input gesture. A composer that is still empty shows text restored later,
  such as a failed start recovered by another tab; a user edit always wins.
  `SidebarConversationDrafts` lists these prepared
  conversations in the sidebar, including empty drafts, and lets the user
  reopen or discard one. Opening another new conversation allocates another
  draft id; switching machines retains the current id.
  The first submission claims the draft in one transaction: a pending or
  completed receipt refuses a second claim in any tab, and a committed metadata
  tombstone refuses a start on a discarded identity. The pending receipt holds
  the prompt so reopened composers show it; terminal receipts drop it. A failure
  this tab knows but could not store is repaired inside the next claim.
  Completion is one transaction. It records the created session and retires the
  draft when its owner, route, revision, text and selections still match what the
  initiating composer submitted. Otherwise it moves the newer edits (text, owner,
  target or selections) to a fresh identity. The submitted selections are captured
  from that composer, so peer changes made before submission are kept. The retired
  identity becomes a tombstone, so a late metadata write cannot resurrect it.
  If that transaction fails (for example at quota), a receipt-only write records
  the session with a relocation error. The draft stays untouched and a retry
  re-runs the same idempotent transaction. If even that write fails, the outcome
  stays visible in this tab and reconciliation repairs it.
  A failure is recorded in one transaction that restores the prompt only when no
  newer edit or discard happened. A created session is never downgraded to a failure.
  Sidebar discard waits for its transaction to commit before navigating or
  releasing live attachments; failure keeps the draft and exposes a retry.
  Identity-less bookmarked URLs get a fresh canonical draft id before mounting,
  with a transactional move of the legacy `new` text.
  Pending images and browser Files live in a shared draft-keyed Zustand snapshot,
  restored after navigation and a failed start. Mounted composers read it directly,
  including outstanding processing counts, so a remount cannot unlock submission
  before accepted files are ready. Attachment cancellation has its own identity,
  separate from text revisions. A completion or peer retirement transfers the
  snapshot and its pending batch owner to the replacement before clearing the
  retired identity. Catalog defaults are derived for display and submission, not saved as user edits.
  `PreparedDraftLifecycle` follows completed starts to their session or
  replacement and replaces an externally discarded identity. Its navigation
  guard remounts per draft identity. Lifecycle redirects replace history
  entries, so browser Back reaches the page before the retired draft.
  The first submission calls
  `POST /api/sessions/start`, which creates the session at the chosen target
  (an automatically named `session-<suffix>` worktree, or the current
  checkout), delivers a plain prompt server-side in the same request, and
  returns the real id; the client then navigates once. Until then the prompt
  renders as the conversation's first message with the server-reported start
  steps beneath it (`ocman.session.start.progress`, see the event flow); a
  failure removes only that request's prompt. Custom slash commands
  and shell submissions create the session the same way and run on it from
  the client; ocman built-ins need an existing conversation. A failed first
  send retains text, images, selections and error in the existing failed-send
  recovery path. Complete failed payloads stay in shared memory and notify
  mounted session views; only the best-effort localStorage copy is size-capped.
  Start locks are scoped to the draft generation so an older request cannot
  discard or unlock a newer draft's submission. Non-image files are retained
  until creation, uploaded to
  the real session, then sent; file/command/shell execution lives in
  child-keyed retry state, independently of the child's draft. First-delivery
  lifecycle is owned by `firstSubmission`: an atomic reservation in the shared
  draft database's receipt store must
  succeed before upload/command execution or completion publication. Child composers
  remain locked until they read that record. BroadcastChannel carries notification
  hints, never authority; a missed notification cannot unlock peers.
  Known live terminal outcomes override stale pending records and reconciliation
  repairs their persistence. Retry execution remains in the originating tab, which
  repairs its known failure before claiming another attempt and retains the
  execution by attempt identity when a reservation is refused. Every write adopts
  the authoritative transaction result, fenced against newer live attempts.
  Equivalent durable terminal values are adopted without another write or
  notification, so IndexedDB's cloned objects cannot cause cross-tab ping-pong.
  Receipt-read failures preserve the current payload/execution and cannot expose
  release controls for an active delivery. Rejections are fenced against newer
  lifecycle and view state.
  The originating tab
  owns the browser Files or command closure. An owner-presence probe detects a
  closed/reloaded tab. The unknown outcome remains blocked until the user explicitly
  releases the first-delivery lock; neither reload nor recovery resends the payload.
  Uncertain
  creation is never automatically replayed, and a late completion cannot
  override a newer route or clear its draft. Prepare/start preserve the
  localhost host-control guard. Afterwards the host has the
  `title` agent (its configured `small_model`, otherwise the agent's selected
  model, in a temporary tool-denied session) name the delimited task under
  branch-naming instructions and
  renames the branch to that slug in place; the session title is left to
  OpenCode's own first-message titling.
  Naming failures keep `session-<suffix>`. Non-repository directories and
  directories already inside a linked worktree use the current checkout.
  Existing linked worktrees are also selectable. New conversations started
  from a worktree session open on the owner's main checkout, so every target
  stays available.
  Composer layout, dialogs, and props live in separate modules.
- **Read aloud.** Turn-end controls select original final-answer text parts and
  use browser speech synthesis. Opt-in autoplay waits for the idle reconciliation
  in the focused session tab. Voice preferences stay in browser storage; audio
  does not pass through the ocman backend.
- **Plugin Settings.** Settings uses shared setting rows and each host's
  `pluginManagement` capability. The hub probes remote plugin support with a
  bounded `available` RPC. Catalog, lifecycle, configuration, and stderr calls
  carry the selected `ownerId`; switching owners clears the previous view.
  Enabling requires checksum and grant review. Secret inputs are write-only,
  and failed configuration activation reloads persisted configuration and health.
- **Client state.** Shared Zustand stores hold broad session state. The
  session detail mirrors fresh REST/SSE status into the owner-qualified sidebar
  row, so navigation keeps the same status. Cached metadata stays unconfirmed after
  a failed refresh until a successful read or status-bearing live event arrives.
  List reconciliation fences against owner-qualified status-update revisions,
  including transitions returning to the starting status; subsequent fresh reads remain authoritative.
  The Routines page polls definitions (each with its latest run) and webhook
  inboxes over REST, pages history only for the open drawer, and keeps its form
  and selected edits locally.
- **Plugin actions.** The command palette merges `action.v1` contributions for
  global, project, and session contexts. It sends opaque IDs and core route names
  through the authenticated backend, resolving older contexts independently of
  the recent-session search cache. Host dialogs render confirmation text and
  typed results, including owner-routed artifact downloads. Confirmation reuses
  the operation ID; failures and timeouts never trigger automatic invocation retries.
  Plugins supply no browser JavaScript or HTML.
- **Activity leases.** Mounted data subscriptions ref-count their scopes. One
  authenticated reporter renews the visible tab's lease, allowing the backend
  to skip view-serving session, project and metrics refreshes
  when every tab is hidden or gone. Scheduled routines and auto-approve do not
  consult these leases.
- **Plugin panes.** The right panel lists the active owner's enabled `pane.v1`
  declarations through `/api/plugins/panes`. Catalog reads never invoke the
  plugin. Each listed pane carries the plugin's own icon descriptor, which the
  tab strip and pane header render so plugin panes identify their owner the
  same way navigation does. An open pane mounts its data query, calling
  `/api/plugins/panes/read`
  through the owner-routed `PluginOperation` RPC and the owner's grant checks.
  Closing it unmounts the query and cancels an outstanding read. Core renders
  bounded tree nodes as plain text. The optional Beads plugin owns all `bd`
  execution and parsing; no Beads operation remains on `hostsvc.Host`.
## 5. Plugin action and remote projection flow

```mermaid
sequenceDiagram
    participant B as Browser palette / Settings / sidebar
    participant H as Hub HTTP handlers
    participant O as Installation owner
    participant A as sdk/protocol action broker
    participant D as Owner state.db
    participant P as External plugin process

    B->>H: Catalog / management with ownerId
    H->>O: Local call or authenticated PluginOperation RPC
    O-->>B: Via hub: owner-qualified catalog, safe health, secret presence
    B->>H: List actions for placement and context owner
    H->>O: Owner-scoped actions; merge hub-scoped actions
    H-->>B: Typed action declarations
    B->>H: Invoke with installation ownerId and stable operationId
    H->>O: Route to installation owner
    O->>A: Validate enablement, scope, grants, confirmation
    opt Confirmation required
        A-->>B: Via owner and hub: confirmation text and bound token
        B->>H: Same invocation and operationId plus confirmed token
        H->>O: Route confirmed invocation
        O->>A: Revalidate and admit
    end
    A->>D: Commit operation receipt before dispatch
    A->>P: NDJSON action.v1 invoke with minimized context
    P-->>A: One typed terminal result
    A-->>B: Via owner and hub: authorized results / artifact handles
    B->>H: Download artifact with installation ownerId
    H->>O: Recheck grants and read owner-local artifact
    O-->>B: Via hub: attachment bytes
    B->>H: List enabled pane declarations with ownerId
    H->>O: Read approved pane metadata, no plugin invocation
    O-->>B: Via hub: owner-qualified pane declarations
    opt Sidebar pane open
        B->>H: Read pane with ownerId and directory
        H->>O: Route read, verify enablement and pane.project grant
        O->>P: NDJSON pane.v1 read
        P-->>O: Typed tree, no markup
        O-->>B: Via hub: validated and reauthorized tree
    end
```

- The installation owner supervises the process and owns its configuration,
  secret files, operation receipts, and in-memory results. The hub projects
  remote operations through a closed RPC, never raw plugin stdio.
- The browser can target a hub installation while carrying a remote project's
  context. These are separate owner identities; disconnected explicit project
  owners fail closed. Global placements resolve to the hub.
- Confirmation and result rendering belong to ocman. Calls are not replayed after
  crashes, and durable receipts prevent uncertain side effects from being repeated
  after host restart. Downloads recheck the installation's current grants.
- Shipped capabilities are `action.v1`, `pane.v1`, `conversation.v1`, and
  `session.v1`. Platform-provider, iframe UI,
  relay inbox capability, registry/updates, signatures, sandboxing, and
  plugin-provided platforms remain future work. Existing core Inbox and webhook services do not imply
  a plugin capability for either.

See [Plugins](../features/plugins.md) for the operator and authoring guide.

## 6. Plugin session requests and completion delivery

### Plugin workspace navigation and configuration

```mermaid
flowchart LR
    Registry[Feature registry] --> Navigation[Desktop navigation and phone More]
    Navigation --> Catalog[Owner-qualified page declarations]
    Navigation --> Page[Host-rendered root-page tabs<br/>one entry per plugin and owner]
    Page --> API[Authenticated read/save API<br/>project, item and cursor identities]
    Page --> Models[Owner/platform model catalogs<br/>no project or runtime launch]
    API --> Owner[Executing owner authorization<br/>project lookup only for explicit IDs]
    Owner --> Process[Plugin read/validate/save<br/>host static rules before save]
    Process --> Files[Plugin-private target configuration]
    Page --> Actions[Existing action confirmation and results]
```

- `page.v1` contributes inert field schemas and trees. The frontend registry owns
  one generic route and a navigation entry per plugin/owner. Declared root pages
  become host-generated tabs, with the plugin display name in navigation and
  page labels on tabs. The registry contains no pentest-specific
  storage or executable plugin content.
- Page 1.1 adds bounded collections and detail properties rendered with shared
  tables and controls. Item links preserve owner/project identity. The owner reads
  the current schema, checks the revision and static rules, then runs an optional
  validation hook before saving. Errors retain browser drafts; failed validation
  never dispatches a save. See the [contribution guide](../features/plugin-contributions.md).
- Page 1.2 adds plugin-local homepages with the `page.plugin` grant. These read
  one plugin-owned registry without project enumeration. Collection links can
  enter an owner-validated project editor; project actions retain their existing
  authorization and model-session context. Project-scoped pages remain unchanged.
- Page 1.3 model fields reuse the native searchable picker. Model catalog reads
  use owner-routed PluginOperation calls and each platform's directory-free
  catalog, preserving platform-qualified selections and failing closed offline.
- Page 1.4 adds bounded summary cells with secondary text and additional-item
  counts, plus enumerated severity badges. The host owns presentation and links
  first-column summaries to existing item routes, or an opt-in right drawer.
  Drawers fetch owner/project-qualified item details only while open, cancel
  pending reads on close, and preserve the underlying list and pagination.
  Older minors reject these displays and the drawer preference.
- Independent workspace editors use opaque workspace IDs instead of project
  ownership. Workspace actions run on the explicit plugin owner. Session 1.2
  model-only turns use host-created private workspace directories with tools
  denied, while linked repositories remain many-to-many scan sources.
- The owner checks approved declarations, enablement and the page's `page.project`
  or `page.plugin` grant under the lifecycle lock and resolves explicit opaque project IDs locally.
  Disabled, revoked and offline owners cannot silently reuse another owner's data.
- Plugins own private storage and secret redaction. Browser drafts remain local
  to the selected owner/project. Save is explicit and never automatically retried;
  the pentest consumer uses revision checks and atomic mode-0600 writes.
- Scan controls use the existing action broker, including disclosure and consent.
  Result trees use the existing bounded tree renderer.

### Managed session requests

```mermaid
sequenceDiagram
    participant U as Settings client
    participant P as Owner-local plugin process
    participant T as NDJSON supervisor
    participant B as SessionBroker
    participant S as Session service and queue
    participant H as Local host
    participant D as Owner state.db
    participant O as Completion pump
    participant R as Owner project registry

    U->>D: Permission-profile CRUD through core HTTP API
    P->>T: Call session/run, caller request ID and operation ID
    T->>B: Deadline-bound unary request
    B->>D: Read enabled installation, grants and optional scalar project
    B->>R: Session 1.1 projectId, resolve owner-local root after session.project grant
    opt Session 1.6 workspace attribution
        B->>R: Resolve associatedProjectId on the same owner after session.associate grant
    end
    B->>B: Reject traversal and resolved symlink escape
    B->>D: Reserve plugin and operation ID, or return stored result
    B->>D: Resolve named profile rules, or pin all-tools-denied for noTools
    B->>D: Reserve provisional directory attribution, if requested
    alt Session 1.10 run on a branch, after session.worktree grant
        B->>H: CreateWorktreeSession with branch and pinned rules
        H->>S: Create session in the new or reused checkout
        H->>H: Remove what a failed creation added
    else Run in the project checkout or a private workspace
        B->>S: CreateConfigured with pinned rules
    end
    B->>D: Commit attribution after creation, release own claim on confirmed failure
    B->>D: Link session to plugin
    B->>S: Enqueue prompt with exact agent/model
    B->>D: Persist run result
    B-->>P: Result on caller request ID, sessionId or safe error
    opt Session 1.8 and stream true on this request
        S-->>B: Live assistant text events for the linked session
        B-->>P: Coalesced partial snapshot after grant check
    end
    S->>D: Completed assistant text or turn error, and observed usage, idempotent outbox append
    O->>D: Claim due head per session
    O->>P: Call session/completed with usage, stable sess-out row ID
    P-->>O: Empty object acknowledgement
    O->>D: Mark done, or retain and schedule retry
    opt Session 1.10 status, abort or respond, on a separate worker lane
        P->>B: Run operation ID, never a session ID
        B->>D: Check grants and resolve the plugin's own run receipt
        B->>S: Read activity and prompts, stop the run, or answer one prompt
        B-->>P: Run state or safe error
    end
```

- `internal/pluginsmod/session.go` handles admission and the immediate
  result. The supervisor keeps separate request-ID sequences in each direction;
  IDs can overlap without confusing a run reply with a completed-turn reply.
  `session_runs.go` reserves each plugin's operation ID durably before creation
  and keeps its result across reloads. Conflicting payloads are rejected; pending
  receipts never start another session after an uncertain crash.
- Named permission profiles live in owner state. CreateConfigured applies their
  exact rules before the queue receives the plugin's prompt. Unknown or deleted
  names return `not_found` to the caller without creating a session.
- Session 1.1 can resolve an opaque owner-local project ID with the additional
  `session.project` grant instead of requiring a global project setting. It does
  not infer ownership from directories or fall back to another machine.
  `noTools` overrides profile rules with an all-tools-denied rule before prompt
  admission. Blank agent/model values preserve host defaults.
- Session 1.10 project runs can use a branch worktree and pin their own rules.
  `session_worktree.go` goes through the local host's `CreateWorktreeSession`, so
  checkout paths, reuse and rollback stay with the host. The host creates one
  session per checkout path at a time, and a failed creation removes only the
  checkout and branch it added. It keeps a checkout that a session or terminal
  already uses, or that has local changes. `session_control.go`
  serves `status`, `abort` and `respond`; it resolves a run through the plugin's
  own receipt, then acts on the conversation's active execution. These calls have
  their own worker lane. A plugin's answer to a prompt is recorded as the
  plugin's, never as a user decision or an automatic approval. The owner holds
  the agent's reply event until that answer settles, so conversation streams,
  including a hub's, name the right actor. See [ADR 0013](https://github.com/ocman/ocman/blob/main/docs/adr/0013-let-plugins-manage-their-own-project-sessions.md).
- Session 1.6 `associatedProjectId` resolves through that same owner-local catalog
  under `session.associate`, independently of the private execution directory.
  `pluginsmod/session_projects.go` owns the append-only schema migration and
  immutable directory association. Provisional operation-qualified claims fence
  concurrent creation and stay out of inventories. Confirmed pre-creation errors
  release only that claim; creation commits attribution independently of caller
  cancellation, and later delivery failures cannot erase it. Uncertain native
  outcomes and abandoned claims remain fenced. The owner overlays committed attribution during project-index
  refresh, including zero-stat targets without history. Remote inventories carry
  the association; shared upstream groups and browser project identities retain
  source statistics but select real project directories for display and launch.
  Permissions and session directories never change, and source cleanup cannot
  erase the association. Historical unassociated runs need an explicit merge.
- `internal/pluginsmod/session_outbox.go` records and pumps completions. The durable
  mapping and AUTOINCREMENT outbox ID survive reopen. Pending deliveries replay
  after a crash, including one after the consumer's effect but before host ack.
  Consumers must durably deduplicate the stable operation ID.
- `internal/pluginsmod/session_sweep.go` recovers completions whose idle edge was
  missed. It compares the stored version of every linked session, read from
  `state_conv.db` and `state.db` by `server.storedPluginSessions`, with the one
  its last check saw, and skips sessions proven settled.
- `internal/pluginsmod/session_partial.go` watches the owned session's event
  stream for runs and follow-ups that negotiate session 1.8 and request `stream`.
  It ignores initial state frames, keeps only the latest text snapshot,
  rechecks grants before dispatch, and does not write
  to the outbox. The final assistant message's receipt key supplies the
  matching turn ID on durable delivery.
- Observed tokens and cost are stored with the completion in the same outbox
  insert. Missing usage remains unknown across retries; it is never synthesized
  as free inference. The v2 compatibility converter marks synthesized UI defaults
  as unavailable, so a display zero cannot become observed zero-dollar usage.
  A new append-only module migration adds the metadata column.
- Only an empty JSON object acknowledges completion. Revocation pauses delivery
  without consuming attempts. Six failures retain a dead letter and block that
  session. Session retry/discard controls are still missing, so operator recovery
  does not yet match the conversation outbox's guarantees.
