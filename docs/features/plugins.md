---
title: Plugins
weight: 18
---

Ocman runs native plugin executables on the machine where they are installed.
The supported capabilities are `action.v1`, which adds commands to the command
palette and returns results rendered by ocman, `conversation.v1`, which lets
a chat provider start an ocman session and receive its completed reply,
`session.v1`, which lets a plugin run a turn in a session it starts in its one
approved project and receive that session's completed turns, and
`pane.v1`, which adds a read-only project tree to the session sidebar,
`page.v1`, which adds typed project workspaces to navigation, `ui.v1`,
which lets a plugin on the hub machine ship its own React interface built from
ocman components, and `tool.v1`, which lets agents call a plugin's declared
tools through ocman's MCP endpoint ([plugin agent tools](../plugin-agent-tools/)). Manage
installations in **Settings → Plugins**, selecting the plugin owner before making
changes.

Plugins has its own Settings category. Select a host, search by plugin name or ID,
and filter by enabled, disabled or needs-attention status. The compact list shows
20 plugins per page. Discovery failures are grouped in an expandable notice.

Plugin icons appear in the list and drawer header, with a puzzle fallback when
an icon is absent or unavailable. The drawer's **Enabled** toggle disables a
plugin immediately. It also re-enables an unchanged plugin immediately if all
requested grants are still approved. Otherwise, it opens an approval dialog
without leaving the current tab.
Plugins that were already disabled before the upgrade may need one more review.
**View logs** opens diagnostics directly from any tab.

Open a plugin to manage it in a detail drawer. **Settings** contains its editable
configuration, **Permissions** lists requested and current grants and contains
enable/disable controls, and **Diagnostics** contains retry/restart controls,
recent stderr and expandable technical metadata. Diagnostics loads the bounded
stderr log automatically and offers refresh and copy controls. A failed refresh
keeps the last successful log visible. The drawer names the owning host. Unsaved
configuration edits require confirmation before closing the drawer or switching tabs, including
Back/Forward changes to the selected plugin, host or detail tab. Declining a
history transition restores the original URL and keeps the draft mounted. Secrets remain
write-only. Search, filters, pagination, host, selected plugin and detail tab are
stored in the URL, without configuration values or secrets.

After a plugin upgrade, configuration forms submit only settings declared by the
current plugin version. Removed settings and values that became write-only
secrets are not resubmitted as public values. Stored secrets are not reset by
this filtering; a secret changes only through its declared write-only control.

## Plugin workspaces

Plugins may set an optional navigation icon, either a built-in Bootstrap icon
name or a plugin-served monochrome SVG. Icons inherit the navigation color in
light, dark and active states. No icon means the existing puzzle symbol. Unknown
names, missing images and rejected SVGs also use puzzle. Icons require no extra
grant or capability approval and do not enable executable UI.

