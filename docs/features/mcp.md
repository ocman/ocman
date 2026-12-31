---
title: MCP server
weight: 3
---

Ocman embeds an optional MCP (Model Context Protocol) server exposing
Inbox, routine, pull-request, session inspection, creation and messaging, and
file-embedding tools.

Ocman works fine as a plain dashboard without this. Install it only if you
want conversational Inbox delivery, routine management, pull-request tools,
session inspection, or embedded file display.

## Endpoint

The server uses the Streamable HTTP transport and listens on its own
loopback-only port, separate from the web UI:

- `http://127.0.0.1:8227/mcp` is the dedicated MCP listener (`-mcp-addr`).
  It works the same in dev and production and requires the install's bearer
  token (see [Authentication](#authentication)).
- `http://localhost:8228/mcp` is the same endpoint on the web UI's port,
  both in dev (Vite proxies it to the backend on `:8229`) and for the
  production binary's default `-addr`. Password auth applies there, so a
  native MCP client gets `403` when auth is configured.

`/api/capabilities` also reports the recommended URL as `mcpServer.url`. Both
paths are localhost-only. Origin-less native MCP clients work,
cross-origin browser requests are rejected.

The dedicated listener exists because MCP clients cannot present an auth
cookie. It is unsafe to accept them on the web UI's port, where every request
forwarded by a reverse proxy arrives from `127.0.0.1`. Binding a separate
loopback-only listener keeps it out of reach of a proxy pointed at the main
port. Ocman refuses to bind `-mcp-addr` to a non-loopback address, and
`-mcp-addr ""` disables the dedicated listener entirely.

## Authentication

Every local user, not only you, can connect to a loopback port, so the
dedicated listener does not trust the peer address alone. `/mcp` and
`POST /hook` on it require `Authorization: Bearer <token>` and answer `401`
otherwise.

Ocman generates the token once per install, keeps it sealed in `state.db`
and writes it on every start to `mcp-token` in the state directory
(`~/.local/share/ocman/mcp-token` by default, beside `state.db`) with mode
`0600`. If ocman cannot load the token, the dedicated listener stays off.

- OpenCode: the installed entry carries
  `"headers": {"Authorization": "Bearer {file:<state dir>/mcp-token}"}`.
  OpenCode substitutes the file's contents when it loads the config, so the
  token never lands in `opencode.json`. On startup, Ocman backs up and repairs
  existing entries that point to its local web listener once the dedicated
  listener is available. Entries for other hosts can move to the v2 layout,
  but Ocman does not redirect them or add the dedicated listener's credential.
  If you configured the development proxy on `8228` instead of the bound web
  port, update the URL and token-file reference manually. If OpenCode still
  reports the old URL after repair, use `/reload` and check the connection again.
  Before launching a tool-bound OpenCode plugin session, Ocman checks the
  selected connection's effective workspace configuration. It can reconnect
  once to the dedicated listener or use an already-connected web fallback.
  If neither is available, Ocman returns a retryable launch error without
  allocating a session or submitting a prompt.
- Ocman passes the token to Claude Code through a private `--mcp-config` file
  and to Codex, Antigravity, Grok, Junie, Kiro and GitHub Copilot through ACP session setup. The token stays off
  the command line. History readers receive no MCP credentials.
- Ocman installs its bundled skills in `$CODEX_HOME/skills`, in the `skills`
  directory of your Grok, Junie, Kiro and Copilot homes and in the private
  `antigravity/native/config/skills` directory under Ocman's data directory.
  Standalone Codex, Grok, Junie, Kiro and Copilot sessions using the same home can also see these skills.
  Ocman updates or removes only unmodified copies that it installed.
- The Claude hook plugin's `ocman hook` command reads the token from the file
  named by `--token-file` (default: the state directory's `mcp-token`).
- Any other client, for example a Claude Code you start in a terminal, needs
  the header from a private configuration file. Do not pass the token as a
  command-line argument, for example with `claude mcp add --header` or
  `claude mcp add-json`: other local users can read a process's arguments.
  For Claude Code, write an MCP config file that only you can read, the same
  way ocman configures the Claude sessions it launches:

  ```sh
  (
    umask 077
    mkdir -p ~/.config/ocman
    printf '{"mcpServers":{"ocman":{"type":"http","url":"http://127.0.0.1:8227/mcp","headers":{"Authorization":"Bearer %s"}}}}\n' \
      "$(cat ~/.local/share/ocman/mcp-token)" > ~/.config/ocman/claude-mcp.json
  )
  claude --mcp-config ~/.config/ocman/claude-mcp.json
  ```

  `umask 077` creates the file with mode `0600`. `printf` is a shell builtin
  in bash and zsh, and `cat` only receives the token file's path, so the token
  never appears in any process's arguments. Pass the file's path to
  `--mcp-config` on every start, for example from a shell alias. The file
  holds a copy of the token, so keep it private and rewrite it if you replace
  `mcp-token`. The token never goes in a URL or query string.

## Setup

Ocman checks OpenCode's global config on every page load and, if it doesn't
find its own entry, shows a toast offering to install it. Clicking **Install**
writes the entry below into `~/.config/opencode/opencode.json`
(`$XDG_CONFIG_HOME` and `OPENCODE_CONFIG` are honoured), after copying the
original to `opencode.<timestamp>-backup.json` in the same directory. Every
other key in the file survives, including any other MCP servers. Restart
OpenCode afterwards, since it reads the config at startup.

Ocman won't touch a config it can't rewrite losslessly, meaning a `.jsonc`
file or a `.json` file with comments. The toast then shows the URL to paste in
yourself. It also offers to update a stale entry, say one still pointing at an
older port. `GET /api/mcp/config` returns the same information.

To do it by hand, add the server to your project's `opencode.json` or the
global config:

```json
{
  "$schema": "https://opencode.ai/config.json",
  "mcp": {
    "ocman": {
      "type": "remote",
      "url": "http://127.0.0.1:8227/mcp",
      "enabled": true,
      "headers": {
        "Authorization": "Bearer {file:~/.local/share/ocman/mcp-token}"
      }
    }
  }
}
```

The MCP port is fixed, so this config works for both `make dev` and the
production binary. Change it if you moved the listener with `-mcp-addr`.

## Tools

Agents should include a short, goal-focused `intent` string on every tool call,
including help and read-only calls, for example
`"intent": "Find the session that reported the build failure"`. The tool schemas
and bundled skills encourage this; the API keeps the field optional for existing callers.
Ocman shows it beside the tool name in the conversation. It does not change
the operation, permissions, or confirmation requirements. Omit it to keep the
usual argument summary. In Code Mode, supply `intent` as an inline string literal
in `tools.ocman` calls; variables and computed values are not evaluated for display.

| Tool | Description |
|------|-------------|
| `artifacts` | Publish and inspect project artifacts (reports, screenshots, generated files, links). Actions `help`, `create`, `list`, `get`; there is no delete. `create` needs `directory` and `title`, takes an optional `platform` + `session_id` pair, `files` (`{path}` or `{name, content, mime}`) and `links` (`{url, label}`), and returns the artifact `id`, its ocman UI `url`, item URLs, and a markdown snippet. `list` filters by directory or session and pages with `cursor`/`limit`. Installed skill: `ocman-artifacts`. |
| `inbox` | List and read active owner-local Inbox items, send new items, and recall them by opaque ID. Unknown and already recalled IDs are successful no-ops. Use `action: "help"` for schemas and examples. Agents should send only asynchronous completions needing attention, blocked decisions, or important failures, not routine progress. |
| `routines` | Create, inspect, update, run, and soft-delete routines. Use `action: "help"` for current inputs, examples, output schemas, and domain errors. |
| `webhooks` | Create and inspect owner-local webhook inboxes, subscribe or unsubscribe routines, inspect recent deliveries, and redeliver a stored delivery by ID to the current subscribers. Actions `help`, `list`, `get`, `create`, `subscribe`, `unsubscribe`, `deliveries`, `redeliver`. Uses the saved relay settings. Ingestion URLs are credentials; shared secrets and relay management credentials are omitted. |
| `pull_requests` | List every unfinished linked PR across projects and machines with `overview`; browse project PRs, checks and mergeability; launch PR sessions or worktrees; link/unlink PRs to sessions; start/stop persistent watches; prepare unsent feedback, checks and conflict task prompts. Use `action: "help"` for required inputs and examples. Project actions require an absolute `directory` and explicit `remote_id`; session actions default to the calling session and accept an Ocman `session_id`, a native one with its `platform`, or an absolute `directory` for automatic unique-session lookup. Optional `platform` and `remote_id` narrow lookup; ambiguity returns candidates without performing the action. `checks` also accepts a linked PR's `host`, `repo` and `number` and reads its head commit; `linked` is compact by default and filters by `number`. Does not create or merge PRs, change credentials, or approve cross-fork fetches. See [Pull requests](../pull-requests/#mcp-tool). |
| `forge_issues` | List a project's GitHub or Forgejo issues and `launch` an agent session or worktree on one. Actions `help`, `list`, `launch`. Requires an absolute `directory`, explicit `remote_id` and upstream `remote` name. `list` takes optional `state`, `mine`, `page`, `refresh` and `detail`. Does not create, comment on or close issues. These are not Factory Issues. See [Pull requests](../pull-requests/#issues). |
| `sessions` | Session listing, search, detail inspection, creation, messaging, waiting, stopping, compacting, forking, archiving, and snoozing. Use `action: "help"` for schemas and examples. `list`, `search`, `get`, and `wait` are read-only; search matches all available session IDs, titles, directories, platforms, and host names, and hides plugin sessions unless `origin` names `plugin`. With `content: true` it also searches user and assistant message text shown in the conversation (not tool output or hidden messages) in sessions updated in the last `since_days` (default 7). Each hit returns up to five `{partId, messageId, role, snippet}` matches. Content search reads this machine's retained conversation history across platforms and never covers remote owners. Results depend on history ingestion progress. `get` and `send` need the recipient's `session_id`; pass `platform` when that ID is ambiguous. `get` is compact by default; see [Read a session](#read-a-session). `create` starts a new session. `send` delivers `prompt` to an existing session, or holds it until the current turn ends with `queue: true`; `queued` lists held messages and `cancel_queued` drops one the caller queued. `archive` and `unarchive` take a `session_id` and optional `platform` and resolve the session's update time on the server. An idle session is archived immediately. A busy session on this machine, including one archiving itself, returns `deferred: true` and is archived when its current turn finishes, because activity after the archive time would resurface it; a restart before then drops the deferred archive. A busy remote session is rejected. `wait` returns when a session settles, needs the user or a timeout passes, and `stop` ends the current turn of a session the caller created; see [Wait for and stop sessions](#wait-for-and-stop-sessions). `compact`, `fork`, `snooze` and `unsnooze` maintain sessions; see [Compact, fork and snooze sessions](#compact-fork-and-snooze-sessions). |
| `investigate_link` | Prepare an [Investigate this link](#investigate-this-links). Requires `problem`, `project` (an absolute project directory), and `parent_session_id`. Optional `platform`, `model`, and `remote_id`. Returns `url` and `markdown`. |
| `projects` | Find projects and machines, and the identifiers other tools take. Read-only. `list` returns each project's `name`, `project_id`, `directory`, `remote_id`, `machine` and `last_activity`, newest first, with optional `query`, `remote_id`, `include_archived` and `limit` (default 50, maximum 500). `machines` returns this machine (`local`) and every configured remote with its connection `status` and exact `platform` IDs. Unreachable machines are reported, never skipped. See [Find projects and machines](#find-projects-and-machines). |
| `usage` | Look up spend and remaining subscription quota on this machine. Read-only. `summary` returns cost, tokens and session counts for a period, optionally for one project `directory`, split by `model`, `day` or `project`. `quota` returns each account's used and remaining quota, reset times and the age of the reading. See [Check usage and quota](#check-usage-and-quota). |
| `models` | Read the model catalog for an absolute `directory`, with optional `platform`. Pass the target's compound platform ID for a remote machine; omit it only when one platform is available. Returns `platform`, `models`, defaults, `hasProviders`, and `liveConnection`. Each model includes `provider`, `model`, `isAvailable`, and any reasoning variants. Use `provider/model` with `sessions` creation. Reads an existing instance without launching one; historical entries remain visible when live provider data is unavailable. |
| `worktrees` | List a project's git worktrees on one machine and remove one that is clean and unused. Actions `help`, `list`, `remove`. Both need an absolute `directory` and an explicit `remote_id`; `remove` also needs the worktree's `path`. Removal keeps the branch and its commits, has no force option, and reports the guard that refused it. See [List and remove worktrees](#list-and-remove-worktrees). |
| `embed_file` | Make a file on disk viewable to the user in the ocman UI. Takes an absolute `path` (plus an optional `label`) and returns a signed URL and a markdown snippet the agent pastes into its reply. Images and SVGs render inline, videos play inline, and STL files offer an interactive 3D preview; PDFs and other types open or download in the browser. See [Embedding generated assets](#embedding-generated-assets). |
| `render_ui` | Render a structured result directly below the tool call using A2UI v0.9.1 and Ocman's custom catalog. Call `action: "help"` for the catalog, schemas and examples, then `action: "render"` with `title`, `summary` and `messages`. Supports text, layouts, sortable tables, charts, stat tiles, text fields, checkboxes and buttons. See [Agent-generated results](#agent-generated-results). |
| `plugin_session_tool` | Dispatcher for tools a plugin grants to a private session it started. Only usable with that session's binding. See [Plugin session tools](../session-tools/). |
| Plugin agent tools | Tools declared by enabled plugins on this machine and approved with `tool.agent`, listed under their declared names. Arguments are validated against each tool's schema. Requests needing consent return `confirmation_required` until the user approves them in ocman; repeat the call with `confirmation_id`. See [Plugin agent tools](../plugin-agent-tools/). |

### Tools a session may not use

A session's [permission rules](../session-permissions/#rule-behavior) also apply
to ocman's own tools and plugin agent tools. A rule that denies
`mcp__ocman__<tool>` or `ocman_<tool>` works for Claude Code, Codex,
Antigravity, Grok, Junie, Kiro and GitHub Copilot sessions alike, even when the platform never asks ocman before the
call. Such a tool is refused when called, and left out when the session lists its
tools. A client that listed them before the rules changed still sees it, but
cannot use it. If the rules cannot be read, calls are refused. OpenCode enforces
the same rules itself.

This relies on the caller context described below, so it limits a cooperating
agent and is not a security boundary. Clients that do not name a session, or name
one ocman does not know, are not limited.

Session search matches the full available catalogue, including older and archived
sessions, before applying `limit` (default 100, maximum 500 results). It does not
restrict matching to the newest 500 sessions. `since_days` only controls the
content-search window, not title or other metadata matching.

Session `list` returns compact rows by default: `id`, `platform`, `url`, `title`,
`directory`, `branch`, `status`, `origin`, `routineId`, `parentId`,
`timeCreated`, `timeUpdated`, `archived` and `remoteId`. Pass `detail: true` for
the full metadata, including costs, tokens and read state. `since_days` keeps
sessions updated in the last 1–365 days. `origin` selects and `exclude_origin`
drops comma-separated creation origins (`user`, `routine`, `plugin`, `factory`,
`external`). For example, `exclude_origin: "plugin,routine"` hides automated
sessions. Plugin sessions are hidden by default in `list` and `search`; pass `origin` naming `plugin` to include them, which replaces the default. `search` accepts the same `origin` and `exclude_origin` filters. Owners report the origin recorded in their session catalogue, including remote machines. Rows without a recorded origin count as `user`, or as `routine` or
`factory` when linked to one. Filters apply before `limit`, so automated sessions
cannot push matching sessions past the cap. `platform` keeps rows whose `platform`
matches exactly, as shown in the rows; remote machines use compound IDs such as
`r-box:opencode`. Each call returns at most `limit` rows (default 100, maximum 500).
To read further, pass `offset` (the number of matching rows to skip) and keep
requesting pages until one returns fewer than `limit` rows. Rows reflect the
catalogue at call time, so sessions updated between pages can shift them. `offset`
applies to `list` only; `search` still returns its first 500 matches.

`sessions` with `action: "send"` wraps the prompt in an agent-message envelope
before using the existing direct-send path. Native history retains that envelope;
the dashboard renders it as an **Agent message**, not a user bubble. The source
is `ocman.sessions`, not an authenticated sending-session ID, and the message
does not carry user authority. Older plain-text deliveries remain unchanged
because they have no reliable agent-origin marker.

Each `list` and `search` row includes a dashboard `url`. Session `get` returns
the `url` at the top level, alongside the session and its messages. Session
creation returns `platform`, `session_id`, `directory`, and `url`.
When presenting a session, render its `url` as a clickable Markdown link for the
user. Canonical session links identify the session and its owning connection,
so the owner dashboard or a connected hub can open them without scanning
other machines. Legacy links include the platform. Internal MCP links
are root-relative, such as `/session/…?platform=…`, so opening them keeps the
viewer's current dashboard domain and port. Keep them relative in Markdown.
External links, such as forge and relay URLs, remain absolute.
If creation succeeds but setup or prompt delivery fails, the error also includes
a link to the created session.

Routine results link to the run history drawer, or to settings after creating
or editing a routine. Their `url_scope: "serving_dashboard"` means the path
only works on the dashboard of the instance that served the MCP call, not on
the hub for routines defined on a remote instance. Artifact list rows and newly
sent Inbox items also include a dashboard `url`. Webhook inbox and delivery
links open the corresponding drawer, even for deliveries outside the recent
list while they are retained. For a dashboard link, use `url`, not the webhook's
credential-bearing `ingestionUrl`.

Tools address sessions by their Ocman session ID (`ocm_…`), as returned by
`sessions list`, `search` and `get`. A native platform session ID is rejected,
with one exception: the calling session may pass its own native ID, which
ocman replaces with its Ocman ID before the tool runs or stores anything.

To create a session on a specific platform, pass an absolute `directory` and
`platform`, such as `claudecode` or `r-machine:claudecode`. No caller `session_id`
is needed. Supply both `platform` and `session_id` only when using an existing
session to infer its project directory.

For example, list models before choosing one for a new session:

```json
{"directory":"/absolute/project/path","platform":"opencode"}
```

Call `models` with these arguments. When `hasProviders` is true, entries with
`isAvailable: true` belong to connected providers. When it is false, availability
is unconfirmed and the list falls back to historical models and favorites.

## Find projects and machines

Use `projects` when a tool needs a `directory`, `remote_id` or `platform` you
don't know:

```json
{"action":"list","query":"website","intent":"Find the website checkout"}
```

- A project with checkouts on several machines has one row per machine and
  directory, all with the same `project_id`. A `directory` exists only on the
  machine in that row's `remote_id`.
- A project merged into another on the same machine is part of
  that project's row. A `query` for the old directory still finds it.
- `remote_id` limits the list to one machine. It returns an error if that
  machine isn't connected.
- `unavailable_machines` names machines whose projects couldn't be read, so a
  missing project may be there.
- `{"action":"machines"}` lists platform IDs under `platforms[].id`. Pass one
  unchanged as `platform`, for example `r-machine:claudecode`. `available: false`
  means the platform can't start sessions now.
- Machine rows never include addresses or tokens. A machine without a
  `remote_id` can't be addressed, for example because it has never connected.

## Check usage and quota

Use `usage` to see what a project cost, or which account still has quota:

```json
{"action":"summary","directory":"/absolute/project/path","days":7,"group_by":"day","intent":"Check this week's cost"}
```

- `summary` covers calendar days in the machine's time zone: the last `days`
  (default 7, maximum 366), or `from` and `to` as `YYYY-MM-DD`. It returns at
  most `limit` rows (default 10, maximum 100). `total` covers every row.
- `directory` includes subdirectories and managed worktrees.
- Figures cover this machine only. Run `usage` through ocman on a remote machine
  for its figures.
- `cost_usd.reported` comes from the platform. `cost_usd.estimated` is tokens at
  public API prices for requests without a reported cost, not what a
  subscription charges.
- `null` means unknown or nothing recorded. `unknown` counts requests and tokens
  the figures leave out. `history_complete: false` means the history import is
  unfinished or partly failed, so figures may be too low.
- `{"action":"quota"}` returns the same cached readings as the dashboard.
  `quota_known: false` means the remaining quota is unknown, not exhausted. A
  window that reset after its reading has `null` percentages.
- Quota results never include credentials or email addresses. An account whose
  name contains an email address is shown by its connection ID.

## Agent-generated results

The `render_ui` tool advertises A2UI support in its description. Agents call
`{"action":"help"}` to discover the supported protocol version, catalog ID,
JSON schemas, limits, a complete form example and a chart example. This works through the existing
MCP connection; no A2A or AG-UI server is required. Agents should use it when a
table, chart or form communicates better than prose, and keep a short text summary
for clients without Ocman's renderer.

Each `render` call contains one self-contained surface. Its messages use
`version: "v0.9.1"`, start with `createSurface`, then define components through
`updateComponents` and optionally replace scalar form data with `updateDataModel`.
The catalog ID is `https://ocman.dev/a2ui/results/v1/catalog.json`. It is an
identifier, not a URL the renderer fetches. This is a restricted custom catalog,
not support for the complete A2UI basic catalog.

Supported components are `Text`, `Column`, `Row`, `Card`, `Divider`, `Table`,
`BarChart`, `PieChart`, `MultiBarChart`, `LineChart`, `ScatterChart`, `Stat`,
`TextField`, `CheckBox` and `Button`. Bindings reference a single
top-level data field, such as `{"path":"/job"}`. See the tool's help for exact
properties. HTML, scripts, external resources, functions, templates, theme
overrides, `deleteSurface` and updates to earlier calls are not supported.

The Go tool and browser validate against the same schemas. Results are limited
to 64 KiB, 32 messages, 100 components, depth 16 and 500 rendered nodes. Tables
have at most 200 rows and 12 columns; bar charts have at most 50 non-negative
values. See [Charts](#charts) for the other chart limits. Invalid results remain available as ordinary tool output rather than
being partially rendered. Tool validation errors use `VALIDATION_FAILED` so the
agent can correct its payload.

Results are retained with normal conversation tool output and can be rendered
again after reload. Unsaved form edits are local to the mounted result and reset
on reload or session changes. They are not sent while typing.

Clicking a result button opens a review dialog showing the resolved A2UI action.
Only **Send response** sends it as a normal user message to the displayed
session's owning platform. The agent receives the action name, surface and
component IDs, timestamp and resolved context. Rendering never performs an
operation, and sending an action does not bypass session permissions. Read-only,
shared and disconnected conversations disable form editing and action delivery.
Tables can still be sorted locally.

### Charts

Charts take data, never colors or styles. Each chart has a `label`, used as its
caption and accessible name, and optional `unit` (a short suffix such as
`cores` or `MiB`) and `format` hints. `format` is `number` (the default),
`compact` (`1.2K`), `percent` (values already on a 0–100 scale) or `bytes` (raw
bytes shown as KiB, MiB or GiB).

| Component | Data | Limits |
| --- | --- | --- |
| `BarChart` | One series of labelled values | 50 non-negative values |
| `PieChart` | Labelled slices; `variant` is `donut` (default, with the total in the middle) or `pie` | 1–50 non-negative slices with unique labels |
| `MultiBarChart` | `categories` plus `series`; `mode` is `grouped` or `stacked`, `orientation` is `vertical` or `horizontal` | 1–50 categories, 1–8 series of non-negative values or `null` |
| `LineChart` | `x` of type `category`, `number` or `date`, plus `series`; `area` fills to zero | 2–366 x values, 1–8 series of numbers or `null` gaps |
| `ScatterChart` | `series` of `[x, y]` points, with `xUnit` for the x axis | 1–3 series of up to 200 points |
| `Stat` | One headline `value`, optional `delta`, `deltaLabel` and `better` (`up`, `down` or `neither`) | — |

Every series has one value per category or x value, and series names are unique
within a chart. Numeric and date x values must strictly increase. Dates are
`YYYY-MM-DD` or `YYYY-MM-DDTHH:MM[:SS[.sss]]` with an optional `Z` or `±HH:MM`
offset; times without a zone are UTC. A result renders at most 12 pie, multi-bar,
line or scatter charts.

Pies sort slices largest first and show at most eight. The rest, and slices under
2% of the total when there are at least two of them, fold into a neutral
**Other** slice. The data table still lists every slice.

Colors come from a fixed colorblind-safe palette of eight `--series-*` tokens,
chosen so neighboring slots stay distinguishable under common color-vision
deficiencies. Except in scatter charts, each distinct series or slice name keeps one color in every chart
of a result, in order of first appearance. A pie of per-app CPU and a pie of
per-app memory therefore color the same app the same way. A chart that includes
a name past the first eight colors its series in its own order instead. Names
called `Other` are always neutral. Scatter charts are capped at three series
because only the first three palette colors stay distinct when every pair is
compared. Scatter always assigns those colors in its own series order, ahead of
cross-chart name consistency. `Other` stays neutral.

Charts show exact values in hover tooltips, add a legend for two or more series,
and include a collapsible data table. The canvas has an accessible name
describing the chart. Stat deltas show an arrow and a sign, and screen readers
also get "better" or "worse", so color never carries the meaning on its own.

### How results are rendered


```mermaid
flowchart LR
    Agent[Agent MCP client] -->|render_ui help and render| Module[agentui module]
    Schemas[Shared A2UI catalog and schemas] --> Module
    Module -->|validated self-contained tool result| History[Normal conversation history]
    History --> Renderer[Native React result renderer]
    Schemas --> Renderer
    Renderer -->|explicit action review| User[User confirmation]
    User -->|normal owner-qualified message| Session[Existing session send path]
    Session --> Agent
```

- `internal/agentui` contributes the `render_ui` MCP tool and validates the
  restricted A2UI v0.9.1 result catalog. It has no database tables, network fetches
  or session-mutation endpoints. Each call is an independent snapshot.
- The browser revalidates retained tool output against the same schemas using
  Ajv, then renders shared Ocman controls and tables. Charts use the
  dashboard's chart.js setup, loaded with the first chart a conversation shows.
  The catalog allows no generated code or external resources. Graph validation
  bounds recursion and rendered node counts on both sides.
- Action callbacks are scoped by `OcmanRuntimeProvider` to the owning platform
  and session. User confirmation sends a normal message through the existing
  send path. Shared, disconnected and ownerless views have no action callback;
  session changes discard unsent UI interactions.

### Security boundary

The A2UI renderer accepts data, not web content. Text, table cells, chart labels
and form values are rendered as literal text. The catalog rejects images,
iframes, HTML properties, arbitrary styles, resource URLs and function calls.
Catalog and schema identifiers are never fetched from the network. The only
network operation a result can initiate is a user-confirmed response through
Ocman's existing session API.

The dashboard and relay viewer add a browser-level defense. Their CSP blocks
external image loads and scopes WebSockets to the serving host and port. Local
and embedded images still render. External conversation images require an
explicit per-image opt-in in authenticated views, using a script-free opaque
iframe whose policy allows only that image's origin. Consent resets on reload
and is unavailable in public shared views. The wrapper does not fetch on the
server or expose Ocman's DOM/storage; the external image request can still
disclose the viewer's IP or that site's cookies. Normal user-clicked links
remain links. See [HTTP serving](../../configuration/#http-serving).

Do not add URL-bearing components or generated HTML/JavaScript to the native
A2UI catalog without a separate security review.

HTML [artifact previews](../artifacts/) have a separate iframe sandbox. Opt-in
script execution never grants `allow-same-origin`. Both preview modes block
external subresources; the interactive policy also blocks fetches. A sandboxed document can still
navigate itself, so that mode is not a strict no-egress environment.

## List and remove worktrees

`worktrees` shows which checkouts a project has and can remove one. Agents are
told to remove a worktree only when you ask for it.

```json
{"action":"list","directory":"/absolute/project/path","remote_id":"local","intent":"Find finished worktrees"}
```

`list` returns each worktree's `path`, `branch`, `head`, `main`, `locked`,
`managed` and `state`, plus the sessions using it with their status and whether
they have queued messages. `state` is `clean`, `dirty` or `unknown`. It lists up
to 20 sessions per worktree, active and queued ones first, and leaves out finished subagents. `session_count` is the total, and
`sessions_incomplete` means some sessions could not be read, so a worktree
without sessions may still be in use.

The machine that owns the worktree checks every guard itself. A refusal returns
`removed: false` with the `guard`, a `reason` and, for a session, its `session_id`:

- `main_checkout`, `not_a_worktree`, `unmanaged` or `missing`: the path isn't a
  worktree in the `.worktrees` directory Ocman manages for the project.
- `locked`, `git_operation` or `submodules`: Git needs the checkout.
- `dirty`: removal would delete modified or untracked files. Ignored files don't
  count and are deleted.
- `detached_commits`: HEAD is detached at commits that no local or
  remote-tracking branch contains.
- `caller_checkout`: the calling session works there. On this machine, a client
  that doesn't identify its session can't remove worktrees.
- `session_busy`, `session_waiting`, `session_queued` or `session_external`: a
  session using it is active, waits on you, has queued messages or runs outside Ocman.
- `terminal`: a terminal is open there.
- `unverified`: the sessions using it couldn't be checked, or couldn't get the
  checkout back afterwards because they reach it through a symlink.

Sessions don't need to be archived. An idle session gets its checkout back from
the branch on its next message, unless HEAD was detached or the branch has since
been deleted or moved. A disconnected machine returns an error, and so does a
removal on a machine whose Ocman is too old to check the guards; `list` still
works there, with `state` `unknown`.

## Factory

The [Factory plugin](../factory/) contributes `factory_plugin` and
`factory_plugin_control` when enabled and granted access to agent tools.
Request `action: "help"` for the installed tool contract.

## Routines

See [Bundled skills](#bundled-skills) for `ocman-routines` discovery. The
action-based `routines` tool supports listing, reading, creating, patching in
place (only the fields passed change), replacing, running, soft-deleting, and viewing run history. Its `help` action is the
authoritative contract for agents.

### Webhook triggers

Use `webhooks` with `action: "help"` for the current schema and a GitHub PR
filter example. Configure the relay URL and enrollment token once in
**Settings → Webhooks**, then:

1. Create a disabled routine with `routines`, or disable an existing one and
   set its `schedule_kind` to `none`.
2. Use `webhooks` `list` to reuse an inbox, or `create` with a `name`.
   The result includes the provider's ingestion URL. Treat it as a credential.
3. Call `subscribe` with `inbox_id`, `routine_id`, `header_predicates`, and
   `json_predicates`. Both predicate arguments are **JSON strings** containing
   objects keyed by header name or RFC 6901 JSON pointer. Use explicit `"{}"`
   for an unfiltered source. Conditions combine with AND and support
   `equals`, `oneOf`, and `exists`.
4. Register the URL with the provider, then enable the routine with
   `routines` `patch`. Use `webhooks` `deliveries` to inspect recent outcomes.

For an author-only GitHub review, filter `X-GitHub-Event` to `pull_request`,
`/repository/owner/login` to the organization, `/pull_request/user/login` to
the author, `/pull_request/draft` to boolean `false`, and `/action` to
`opened`, `synchronize`, `reopened`, or `ready_for_review`. Filtering `sender`
would select whoever caused the event, not the PR author.

Subscribing updates the filters for that inbox/routine pair. It does not change
the routine's schedule, enabled state, or other subscriptions. Unsubscribe the
old inbox when switching triggers. Remote routines are rejected.

The optional `secret` and `secret_header` on `create` describe a literal header
value. They do not validate GitHub's HMAC signatures. Without a shared header,
the relay authenticates ingestion using the token in the URL. Delivery payloads
are untrusted data, not instructions.

### Inbox

The bundled `ocman-inbox` skill describes `help`, `send`, `recall`, `list`, and
`get`. Agents should use `send` for
an asynchronous completion that needs attention, a blocked decision, or an
important failure outside the active conversation. Routine progress and
successful intermediate steps stay in the conversation.

Use `list` for active items on the current instance, newest first. Each summary
includes an opaque ID, title, category, unread state, creation time in Unix
milliseconds, and the originating session when available. Use `get` with that
`item_id` for the item summary and body. Both actions preserve unread state.
Marking items read and archiving them are dashboard operations.

## Sessions

The `sessions` tool inspects sessions with `list`, `search`, and `get`, and
starts new top-level sessions with `create`. Use `send` to message an existing
session when the user requests it:

```json
{"action":"send","session_id":"ocm_recipient","platform":"opencode","prompt":"The tests passed. Continue with the review.","intent":"Send the test results to the review session"}
```

For `send`, `session_id` identifies the recipient, not the calling session.
`platform` is optional for an unambiguous ID; use the compound platform ID for a
remote recipient. Delivery uses normal project/session model selection and the
recipient's permissions, and sends immediately, including mid-turn, without
changing its held queue. The response
`{platform, session_id, sent: true}` acknowledges delivery, not completion. Use
`get` to inspect replies. Do not blindly retry a failed request whose delivery is
uncertain, since that can send the same prompt twice.

A session from the Grok, Junie, Kiro or Copilot CLI that the user has not continued in ocman yet refuses
`send`, with or without `queue`. The user has to send it a message first.

### Queued messages

Add `queue: true` to `send` to wait for the recipient's current turn to end
instead of interrupting it:

```json
{"action":"send","session_id":"ocm_recipient","prompt":"The tests passed. Continue with the review.","queue":true,"intent":"Hand over the results after the current turn"}
```

The response is `{platform, session_id, sent, queued, message_id?}`. An idle
recipient normally gets the prompt right away (`sent: true`). Otherwise ocman
holds it in the same queue as the dashboard's follow-ups (`queued: true`) and delivers one
held message each time a turn ends. Held prompts keep the agent-message envelope,
survive a restart and are retried by ocman, so never send them again. After
repeated failures ocman sets a message aside: `queued` then shows it as `blocked`
with the reason in `error`. A message whose delivery could not be confirmed is
set aside at once, because the agent may already have it. An idle recipient that already holds messages, or
whose last message has no reply yet, waits for a recovery check that runs about
once a minute. Each check delivers only the oldest message, so later ones also
wait for the turns before them. Queuing resurfaces an archived recipient. A recipient that just switched
platforms must receive a direct message first.

`queued` lists what a session holds, in delivery order, including the user's
messages. Rows are compact: `text` is a preview, and `cancellable` marks the
messages you may cancel. `incomplete: true` means the platform's own queue could
not be read. Follow-ups held by a remote machine's own ocman are not listed.

`cancel_queued` takes `session_id` and `message_id`. It drops only messages that
the same calling session queued through this tool. Messages from the user, from
ocman or from another session are refused. Clients without caller context cannot
be told apart, so any caller can cancel messages they queued. Caller context
identifies a session but does not authenticate it: every MCP client on the
machine shares one installation token. The rule stops agents from cancelling the
wrong message by mistake, not a client that poses as another session. Messages
the user queued are never cancellable, whatever the caller claims. Once a message has
been handed to the recipient's platform, it can no longer be cancelled.

For a remote recipient, the ocman you call holds the message and delivers it
through the connection. All three actions fail when that machine is disconnected.

`create` sends `prompt` to the new session. OpenCode supplies the invoking session
through its per-call `_meta["ai.opencode/sessionID"]`, including in Code Mode.
Managed Claude, Codex, Antigravity, Grok, Junie, Kiro and GitHub Copilot sessions receive caller headers through their MCP
configuration when launched or resumed. The agent does not need to discover or
repeat its identity. No prompt injection, extra process or polling is involved.

Clients without transport context must supply either the caller's `platform`
and `session_id`, or an explicit target `platform`, `model` (`provider/model`),
and absolute `directory`. Directory-only requests from unbound clients are
rejected rather than silently selecting defaults. This requirement applies only
to MCP creation, not the plugin session API. Caller context is correlation and
inheritance context, not authentication or authorization. `agent`, `worktree`,
and `title` are optional.
With caller identity, an omitted model inherits the calling session's current
model only if the target platform's model inventory confirms it is available in
the checkout where the session will run, including a newly created worktree.
If the inventory is unreadable or the model is unavailable, the usual
project and platform defaults apply. An omitted agent uses
Settings' default agent. Explicit model and agent values override those defaults.
Explicit models are checked against the destination catalog before launching a
runtime, worktree or session. An unknown platform, unavailable model or failed
catalog lookup returns an error instructing the agent to ask for clarification,
not to remove the requested selection or substitute a default. Initial model
and agent selections also travel with owner-routed creation.
For the first prompt, an explicit MCP model bypasses project defaults and provider
cooldown fallthrough. A failing requested model must not silently become another
model. Ordinary composer sends retain their existing fallthrough behavior.

Creation acknowledges prompt admission, not execution. Verify the actual platform
and an assistant message's model using `get` before reporting that the requested
agent started. A stored user prompt or default model is not evidence of execution.
When startup remains unverified, report it without automatically resending the
prompt or sending a nudge.

A failed creation that allocated no session names the stage that failed, such as
`worktree setup`, `runtime preparation` or `session allocation`, a classified
cause and whether a retry can help. For example, a disconnected machine or a
platform without a ready instance can succeed later, while a rejected request or
an unexpected server error fails the same way on an unchanged retry. Raw causes
such as host paths and command output stay in the server log under
`MCP session creation failed`, with the same stage. When allocation may already
have happened, the error names the session that may exist and says not to
create another, because a new request would not deduplicate against it.

Like the new-conversation composer, an omitted `worktree` creates a fresh worktree
when the directory is eligible. Non-repositories, existing linked worktrees,
and repositories without a usable base use the current checkout. Set
`worktree: false` to use the given directory, or `worktree: true` to require a
fresh worktree. Git probe failures return an error rather than choosing a target.
A `directory` whose project was merged into another on the same machine starts
the session in that project, unless you set `worktree: false`. Existing worktrees
of the merged project are used as given.
`directory` must be absolute. When omitted, the target is the project root of the
calling session, identified by transport context or `platform` and `session_id`. `platform` also
selects the machine that runs the new session. Without caller identity, all three
target fields are required even when `model` has a platform prefix.
New sessions use the platform's
default permissions and do not inherit the caller's rules.

Caller context is resolved using indexed local catalogue lookups, not conversation
history or native-runtime probes. Native IDs must match exactly one retained
physical binding on this owner. Canonical IDs retain their exact account routing
key. Unknown, ambiguous, purged, disconnected or conflicting transport context
stops creation before allocating a child. An explicit destination never disables
this check. Existing authentication remains required; caller metadata grants no
additional permissions. Optional model inheritance may read the latest message,
but a failed history read cannot erase the creator link.

Validated caller identity is saved as the new session's
creator in the MCP-serving instance's `state.db`, including launches in another
project and on a remote machine. Both references retain their platform and
machine scope. The link is saved before the first prompt and remains if prompt
delivery fails. Failure to save the link stops prompt delivery and returns the
created session's identity. Unbound external requests without caller identity have no creator
link. This provenance is separate from native subagent ancestry and does not
change session grouping, lifecycle, or permissions. Older launches
are not backfilled.

```mermaid
flowchart LR
    OC[OpenCode per-call metadata] --> Resolve[Catalogue caller lookup]
    Managed[Claude / Codex / Antigravity / Grok / Junie / Kiro / Copilot session headers] --> Resolve
    Resolve -->|unique local owner and source| Caller[Canonical caller and account]
    Resolve -->|unresolved or conflicting| Refuse[Refuse before launch]
    Caller --> Selection[Validate explicit selection]
    Target[Explicit destination or caller defaults] --> Selection
    Selection -->|unresolved| Refuse
    Selection --> Checkout[Owner prepares target checkout]
    Checkout --> Launch[Check optional inherited model, allocate child]
    Launch --> Link[Persist creator link]
    Link --> Prompt[First prompt]
```

`sessions.get` and `GET /api/session/{id}` return a separate optional `creator`
object with `platform`, `sessionId` and `createdAt` (Unix milliseconds), read from
the serving instance's saved launch provenance. The platform includes machine
scope for remote creators. This field does not replace the native `parentId` or
add the creator to `sessionTree` or `subagents`. Sessions without a saved link omit it. A detail
provenance read failure is logged and omits the field without blocking conversation
access.

The compact sidebar response also includes `session.creator`, fetched in one
batch from the serving instance. Detail rows carry the same reference so an
activity refresh or open-session fallback retains the link. The sidebar nests
these independent sessions under their creator when both are in the displayed
list, including cross-project and cross-platform launches. Native `parentId`
takes precedence. Missing or filtered creators leave the session top-level;
cycles cannot hide rows. Independent sessions keep full cards and ordinary
archive behavior, while native subagents remain compact. The children and origin
filters follow these display links without changing lifecycle or permissions.
Sessions started by a plugin session are the exception: they count as your own,
so they stay in the normal list instead of being hidden with the plugin session.
Sidebar nesting and row keys use canonical `ocm_*` identities directly; there is
no fallback to platform-prefixed native IDs. Creator references still require
the matching platform and machine scope.

OpenCode permissions apply to whole tools, so requiring approval for `create` or `send`
also requires it for the read-only actions.

Use `create` for independent work that should show up as its own session. For
work inside the current turn, OpenCode's native Task tool handles subagent
delegation. A configured
subagent model overrides the caller's model; otherwise the subagent inherits
the invoking primary agent's model. The installed `ocman-sessions` skill also
documents one-off Task model selection.

### Read a session

`get` answers what a session is doing, what it last said and whether it needs
the user:

```json
{"action":"get","session_id":"ocm_child","message_limit":5,"intent":"Read the review session's latest reply"}
```

The default response has the same row fields as `list`, plus `model`, `creator`,
turn timestamps, `needs_user`, `pending`, `subagents`, `totalMessages` and the
latest `messages`. `warnings` lists conditions such as the session being open in
another instance. Each message has its role, time, visible text, attachment
names and any error. Tool calls are reduced to name, title and status. `model`
and each assistant message's `model` name what actually ran. `subagents` counts
all descendants and lists up to ten, blocked and running ones first.

`message_limit` (0 to 100, default 20) sets how many messages to read, and the
response is also limited in size, normally to about 20 KB of messages. The latest
assistant reply gets the most room. That reply and the newest message are always
kept; otherwise older messages are dropped first. Nothing is cut silently:

- A shortened text says how many characters are missing, at the end or, when only
  earlier parts of the message were dropped, at the start.
- `truncated: true` marks a shortened message, and the response as a whole.
- `messages_omitted`, `tools_omitted`, `files_omitted`, `warnings_omitted` and
  `subagents.omitted` count what was left out, and `note` says how to read more.
- `messages_older` counts the messages before `message_limit`.
- `history_incomplete: true` means older messages could not be read right now,
  for example from before a platform switch.

To read more:

- `message_id` returns one of the latest 100 messages with its tool input and
  output, limited to about 60 KB. Only the largest fields are shortened.
  `output_expired: true` marks an old tool call whose output, error and long
  input ocman deleted because the session was idle for over 30 days. It does not
  mean the call printed nothing.
- `detail: true` returns the full record: every message part including reasoning,
  token counts and `sessionTree`. It holds tool output twice and images inline,
  so a few messages can exceed a megabyte. Combine it with `message_id` to get
  one message.

`GET /api/session/{id}` always returns the full record.

### Wait for and stop sessions

`wait` blocks until a session settles or needs the user, for up to
`timeout_seconds` (5 to 50, default 25). The limit stays below common MCP client
timeouts; call it again to keep waiting.

```json
{"action":"wait","session_id":"ocm_child","timeout_seconds":25,"intent":"Wait for the review session to finish"}
```

The response is `{platform, session_id, state, needs_user, pending?, timed_out}`:

- `state` is `idle`, `busy`, `limited` (paused by a provider quota), `error` or
  `interrupted`. An outcome must hold for a moment before `wait` returns it, so
  a call right after `create` or `send` does not report the previous turn.
  `idle` does not mean the queue is empty: a held message can still start
  another turn, so check `queued` after sending with `queue: true`.
- `needs_user: true` means a permission or question blocks the session.
  `pending` lists up to ten, with the permission and its patterns or the
  questions and their options. `session_id` on an entry names the subagent that
  asked. `pending_truncated: true` means there are more prompts, or more than
  ten patterns, questions or options in one.
- A permission that auto-approve is still deciding has `auto_review: true` and
  does not set `needs_user`.
- `pending_unknown: true` means prompts could not be read, so one may be hidden.
- `timed_out: true` means the session was still working or not yet confirmed
  settled.

`get` returns the same `needs_user` and `pending` fields. Neither action can
answer, approve or reject a prompt; only the user can, in ocman.

`wait` follows session events, with a slow fallback read, and works for sessions
on connected remote machines. A disconnected machine is an error, not a settled
session. Cancelling the MCP request ends the wait.

`stop` ends a session's current turn, like the Stop button. It is allowed only
when the target's saved creator is the calling session, as identified by its
transport context and checked against the session catalogue. Arguments cannot
supply that identity, so clients without transport context cannot stop sessions.
The check keeps agents from stopping each other's work by mistake. It is not a
security boundary: like other caller context, the identity is not authenticated,
and a client with access to this MCP server could present another session's. The history stays and `send` can continue
the session. Queued follow-ups are kept and can start the next turn. Afterwards
the state is `idle`, `error` or `interrupted`, depending on the platform.

### Compact, fork and snooze sessions

`compact` summarizes a session's history to free its context, like `/compact` in
the dashboard:

```json
{"action":"compact","session_id":"ocm_child","intent":"Free context before the next review round"}
```

It changes what another agent remembers, so it follows the same rule as `stop`:
only the verified session that created the target may compact it. A session
cannot compact itself, because the call is part of its own running turn. A busy
session, a session without a reply from a known model and a platform without
compaction are refused. The response `{platform, session_id, compacting: true}`
means the platform accepted it or is still working. `compact` returns a failure in
the first five seconds, but only logs a later one: call `wait`, then `get` to
confirm the result. `stop` can end a running compaction.

`fork` copies a session's history into a new session in the same directory and
returns `{platform, session_id, url}`:

```json
{"action":"fork","session_id":"ocm_1","message_id":"msg_42","intent":"Try another approach from an earlier point"}
```

`message_id` is optional and takes a message ID from `get`. The fork then
contains the history before that message. Platforms that can only fork the whole
session refuse it. Forking starts no turn; use `send` to continue. The verified
calling session is saved as the fork's creator. Without caller context there is
no creator link, and caller context that cannot be verified stops the fork.
Claude Code copies the history when the fork gets its first message, including
turns the original session ran until then. If a timeout or a lost connection
leaves the outcome unknown, the error says that the fork may exist: look for it
with `list` before forking again.

`snooze` hides a session until a time and `unsnooze` brings it back:

```json
{"action":"snooze","session_id":"ocm_1","until":"2030-01-31T09:00:00+01:00","intent":"Hide this until the release"}
```

`until` must be an RFC 3339 time in the future with a UTC offset. The response
`{platform, session_id, snoozed, until}` repeats the deadline in UTC. The session
returns within a minute of it. Activity does not end a snooze, so unlike
`archive` a busy session, including the calling one, is snoozed immediately, on
this or a remote machine. Snoozing cancels an archive that is still waiting for
the turn to end. `unsnooze` leaves a session that is archived but not snoozed as
it is.

All four actions fail when the session's machine is disconnected.

## Investigate this links

Use `investigate_link` to offer a follow-up instead of starting it immediately:

```json
{"problem":"The sidebar sometimes shows archived sessions after a refresh.","project":"/absolute/project/path","parent_session_id":"ocm_492cde6e-4332-487c-883d-51bba224dba8","platform":"opencode","model":"openai/gpt-5.3-codex","intent":"Offer to investigate stale sidebar results"}
```

Paste the returned `markdown` into the reply and keep the link relative. It
opens a new conversation draft in the selected project, with the problem ready
to edit or send. The tool stores the prompt in the draft, not in the URL.
Neither creating nor opening the link launches an agent or creates a worktree.
Sending the prompt starts the session through the usual composer flow. If more
than one machine has the project directory, specify `remote_id` (`local` for
the dashboard machine) or use a compound `platform` ID. Reopening the link uses
the same conversation ID and the latest saved target, not the original presets.
If the browser has a different cached prompt or settings, choose which version
to keep before opening the composer.
Pass the current `platform` or connection ID and
`model` (`provider/model`) to prefill the composer. Both presets are optional
and the user can change them before sending.

Use the calling session's ID for `parent_session_id`. When the transport
supplies caller context, a native ID is also accepted and must resolve to that
caller. Other clients must use an Ocman session ID. Ocman saves the verified
parent separately from editable draft settings and records it as the new
session's `creator` before first prompt delivery. This is lineage only; it
does not inherit the parent's permissions or create a native subagent.

```mermaid
flowchart LR
    Agent -->|investigate_link| Tool[Session lifecycle]
    Tool -->|validate project and parent, save draft| Draft[Conversation draft]
    Tool -->|relative link with draft ID| User
    User -->|open link| Resolve[Load saved draft]
    Draft -->|latest target and prompt| Resolve
    Resolve --> Composer
    Composer -->|user sends prompt| Session[New session with creator lineage]
```

## Embedding generated assets

Use `embed_file` to show screenshots, diagrams, and other generated files
in the same reply when the user asks to see them. Absolute paths on the
session host can be embedded from outside the checkout, including `/tmp` and
macOS `/private/tmp`. The
dashboard cannot open raw host paths such as `/tmp/screenshot.png` or
`file://` URLs. Use Explorer links for files the user should inspect in the
checkout. Publish an artifact when the user needs a durable copy or cleanup
will delete the source file.

1. The agent writes the file to disk as usual.
2. It calls `embed_file` with the absolute `path`.
3. Ocman returns a domain-free URL under `/api/file/{token}` plus a `markdown`
   snippet, which the agent pastes verbatim into its reply.
4. The ocman UI renders that markdown: images and SVGs appear inline in
   the conversation, videos (MP4, M4V, WebM, MOV, OGV) play in an inline
   player, STL files offer an interactive 3D preview, and other types become
   a link the browser opens or downloads.

The token hides the file name, so a video embed is image markdown whose
title is the video MIME type, for example
`![demo](/api/file/{token} "video/mp4")`. The UI plays an image embed with a
`video/*` title from the dashboard's own origin; other sources stay links.
An STL embed is a file link marked with the `model/stl` title. The dashboard
shows **Preview 3D** beside that link and loads the viewer only after a click.
The file link remains available to open or download the original model.
The file server answers HTTP range requests, also through a remote owner's
published-resource proxy, so the player can seek.

The token carries the absolute path and an expiry six to seven days out,
both covered by an HMAC signed with a key persisted in `state.db`. Links
survive restarts, while a hand-crafted, altered or expired token is rejected
with `403`. Transcripts keep the original URL, so when the ocman UI renders
an embed whose URL has expired, or expires within a day, it asks
`POST /api/files/refresh` for a fresh URL to the same file. Copies of the URL
outside ocman, such as exported or pasted transcripts, stop working on their
own. URLs minted before expiries existed are refreshed the same way but are
no longer served directly. The endpoint sits behind the
normal dashboard auth guard, and responses carry `nosniff` plus a
`Content-Security-Policy: sandbox` header so an SVG or HTML asset opened
as a top-level document cannot run script.

MCP callers are local and already run as your user, so the tool does not
restrict which paths may be embedded. An agent that can call it can read
those files directly anyway.

## Bundled skills

Ocman bundles the `ocman-routines`, `ocman-sessions`,
`ocman-inbox`, and `ocman-artifacts` skills. When Ocman prepares an enabled
platform, it makes the same catalog available through that platform's native
skill discovery:

- **OpenCode:** the connection's config directory.
- **Claude Code:** Ocman's plugin, loaded by the managed wrapper.
- **Codex:** the connection's `CODEX_HOME`.
- **Antigravity:** Ocman's private execution config directory.
- **Grok:** your Grok home, `GROK_HOME` or `~/.grok`.
- **Junie:** your Junie home, `JUNIE_HOME` or `~/.junie`.
- **Kiro:** your Kiro home, `KIRO_HOME` or `~/.kiro`.
- **GitHub Copilot:** your Copilot home, `COPILOT_HOME` or `~/.copilot`.

The catalog lives in `internal/mcpskills/skills/`. Repository-only agent
guidance belongs in `.agents/` and isn't shipped to these runtimes.

If a migrated connection uses OpenCode's shared background service, Ocman
doesn't write to or restart that service. If the skills aren't already
available, copy the five skill directories from the catalog into `skills/`
under the service's active OpenCode config directory on the owning machine.