For example, a document index can select `journal-text`, while an equipment
maintenance workspace can embed `assets/wrench.svg`. Authoring examples and the
64 KiB safe-SVG contract are in the
[Go SDK guide](https://github.com/ocman/ocman/blob/main/sdk/plugin/README.md#optional-navigation-icons).

For supported fields, lists, detail pages, validation hooks and a runnable
example, see the [plugin contribution guide](../plugin-contributions/).

Enabled owner-scoped plugins can declare `page.v1` workspaces. After approval of
`page.project`, each plugin appears once in the main navigation and the phone's More
menu. Multiple declared root pages become tabs inside that plugin's page.
The route records the owner, plugin and page identity. The homepage lists
saved configurations for that owner's known projects. Open a configuration to
edit it, or use **New configuration** and the app's searchable project picker.
Disconnected owners fail visibly;
requests never fall back to a different machine.

The host renders bounded typed forms and read-only result trees, not plugin HTML,
JavaScript or styles. Plugins own validation and private storage. Save calls are
not automatically retried. Plugins should use revisions to refuse stale writes
and must omit stored passwords from read/save responses. A blank password can
mean unchanged only when the plugin explicitly implements that behavior.

Editors use the available page width. Named list entries can be collapsed.
Plugins can declare `projects` fields for adding multiple code projects with
the same project picker. Choices are restricted to the plugin's owner; existing
unavailable paths stay visible until you explicitly remove them. Project paths
are stored internally, but you do not need to type them.

A `select` field can draw its choices from a sibling list. Pentest uses this for
**Target to scan**, rather than requiring an exact target name to be typed.
Each target is an independent website or environment with its own accounts,
code projects and limits. Switching the target requires saving before using the
scan controls or viewing its results.

Project actions remain grant checked and use the existing confirmation dialog.
A workspace cannot bypass engagement consent or run a command through a form.

Reads refresh in the background, polling stops while a save is outstanding, and
a cancelled or late read cannot replace the saved document. In the phone's More
sheet a page link replaces the overlay's history entry, so the back gesture
returns to the page you came from instead of unwinding a second entry.

### Navigation badges

A plugin can request `nav.badge` to show a red dot or notification count on its
existing link in the sidebar and the phone's More menu. A badge belongs to one
plugin installation. The same plugin on another machine can show a different
badge. Opening the link does not clear it.

```mermaid
flowchart LR
    Plugin[Plugin serve backend] -->|Badge event| Owner[Owner process supervisor]
    Browser[Desktop or phone navigation] -->|Read by owner| Hub[Ocman hub]
    Hub -->|Local read or authenticated RPC| Owner
    Hub -->|Local badge revision over app events| Browser
```

- The backend publishes the badge without mounting a plugin page or UI bundle.
  It sends a dot, an absolute count, or a clear event. It sends no text or
  meeting data.
- The owner keeps the badge in memory for that process. Disable, grant
  revocation, or process restart clears it. A new process must publish again.
- Navigation rereads hub-local badges when the app event stream reports a new
  revision. If those signals stop, navigation returns to polling. Remote badges
  still check for updates every few seconds while active. Navigation hides the
  badge when its owner cannot be reached. Remote badges work for declarative
  plugin links; in-app UI remains hub-local.

See the [Go SDK badge contract](https://github.com/ocman/ocman/blob/main/sdk/plugin/README.md#navigation-badges)
for the backend API and recorder integration notes.

### Toast notices

A plugin can request `notice.toast` to show persistent toasts on every ocman
page, such as a meeting recorder's "Recording" notice with a **Stop recording**
button. The toast stays until the plugin clears it.

```mermaid
flowchart LR
    Plugin[Plugin serve backend] -->|Notice snapshot| Owner[Owner process supervisor]
    Browser[Toasts on every page] -->|Read by owner| Hub[Ocman hub]
    Hub -->|Local read or authenticated RPC| Owner
    Browser -->|Toast button| Broker[Action broker]
    Browser -->|View| App[Plugin app]
```

- The backend publishes the full set of active notices: a tone, a short
  plain-text title, an optional description and start time, and up to two
  buttons. Ocman renders the text as text and shows elapsed time from the start.
- Action buttons can only run actions the plugin already declared. Ocman shows the
  declared label and runs the action through the action broker, including any
  confirmation. Notices cannot supply links. If the notice's plugin has an
  available in-app UI on the hub, Ocman adds a **View** link to its app.
- A notice with `placement: "header"` becomes a persistent pill at the right of
  the app header instead of a toast. It cannot be dismissed, so it survives
  while the plugin keeps publishing it. Clicking it opens the plugin's
  `HeaderPopover` export from its in-app UI, or a summary with its actions.
  Resting the pointer on the pill opens the summary too. It opens a
  `HeaderPopover` only if the plugin opted in.
- A header notice can also declare a `shortcut`, which works like clicking its
  pill on every page. It needs Alt and appears in the keyboard shortcuts dialog.
  Ocman's own shortcuts take precedence, and remote owners cannot declare one.
- The owner keeps notices in memory for that process. Disable, grant
  revocation or process restart clears them.
- The browser checks every few seconds and hides an owner's notices while the
  owner cannot be reached. Dismissing a toast hides it in that browser until
  the plugin clears or replaces that notice. Notices from remote owners show
  text only, because their actions would run on the hub.

See the [Go SDK notice contract](https://github.com/ocman/ocman/blob/main/sdk/plugin/README.md#toast-notices)
for the backend API.

### Microphone use

Plugins can tell each other that they are using a microphone. For example, a
meeting recorder that starts on microphone activity can ignore a voice plugin
that listens in the browser.

- `microphone.claim` lets a plugin say that it is using a microphone, and whether
  that is in a browser tab or in its own process.
- `microphone.read` lets a plugin see which other plugins on the same machine
  are using one.

While a plugin says it is using a microphone, its button in the header shows
a dot and gets an animated border in the colors of the ocman logo. The border does not move when
your system is set to reduce motion. Opening the button also says **Microphone in
use**.

Ocman only passes this on. It does not open or block a microphone, and it never
receives audio through this capability. A claim ends when the plugin releases
it, stops or is disabled, or after 30 seconds without renewal.

See the [Go SDK microphone contract](https://github.com/ocman/ocman/blob/main/sdk/plugin/README.md#microphone-use)
for the backend API.

## In-app plugin UI

`page.v1` and `pane.v1` are the declarative tier: the plugin returns typed data
and ocman renders it, on every owner, without plugin JavaScript. When a plugin
needs its own workflow, it can instead ship in-app UI with `ui.v1`. See
[ADR 0009](https://github.com/ocman/ocman/blob/main/docs/adr/0009-let-plugins-ship-in-app-react-ui.md)
for the decision and its trade-offs.

A UI plugin declares the `ui` capability, requests the `ui.app` grant and
declares an `index` bundle with its SHA-256 checksum and the `@ocman/plugin-ui`
version range it was built for. After approval, the plugin appears in the main
navigation and its `Index` component owns `/plugins/<plugin-id>/*`. It routes
with nested relative `<Routes>` and uses ocman's own buttons, tables, drawers,
tabs, pickers and pills from `@ocman/plugin-ui`, so it matches the rest of the
app. Data comes from plugin-defined `ui.v1` calls. Actions still run through
ocman's action dialog with its confirmations, notices and downloads. A plugin can
also open a new conversation draft in one of your projects, with a title and a
prompt in the composer. Nothing runs until you review the prompt and send it,
and you can edit or discard the draft like any other. A path whose
first segment names one of the plugin's declared pages still opens that page.

**Approving `ui.app` lets the plugin run UI code with your ocman session.** Its
interface can do anything you can do in ocman. Approval shows this disclosure
and the bundle checksum. A rebuilt bundle changes the declaration and needs
approval again. In this release the interface loads only for plugins running on
the hub machine. A plugin on a remote owner keeps its declarative pages and panes,
and its interface is not loaded. If a plugin was built for an incompatible
`@ocman/plugin-ui` version, ocman shows the required and provided versions
instead of loading it. A failing interface is contained in that plugin's page and
offers **Try again**.

The bundled `catalog` example is a working in-app UI with a native table,
nested detail routes, a status mutation and a confirmed action. Its data is
synthetic. Build and install it with `make install-plugin PLUGIN=catalog`, which
also builds its UI (requires pnpm). See the
[contribution guide](../plugin-contributions/#in-app-ui-with-uiv1) for authoring.

## Trust and installation

Plugins can associate a private-workspace session with a code project instead
of displaying its temporary source directory as a separate project. This requires
the plugin to send `associatedProjectId` using session protocol 1.6 and have the
`session.associate` grant. It changes grouping only, not the session's working
directory or file permissions. Associations survive removal of the source copy
and host restarts. Older sessions without that metadata can be grouped with the
dashboard's project merge action; ocman does not guess their project from files.

Plugins can request `session.source` to run a read-only inspection of prepared
files in their private workspace. The host allows the session to read only the
files present at admission, with no shell, writes, network tools or delegation.
For example, one session can index supplied documentation or inspect dependency
manifests and return several results. This separate grant does not give ordinary
tool-disabled workspace sessions filesystem access. Plugins remain responsible
for preparing and retaining their source; see the
[SDK protocol](https://github.com/ocman/ocman/blob/main/sdk/protocol/README.md#read-only-prepared-source-minor-4).

**Plugins are trusted native code, including during discovery.** Rescanning runs
each candidate's `describe` command before you enable it. Only install code you
trust to run with the ocman user's operating-system access. Grants limit the
context ocman sends through its action broker; they do not restrict a plugin's
filesystem or network access. Checksums detect changes, not publisher identity.
There is no sandbox or signature verification.

### Install from a repository

Open **Settings → Plugins**, select the host and click **Install plugin**. Enter
`owner/name` for a GitHub repository, or any `https` repository URL. The
repository needs an [`ocman-plugin.yaml`](../plugin-contributions/#publish-a-plugin)
in its root.

```mermaid
flowchart TD
    URL[Repository URL] --> Release{Usable latest<br/>GitHub release?}
    Release -->|yes| Review[Review version,<br/>grants and method]
    Release -->|no| Clone[Plan a source build]
    Clone --> Review
    Review -->|confirm| Get[Download and verify,<br/>or run the build]
    Get --> Check[Compare the executable<br/>with its manifest]
    Check --> Place[Place it in the<br/>plugin directory]
```

- Ocman first shows the version, commit, requested grants and how it will get the
  executable. Nothing from the repository runs until you confirm. If the
  repository changes in between, ocman asks you to check it again.
- A release is used when it has an executable for the host and a matching entry
  in `checksums.txt`. Otherwise ocman clones the release, or the default branch
  when there is no release, and runs the manifest's build command. The review
  shows the reason and the command. The build tools must be installed on that host.
- A failed checksum or an invalid `checksums.txt` stops the installation. So does
  a GitHub outage or rate limit; none is treated as a missing release.
- You can close the window while it runs. Settings reports the result when you
  come back, including why an installation failed.
- Private repositories, and hosts other than GitHub, are always built from source
  using that machine's git credentials. Do not put a token in the URL.
- A new plugin starts disabled. Review and enable it as described below.

The selected host does the download or build itself, so a remote gets an
executable for its own platform.

### Build from a local checkout

To rebuild a plugin you are developing, enter the path of its checkout instead of
a repository, such as `~/src/ocman-plugin-notes`. The path is on the selected
host, must be inside a Git checkout, and must contain an `ocman-plugin.yaml` with
a `build` command.

- Ocman runs the build command in that directory, so uncommitted changes are
  included and shown as `-modified` in the version. It never fetches, pulls or
  cleans the checkout.
- If the build succeeds without changing its output, ocman uses the existing file
  and says so in the build output.
- The plugin's details then always offer **Rebuild**, which reviews and builds the
  checkout as it is now. **Update available** appears when its commit changes, not
  for uncommitted edits.
- The review covers the commit, the manifest and whether there are uncommitted
  changes. Edits made between the review and the build are built too.
- This also links a plugin you installed by hand: the build replaces its
  executable and keeps its settings.

### Update and uninstall

Settings shows **Update available** when a plugin's repository has a newer
release, even at the commit you already have, or a newer commit if it has no
releases. Opening the page asks each
repository at most once an hour; **Check for updates** asks again immediately.
Ocman never updates a plugin on its own.

Confirming an update approves the new code, including its in-app interface. An
enabled plugin restarts with its current grants, and a grant you revoked stays
revoked. It is disabled for review instead if the new version requests another
grant, changes its execution scope or needs a setting you have not filled in. If
it does not start, ocman restores the previous executable, settings and
approval. It cannot undo changes the new version made to its own data. A plugin
that was disabled stays disabled, and you review the new version when you enable
it.

To get updates for a plugin you installed by hand, install it once from its
repository or a local checkout. This replaces the executable and keeps its settings.

**Uninstall**, under **Permissions**, deletes a disabled plugin's executable and
keeps its settings and data. If the executable was replaced since the last scan,
click **Rescan plugins** first; ocman does not delete or update a file it has not
scanned.

**Delete plugin**, under **Permissions**, removes the executable, configuration,
secrets, grants, and private data from the selected host after confirmation. It
also stops a running plugin. If the executable is already missing, the same
action clears the remaining registration and data.

### Install by hand

Put a regular executable named `ocman-plugin-<name>` directly under
`~/.local/share/ocman/plugins`. Set `OCMAN_PLUGIN_DIR` on the owning ocman process
to use another directory. Hidden files, symlinks, subdirectories, nested files,
and files without executable permission are ignored.

Build the bundled plugins from an ocman checkout with one target, which creates
the directory, builds reproducibly and prints the checksum you are about to
approve:

```sh
make install-plugin PLUGIN=slack      # or PLUGIN=beads / workspaces / fixture / catalog
make install-plugin PLUGIN=slack PLUGIN_DIR=/custom/plugins
```

Set `PLUGIN_DIR` to match `OCMAN_PLUGIN_DIR` if the owning ocman process uses a
directory override.

Ocman scans at startup. Click **Rescan plugins** after installing, replacing, or
removing an executable; there is no filesystem watcher. A rescan does not stop a
running plugin whose executable changed or could not be checked. When it finds a
new version, the plugin shows **New version ready to install** and the old one
keeps running. Open the plugin and click **Install new version** to review the
version and checksum and restart into it. Grants carry over as for an
[update](#update-and-uninstall), but ocman cannot restore the version you
replaced if the new one does not start. Until you install it, the plugin cannot
restart or save settings. Restarting ocman first loses the old version's
approval, and you review the new one when you enable it.

A rescan does stop a plugin whose executable is gone or whose ID conflicts.

New registrations start
disabled. Review the ID, version, SHA-256 checksum, capabilities, execution scope,
and requested grants. Configure required settings, then click **Enable** and
**Approve grants and enable**. Enablement requires approval of all requested
grants, including an explicit empty set when none are requested.
Approval is bound to the reviewed executable and declaration. If another rescan
changes them before approval, refresh the catalog and review the new registration.

Changed code or declarations need your approval before the plugin starts with
them: confirm the new version of a running plugin, or enable a stopped one again.
The rescan itself already runs the new file's `describe` command, so only put
files you trust in the plugin directory. Duplicate plugin IDs conflict and
disable all matching candidates. An executable path cannot change its registered
plugin ID. Fix the installation and rescan before approving it again.

## Configuration and secrets

**Configure** renders declared string, boolean, number, integer, and string-enum
settings. The host rejects unknown fields, wrong types, and missing required
values. Public values are replaced when saved and declared defaults are applied.
Secret inputs are write-only strings: omitting a secret preserves it, while an
empty string clears an optional secret. Reads show only whether it is configured.

Missing required settings and declared type or enum errors appear beside the
affected field with a red border. Ocman focuses the first invalid field and
blocks Save until those errors are fixed. Clicking **Enable** with invalid saved
settings opens configuration instead of starting a process. Save the corrected
configuration before enabling. A blank secret input keeps an already configured
secret and is not an error. These checks cannot verify a password's correctness
or constraints that the plugin has not declared.

Configuration and health belong to the installation's owner. Public settings live
in its `state.db`. Beside that database, ocman stores private plugin files under
`plugin-data/<id>/`, such as `plugin-data/org.example.notes/`, and secret snapshots under
`plugin-secrets/<sha256(id)>/`. Directories use mode `0700`; secret files use `0600`.
These are permission-protected files, not an encrypted secret vault. Historical
snapshots remain for rollback and diagnostic redaction.

Serve processes receive effective configuration, including secrets, as one JSON
object followed by a newline on inherited file descriptor 3. Read and close it
before emitting the serve hello. Configuration is absent from arguments and
environment variables; describe has no configuration descriptor. No repository
path, inherited ocman credentials, or secret-store path is supplied.

A plugin that declares `wantsCatalog` together with its required non-secret
`project` setting additionally receives a read-only
`{agents, models, defaultAgent, defaultModel}` snapshot of that directory's
composer catalog under the reserved `catalog` member, read from the local
platform instance at launch. An unreachable instance omits the member; the
catalog is launch configuration and never blocks startup. Go plugins read it
with `plugin.ReadConfiguration`.

Saving configuration for a ready, enabled plugin restarts it and waits for its
handshake. Failure restores the last working public and secret snapshots and
restarts the previous configuration, even if the HTTP request was cancelled.
If ocman exits before activation finishes, startup restores the last working
checkpoint before launching enabled plugins. Saved edits to disabled plugins remain.
Check **Refresh health** after a failed save. An enabled unhealthy plugin must be
disabled before repairing its configuration, then enabled again. Disabled plugins
can be configured without starting a serve process.

While saving, the configuration form shows **Saving configuration…** and blocks
duplicate submissions. A server-rejected or unconfirmed save keeps the form open with
an error beside Save, clears submitted secrets, and reloads saved values. A failed
health refresh keeps the last loaded plugin details and save outcome visible;
use **Refresh health** to retry. **Configuration saved.** appears only after the
owner acknowledges the save.

## Process contract and lifecycle

An executable accepts one argument, `describe` or `serve`. Stdout is strictly
UTF-8 newline-delimited JSON, one object per line; diagnostics go to stderr.
Each launch receives a fresh `OCMAN_PLUGIN_TOKEN`, which the first `hello` must
echo. Never log or persist it. The remaining environment is
`PATH=/usr/bin:/bin` and `LANG=C.UTF-8`; package runtime dependencies accordingly.

- `describe` runs in `/` with stdin at EOF, emits one token-bound hello containing
  the description, and exits successfully within fifteen seconds.
- `serve` runs in the plugin's private data directory. It reads configuration,
  emits the same approved description in a token-bound hello, then waits for the
  host's hello acknowledgment before handling calls. Readiness has a fifteen-second
  deadline.
- The description includes a reverse-domain ID, release version, process version,
  capability versions, execution scope, concurrency, grants, settings, and actions.
  Process major versions must match; the lower minor is selected. Capabilities
  negotiate independently. Unknown or incompatible capabilities are omitted.
- General calls have an ID, stable operation ID, capability/version, method,
  deadline, and parameters. They produce zero or more ordered chunks and exactly
  one result. `action.v1` permits only the terminal result, without chunks.

The server keeps one supervised serve process per enabled local registration and
rechecks its approved checksum before launch. Disable, removal, or conflict stops
it. Crashes and protocol failures settle callers without replaying their calls.
Restart delays start at 100 ms and double to a five-second cap, with at most five
automatic restarts per supervised lifetime. A successful handshake does not reset
that budget. Exhaustion leaves durable unhealthy state across ocman restarts;
**Retry**, **Restart**, or explicit enablement resets it.

Calls respect advertised concurrency, at most 256. Deadlines or cancellation send
a cancel frame; a plugin that fails to finish within the three-second cancellation
grace is terminated. Shutdown sends a shutdown frame, allows three seconds to exit,
then kills and reaps the process group. Frames are limited to 1 MiB, general call
output to 8 MiB, and chunk/event queues are bounded. Invalid framing, stream
ordering, or slow-consumer overflow terminates the process.

The [wire contract](https://github.com/ocman/ocman/blob/main/sdk/protocol/README.md)
defines exact frames, validation rules, error categories, and HTTP endpoints.

## Authoring action.v1

Advertise capability `{"name":"action","version":{"major":1,"minor":0}}`
and declare actions in the description. For example:

```json
{
  "id": "report",
  "label": "Create report",
  "placement": "session",
  "requiredGrants": ["context.session"],
  "surfaces": ["command-palette"],
  "confirmation": "Create a report for this session?"
}
```

Also include `context.session` in the plugin's `requestedGrants`. Placements are
`global`, `project`, and `session`; `command-palette` is the only current surface.
Each invocation uses method `invoke` with parameters such as:

```json
{"actionId":"report","context":{"sessionId":"ses-1"}}
```

There are no arbitrary action parameters. The broker sends only context covered
by both the action's required grants and current user approvals:

| Grant | Supplied context |
| --- | --- |
| `context.owner` | Opaque owner ID |
| `context.project` | Opaque project ID, never a directory |
| `context.project.path` | Project directory, resolved host-side from the project ID at dispatch to the project root (sibling worktrees resolve to the main checkout); project placement only, omitted when unknown or ambiguous |
| `context.session` | Opaque session ID |
| `context.route` | Core route name without parameters or query strings |
| `context.selection` | Up to 100 project/session references, never selected text |

These references provide no API access to transcripts, credentials, databases,
or filesystem paths. The host handles confirmation before dispatch. The plugin
receives a maximum 30-second deadline and must honor cancellation.

Return `{"results":[...]}` with 1–16 typed items, at most 1 MiB total:

```json
{"results":[{"kind":"notice","text":"Report ready"}]}
```

Other result kinds are HTTP(S) `link`, base64 `artifact`, static core `navigation`,
and `refresh` hints. The host renders text, validates URLs and targets, and
replaces artifact bytes with authorized download handles. HTML, JavaScript,
arbitrary routes, filesystem download paths, and unknown result fields are rejected.
Failures return a safe error category rather than diagnostic text.

Keep the same operation ID across confirmation and retries. The owner deduplicates
concurrent calls and commits a receipt before dispatch. Reusing an ID with changed
input conflicts; after a host restart, a prior receipt also conflicts instead of
repeating an uncertain side effect. Results are memory-only; artifacts persist
(0600) in the plugin's private data directory, so a download handle survives a host
restart until permanent deletion. Both reads recheck grants. Never automatically retry a failed action with a new
operation ID.

## Authoring conversation.v1

Advertise capability `{"name":"conversation","version":{"major":1,"minor":0}}`.
A conversation plugin must use execution scope `owner`, request the
`conversation.session` grant, and declare a required, non-secret `project`
setting. Ocman refuses a declaration missing any of the three, so the project you
approve in **Configure** is always the one project the plugin can reach.

The capability has exactly two moves. Inbound, the plugin emits an unsolicited
`message` event:

```json
{"type":"event","event":{"capability":"conversation","name":"message",
 "data":{"accountId":"T0WORKSPACE","threadId":"C123:1700000000.000100",
         "eventId":"Ev0A1B2C3","text":"ship it"}}}
```

`accountId` (the provider workspace) and `threadId` (the conversation) are
opaque identities ocman only compares and echoes back. An optional `project`
field is a claim, denied unless it matches the configured project; the directory
actually used always comes from configuration. Ocman keeps one managed session
per `(plugin, account, thread)` and remembers it in its own database, so every
later message in the thread continues the same session — across a restart of
ocman or of the plugin — and two workspaces that reuse a thread identity stay
isolated.

`eventId` must identify the *event*, not the delivery attempt, so that a
provider redelivering the same event repeats it. Ocman drops a repeat: a
duplicate delivery never creates a second session or a second prompt. A mention
that arrives while the session is still working is queued and sent when the turn
finishes, in arrival order — it does not interrupt the running turn.

Outbound, ocman calls method `reply` on the same capability when the session's
turn completes:

```json
{"accountId":"T0WORKSPACE","threadId":"C123:1700000000.000100","text":"Shipped."}
```

Replies are plain text in v1: only the newest assistant message's text parts,
capped at 64 KiB. Reasoning, tool, and file parts are excluded. The call carries
a 30-second deadline and a stable operation ID. Return `{}` on success.

### Reply delivery

A completed reply is durable work, not a best-effort call. Ocman writes it to a
delivery outbox before contacting the plugin, so a disconnect, a plugin crash or
a restart of ocman retries the reply instead of losing it. Each delivery has an
immutable id that doubles as its sequence number and is passed to the plugin as
the call's `operationId`.

Idle and terminal-change events record replies immediately. A startup scan and
five-minute recovery scan catch missed events. Before loading a transcript,
ocman checks the session lifecycle and durable receipt to skip replies already
recorded in the outbox.

Both plugin outboxes check pending deliveries on startup, wake on new work
and plugin state changes, and use the persisted retry time of the next
eligible delivery. A one-minute sweep catches missed wake signals. It is
separate from the five-minute scan for missed session events.

- **Ordering.** Replies for one conversation are delivered strictly in
  sequence, one at a time: a later reply never overtakes an earlier one. Every
  conversation is its own ordering group, so one failing thread never holds up
  another's replies.
- **Duplicate guarantee.** Delivery is **at-least-once**. The acknowledgment
  happens after the call returns, so a crash in that window replays the same
  delivery with the *same* `operationId`. A provider adapter is expected to
  recognize a repeat and not post a second visible message. A repeated idle
  edge for the same completed turn, by contrast, never produces a second
  delivery: that is deduplicated durably on the host side.
- **Retries.** Failures retry with exponential backoff from 5 seconds to a
  5-minute ceiling. Provider-specific cooldowns (Slack's `Retry-After`) are
  absorbed inside the plugin, which knows its provider's limits.
- **Dead letters.** After 6 failed attempts a delivery stops retrying and waits
  for a decision under **Settings → Plugins → Reply delivery**: *Retry
  delivery* puts it back at the head of its conversation, *Discard reply* drops
  it and lets the conversation continue. Its own conversation stays paused until
  then, rather than delivering out of order.
- **Backpressure.** The backlog is capped per plugin (500 undelivered replies,
  8 MiB of reply text). At either cap ocman stops accepting *new* conversation
  messages — visibly, in the same panel — instead of dropping replies it already
  owes. A message refused this way is not marked as seen, so the provider's
  redelivery is accepted once the backlog drains.

Retry and discard are privileged, localhost-only controls, like every other
plugin mutation.

A revoked grant, a disabled plugin, or an unresolvable project denies both
directions, and denials never reach the provider. A denial that arrives while a
reply is already owed pauses that reply rather than failing it: the delivery
stays queued, unattempted, and keeps its full retry budget, so disabling a
connector for an afternoon does not turn every owed reply into a dead letter.
Re-enabling it, or restoring the grant, delivers exactly the replies that were
owed — nothing that was denied in between is replayed, because nothing was
attempted. Mappings, queued replies and private data are never deleted by a
denial.

### Attention notices

A thread only ever sees completed answers, so without help a session blocked on
a permission prompt looks exactly like one that is still thinking. Ocman posts a
short notice into the thread when its session cannot proceed on its own, or when
a turn ends somewhere other than an answer:

| Notice | When |
|---|---|
| Needs a permission decision | A permission prompt has been left for you — either auto-approve is off for the session, or it declined to approve |
| Waiting on an answer | The agent asked a question, which is never auto-answered |
| Ended with an error | The last turn failed |
| Could not be delivered | A message was accepted from the provider but no session could be reached for it |

Four things are worth knowing about them.

**Decisions still happen in ocman.** A notice is a pointer, never a prompt: it
carries a sentence and a link, and there is no way to approve, deny or answer
anything from the thread. Permission provenance and the auto-approve rules are
untouched — a thread cannot become a second approval channel.

**They follow the auto-approve decision, not the prompt.** A permission the
judge approves by itself produces no notice at all. Notices only appear once
ocman has established that a prompt is genuinely yours to answer, so a session
with auto-approve on stays quiet through the work it can do unattended.

**They carry no session content.** A notice never includes the permission text,
the command, the patterns, the tool metadata, the error message or any part of
the transcript — a provider thread is usually a wider audience than the
session's own operator. To see what is being asked, follow the link.

**They resolve, they are not retracted.** Nothing posted into a thread is ever
edited or deleted. A notice is resolved by what follows it: answer the prompt in
ocman, the turn continues, and the completed reply lands underneath. Each notice
is keyed on the prompt's own request id, so re-observing the same prompt — after
a stream reconnect, a replayed notification, or an ocman restart — adds nothing.
A second, different prompt in the same session is a new notice.

### Linking back: set a public base URL

Every notice links to the session it is about. Ocman builds that link from
`--public-base-url` / `OCMAN_PUBLIC_BASE_URL` (see
[Configuration](../../configuration/)). **Set it before pointing a conversation
plugin at a provider.** Without it ocman falls back to its own listen address,
which is normally `http://localhost:8228` — fine for you on this machine, and
useless to anyone else reading the thread.

Use the address a reader's browser would use: your Tailscale or reverse-proxy
hostname, for example `OCMAN_PUBLIC_BASE_URL=https://ocman.example.ts.net`. A
base URL with a subpath works too. Ocman does not publish anything at that
address on your behalf — the value only shapes the links it writes.

## Authoring session.v1

With [session 1.9](https://github.com/ocman/ocman/blob/main/sdk/protocol/README.md#plugin-owned-child-runs-minor-9), a plugin can attach a delegated private workspace run beneath its own coordinator. The host checks the parent run receipt and requires the same platform connection and workspace directory. A child uses its own explicitly restricted tools and never inherits the parent's permissions.

### Branches, permissions and run control

With [session 1.10](https://github.com/ocman/ocman/blob/main/sdk/protocol/README.md#managed-project-runs-minor-10),
a plugin can manage coding sessions in your projects. Review these grants before
you approve them:

- `session.worktree` runs sessions on a branch in an ocman worktree.
- `session.rules` lets the plugin choose what its sessions may do without asking,
  including running commands and editing files.
- `session.control` shows the plugin the state of its own sessions and lets it
  stop them.
- `session.permissions` lets the plugin read and answer permission prompts in its
  own sessions, once at a time. It cannot grant a standing approval. It also
  requires `session.control`.

None of them reaches sessions the plugin did not start.

### Streaming integration for `ocman-plugin-im`

Advertise `StreamingSessionCapability` (session 1.8) and use the Go SDK's
`StreamingSessionHandler` for both `partial` and `completed`. Set `Stream: true`
on each `SessionRunParams` or `SessionSendParams` that should receive previews.
Without that flag the turn is completed-only, even on session 1.8. Continue to
support `completed` on its own. It is the only delivery on older hosts and
may be the first event after a reconnect. The
[wire contract](https://github.com/ocman/ocman/blob/main/sdk/protocol/README.md#assistant-previews-minor-8)
defines preview limits and identity.

With `ActivitySessionCapability` (session 1.13) and `ActivitySessionHandler`, those
requests also report each tool call: the tool's name, whether it is running, done or
failed, and the line the agent wrote about it. Commands, file paths and other
arguments are left out, unless the agent mentions them in that line. Tool output
is never sent.

Keep the session-to-thread mapping in the connector. Route previews by
`sessionId`, replace rather than append text, and keep the displayed reply
provisional until a completion arrives. A callback can race the `run` result,
so never route an unknown session by guessing its thread. On completion,
replace the provisional text or post the final answer if there was no preview.
Keep deduplication by the durable completion operation ID. Throttling, display
updates and cleanup on disconnect belong in the connector. To cancel an active
turn, use `abort` from session 1.10.

### Completed turns and run admission

The session 1.1 extension supports project-scoped model work without a required
global project setting. Declare `ProjectSessionCapability` and request both
`session.run` and `session.project`. The latter explicitly permits runs in this
owner's registered projects. Supply an opaque `projectId`; only the executing
owner resolves it, and unknown or remote-only projects fail closed. Empty model
and agent selections use ocman's defaults and existing provider authentication.
Plugins need no separate provider keys.

Set `noTools: true` for model-only prompts. Ocman pins all tools to deny before
queueing, regardless of a selected permission profile. Completed replies include
observed token counts and cost when available, durably retained with the reply.
Absent usage means unknown, not a zero-dollar call. Consumers enforcing dollar
budgets must stop rather than assume unknown usage was free.

The original session 1.0 contract remains supported:

Advertise capability `{"name":"session","version":{"major":1,"minor":0}}`. A
session plugin must use execution scope `owner`, request the `session.run`
grant, and declare a required, non-secret scalar string `project` setting
conversation.v1 uses, so one approved configuration serves both.

The plugin sends a unary `run` call with its own request and operation IDs.
Ocman replies on the same request ID after `CreateConfigured` and `Enqueue`:

```json
{"type":"call","call":{"id":"1","operationId":"rename-1","capability":"session",
 "version":{"major":1,"minor":0},"method":"run","deadlineUnixMs":1791500000000,"params":{
 "prompt":"rename the module","agent":"plan","model":"anthropic/claude-sonnet-4",
 "permissionProfile":"read-only","subpath":"packages/app"}}}
```

```json
{"type":"result","result":{"id":"1","value":{"sessionId":"ses_01"}}}
```

Failures return a correlated `result.error` category, including `not_found` for
a missing or deleted permission profile. The title includes the plugin ID and
the caller's operation ID. Run requests are never automatically replayed.

The host durably reserves `(pluginId, operationId)` before creating a session.
Retries with identical parameters and the same approved project return the
original result, including failures. Reusing the key with different parameters
or a different project returns `conflict`. A simultaneous retry, or a receipt
left pending by a crash during creation, returns `unavailable` without starting
another session. Pending receipts need operator investigation, not a new ID
and a blind retry, because creation may already have happened.

The parameters are closed: `prompt` plus `agent`, `model` and
`permissionProfile` selections passed through to the session, and an optional
`subpath`. There is no directory parameter. The directory is always the
approved project joined with the subpath, which must be a contained, existing
directory. Absolute paths, any `..` component, and symlinks escaping the
resolved project are denied before session creation. `permissionProfile`
names a permission profile created in ocman (`/api/permission-profiles`,
which uses ocman's normal authentication like other settings); its
rules are pinned verbatim onto the session at creation, and an unknown name
fails the run. The session starts on the platform the `model` reference names
(`codex:openai/...` runs on Codex, an unprefixed model on OpenCode), or on the
owner's default platform when `model` is empty, using that platform's managed
runtime for the project. A platform that is not registered on the owner fails
the run with `unavailable` before any session exists. The model keeps its
platform prefix, and the prompt is queued like any follow-up, so an idle
session answers now and a mid-turn message waits for the next idle edge. A
retried `operationId` replays the session on the platform it was created on.

Plugin sessions are tagged with the `plugin` origin and the plugin ID. The
session sidebar keeps them and their children out of the main list. Expand the
**Plugins** drawer to see sessions running foreground or background work.
With session 1.3 (`ArchivedSessionCapability`), set
`"archived": true` for background runs: the session is created already archived
and its own turns do not bring it back. Older negotiated versions reject the
field rather than create a visible session.

Outbound, ocman calls `completed` on the plugin with one completed assistant
turn of the session it started:

```json
{"type":"call","call":{"operationId":"sess-out:4","capability":"session",
 "version":{"major":1,"minor":0},"method":"completed","params":{
 "sessionId":"ses_01","text":"renamed module.go"}}}
```

The plugin must acknowledge with exactly an empty JSON object. Arrays, `null`,
scalars and objects containing fields are rejected and retried. Completions ride a durable
outbox keyed by the session's newest assistant message, delivered on the
`session.idle` edge (and reconciled periodically), in per-session arrival
order with a stable `sess-out:<id>` operation id, so a retry is recognizable
as a repeat. A completion that exhausts its retries becomes a dead letter
that blocks only its own session. Ocman sends only the newest assistant message's
text parts concatenated verbatim, without intermediate progress, reasoning parts,
tool output or permission text. Conversation's 64 KiB cap and sanitization do not
apply. The complete encoded call must fit the
[protocol's 1 MiB frame limit](https://github.com/ocman/ocman/blob/main/sdk/protocol/README.md#framing-and-messages),
including JSON escaping and metadata. Invalid or oversized results fail delivery
with `invalid_argument`, retaining the full outbox payload for normal retries
and dead-letter handling rather than truncating it. Permission prompts stay in ocman.

With session 1.12 (`ReasoningSessionCapability`), `run` accepts `reasoning` next to
`model`: one of the effort levels the model catalog lists for that model. It
requires a nonempty `model`; without one the run fails with `invalid_argument`.
The session keeps the effort for later turns.

With session 1.11 (`ErrorSessionCapability`), a turn that fails is delivered too:
`error` is one display line with the reason, up to 500 bytes, and `text` is the
partial reply or empty. Check `error` first. Older plugins receive a failed turn
only when it has text, without the error.

- A turn someone stopped is not a failure. Its text, if any, arrives without
  `error` on OpenCode and Claude. Codex and Antigravity deliver nothing for it.
- When ocman continues a quota failure on the project's next model, only the
  final outcome is delivered. The run keeps its tools meanwhile. If no other
  model takes over, the quota failure is delivered.
- `send` accepts the completion of a failed turn, so a plugin can ask the same
  session to try again.
- A failure without text that is over 24 hours old is not delivered, so
  upgrading a plugin to 1.11 does not replay old failures. One recorded before
  a plugin was downgraded is dropped instead of blocking the session.
- Ocman removes recognizable credentials from the reason. It is still provider
  text: do not publish it unread. The SDK's `SessionErrorText` only shortens
  and normalizes a message; it does not redact.
- The detail depends on the platform. OpenCode reports the provider's message,
  also when a turn fails before any reply. Codex and Claude report the message
  their stored history holds; Claude can write it as the reply, so it can also
  be in `text`. Antigravity gives only a general reason, and may not
  report a failure before any reply. When Claude or Codex shows a reason only
  live, a stored partial reply arrives with a general reason, and a turn without
  a stored reply is not delivered. Keep a deadline for every run.

Completion delivery is at-least-once while pending. A crash after the consumer
acts but before ocman acknowledges replays the same operation ID, including
after reopening the state database. Consumers must durably deduplicate that ID
with their effect, or use an idempotent provider operation. The SDK does not
make consumer effects transactional.

Stored history is ingested from a separate provider stream, so the idle edge
can arrive before the stored transcript holds the finished turn. When the live
lifecycle reports a finished reply that the transcript does not contain yet,
ocman refreshes that session's stored history and reads it again. If it still
trails, the session is retried with backoff for about 30 seconds before only
the periodic reconciliation is left to record it. Conversation replies follow
the same rule.

Active tool sessions also check for completed turns once per second until their
binding closes or expires. This uses the existing lifecycle gate and durable
outbox, so a missed idle edge or delayed history projection does not leave a
finished turn waiting for the slower global recovery sweep. Busy turns are not
delivered. The recovery worker is joined at shutdown and grants no additional
tools. The deny-all tool policy allows the exact
`ocman_plugin_session_tool` action used by OpenCode, plus the existing runtime
callback aliases, without allowing shell, filesystem or unrelated MCP
operations.

**Recovery limitation:** after six failed attempts a session completion becomes
a retained dead letter. Unlike the conversation outbox, session completions
currently have no Settings inspection or supported retry/discard action.
Restarting or re-enabling a plugin does not recover a dead letter; later
completions for that session remain blocked. This does not yet provide the
conversation outbox's operator-recoverable delivery guarantee. Retry/discard
controls are required for that parity; no owed completion is silently deleted.

## Slack

See [Slack integration](../slack/) for the reusable app manifest, setup,
configuration, security model, and acceptance walkthrough.

## Remote ownership

Every installation is identified by its owner and plugin ID. Install the binary
on each machine that needs it; the hub neither copies executables nor persists
remote secrets. Settings projects the selected owner's catalog, grants,
configuration, health, and redacted stderr over authenticated gRPC. Secret updates
pass through the hub to the owner, while responses expose only presence flags.

For project/session contexts, owner-scoped actions run on the project owner and
hub-scoped actions run on the hub. Global placements resolve to the hub, as does
the `global` execution scope. The installation's `ownerId` is distinct from the
project/session `context.ownerId`. A disconnected explicit owner fails closed,
including when a hub action targets its project. Older remotes without plugin
management show an unavailable state.

The browser talks only to the hub. Remote calls use the closed `PluginOperation`
RPC, not a raw plugin protocol tunnel. In-app UI (`ui.v1`) is hub-local: owners
refuse remote UI bundle and call operations, so a remote owner's plugin is
reached only through its declarative views. Each owner applies its own grants,
confirmation, operation receipts, process supervision, and artifact checks.

Conversation plugins are owner-scoped by declaration, so a connector belongs to
the machine it is installed on. Give each installation its own provider app and
credentials: two machines configured with the same Slack app would both open a
Socket Mode connection and each receive an arbitrary half of the events. Thread
mappings, inbound deduplication, and reply delivery all live in the owner's own
`state.db`, and a conversation's session is always created on that owner — never
on a machine inferred from the project inventory, and never on the hub as a
fallback. The hub's only role is projecting Settings, which fails visibly when
the owner is disconnected.

## Diagnostics and removal

Settings lists up to 128 rejected executable filenames and safe host errors from
the latest scan, including invalid descriptions, timeouts, and identity changes.
Rescanning replaces this list; plugin stdout is never included in diagnostics.

Use **Refresh health** to inspect status, restart count, and the safe last error.
**Load recent stderr** shows bounded output from the current and most recently
stopped process. Each capture is capped at 64 KiB and redacts launch tokens and
current/historical secrets. Raw stderr stays out of SQL, telemetry, and API errors.
Redaction cannot protect secrets deliberately encoded by trusted native code.

Management mutations and stderr reads require a loopback peer and safe browser
origin in addition to configured authentication. If those controls fail through
a reverse proxy, use ocman's local endpoint. Action endpoints use normal
authentication and origin protection.

| Symptom | Check |
| --- | --- |
| No plugin discovered | Selected owner, directory override, executable name/permission, regular file, describe handshake and exit |
| Conflict or approval lost | Duplicate IDs, binary/declaration changed while the plugin was stopped, attempted ID change at a registered path; correct files and rescan |
| Enabled but unhealthy | Recent stderr, configuration initialization, stdout framing, cancellation; repair and explicitly retry |
| Action missing | Placement, selected owner, negotiated capability, enablement, and required grants |
| Owner unavailable | Remote connection and that owner's plugin-management support |
| Plugin interface not loaded | Hub-local installation, `ui.app` grant, the reported `@ocman/plugin-ui` range, and the browser console for bundle errors |

**Revoke grants** clears approvals and stops in-flight work before restarting the
process. It denies affected actions and cached results, but cannot recall context
already delivered. Use **Disable** to stop execution while retaining configuration,
grants, and private data.

Use **Grant permissions**, review the checksum and requested grants, then click
**Approve grants** to restore missing approvals without disabling the plugin.
This also works before enablement, but does not enable a disabled plugin or
replace its required configuration. Removed or conflicted plugins must be repaired
and rescanned first.

To uninstall, disable the plugin and click **Uninstall**, or remove its executable on the owner and rescan.
Missing registrations remain visible as removed, retaining configuration and data.
To erase those too, use **Remove data** and confirm permanent removal while the
plugin is disabled. This deletes configuration, secrets, grants, and private data;
it does not delete the executable. A remaining executable is rediscovered as
disabled on the next scan. Operation receipts survive deletion to prevent
uncertain action replay.

## Development workflow

Use the optional [Go SDK](https://github.com/ocman/ocman/blob/main/sdk/plugin/README.md)
at `github.com/ocman/ocman/sdk/plugin`, or implement the NDJSON contract in
another language. The SDK is a separate, dependency-free Go module; add it with
`go get github.com/ocman/ocman/sdk@latest`. It is versioned with `sdk/vX.Y.Z`
tags, independently of ocman releases. `plugin.Run` handles the lifecycle and `plugin.ActionHandler`
validates action dispatch/results. `plugin.RunWithEvents` adds a plugin-initiated
event source, `plugin.ConversationHandler` plus `plugin.NewConversationMessage`
cover both conversation directions, and `plugin.SessionHandler` plus
`plugin.NewSessionRun` cover both session directions. Plugins with settings read fd 3 before calling
`Run` in serve mode. The deterministic
[fixture](https://github.com/ocman/ocman/blob/main/sdk/examples/ocman-plugin-fixture/main.go)
demonstrates both modes, actions, cancellation, and safe failures.

From the ocman checkout, run:

```sh
(cd sdk && go test ./...)
go test ./internal/pluginsmod ./internal/server ./internal/remote ./internal/state -run Plugin
```

External plugins can use `sdk/plugin/conformance.Run` for executable lifecycle
checks, `RunActionGrants` for broker grant, minimization, deduplication, and
revocation checks, `RunConversationGrants` for the conversation declaration
contract plus grant and project denials, and `RunSessionGrants` for the session
declaration contract plus grant, subpath and completion checks, and `RunUI` for
the in-app UI declaration, checksum-verified bundle stream, a plugin-defined
call and normalized errors. Supply deterministic, side-effect-free
test calls. Rebuild, rescan, review the new checksum, and enable again for a
manual palette check.

## Future work

The current release supports native processes, `action.v1`,
`conversation.v1`, `pane.v1`, `page.v1`, `session.v1` and hub-local `ui.v1`.
The following are future work, not available plugin capabilities or integrations:

- Platform-provider capability.
- In-app UI for plugins on remote owners, through a sandboxed iframe or an
  explicit cross-machine grant.
- Additional in-app UI entry points such as panes, settings and item drawers
  (the manifest already reserves expose names).
- A UI development loop that reloads a rebuilt bundle on rescan without full
  re-approval in an explicit development mode.
- Relay inbox capability, separate from existing core Inbox and webhook features.
- A catalog of known plugins and automatic updates.
- Publisher signatures and process sandboxing.
- A Codex provider.
- Conversation images, attachments, streaming replies, more than one project per
  plugin, and answering permission prompts from the thread.
