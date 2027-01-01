---
title: Named platform connections
weight: 15
---

Named connections separate the configuration selected by a user from the native
platform kind and physical history source. Two Claude, Codex or OpenCode accounts
can use the same project without sharing execution state.

## Identity and routing

```mermaid
flowchart LR
    Browser[Settings, routines, plugins and composer] --> Owner[Explicit owner resolution]
    Browser -->|check first-run setup before opening the dashboard| Owner
    Owner -->|verify default and save completion| Store
    Browser -->|poll pending activation IDs| Owner
    Owner --> Setup[ConnectionHost setup and inspection]
    Setup --> Store[(Owner state.db: connections,<br/>receipts and source bindings)]
    Owner -->|account-scoped catalogs and session operations| Sessions[Shared session service]
    Browser -->|Favorites: read stars per ready account| Favorites[Favorites API]
    Browser -->|Favorites: read each ready account's catalog| Owner
    Factory[External Factory plugin] -->|managed session requests| Broker[Plugin session broker]
    Broker --> Sessions
    Sessions --> Router[Connection router and admission leases]
    Router --> Canonical[Source-scoped canonical adapter]
    Canonical --> Native[Account-configured native adapter]
    Canonical --> History[(Retained canonical history)]
    Native --> Runtime[Connection-scoped native runtime]
    Native -->|account-authenticated SSE| Watcher[Per-connection headless watcher]
    Watcher -->|live lifecycle checkpoint| History
```

- `cnx_<uuid>` is an immutable owner-local connection ID. Names are presentation
  only. Native kinds are `opencode`, `claudecode`, `codex`, `antigravity`, `grok`, `junie`, `kiro` and `copilot`.
- Registry entries retain their connection key separately from `Platform.ID()`.
  Remote routing keys are owner-qualified, such as `r-owner:cnx_<uuid>`. Saved
  model choices can use `cnx_<uuid>:provider/model` to select an account. Native
  model namespaces remain supported for legacy choices. The session service
  validates the selected connection before stripping a model prefix for native IO.
- Each local OpenCode registry entry gets its own headless watcher, using that
  account's discovery and authenticated transport. Status, prompt, queue and
  title events retain the connection routing key. The watcher fills the native
  lifecycle cache that feeds the compact sidebar, independently of open browser
  tabs. Remote owners run their own watchers; retained offline adapters cannot
  start one. Shutdown joins every connection's watcher before stores close.
- Physical source keys and canonical `ocm_<uuid>` session IDs are not rewritten.
- Durable session flags keep their owner/native-kind/canonical-ID keys. Routing
  aliases are normalized at state reads and writes, never persisted as new flag
  namespaces. Grouped sidebar SQL projects each connection key from its frozen
  source scope while joining flags on the native kind, without per-row catalogue
  lookups. Conflicting source scopes fail closed.
  Routine and historical Factory associations may explicitly pin a connection and retain
  that routing identity, with compatibility for migrated native-key associations.
  Source provenance selects an exact account, never the first account of a kind.
- Creation receipts atomically pin the retry key, generated canonical ID and
  connection before native side effects. Forks inherit their parent's account.
  Changing a default cannot retarget an existing session or retry.
- Defaults are explicit. Disabled, removed, missing, unavailable and disconnected
  selections fail closed, without borrowing another account or owner.

## Model selection and legacy preference repair

Model controls share `ModelSelect` or the composer's `ModelPicker`. Named-account
catalogs are read separately through owner-routed preparation; a catalog for one
account never supplies another account's credentials or availability. Saved
references retain connection IDs, and identical provider/model IDs on different
accounts remain separate choices.
Model favorites retain the native-platform namespace used by catalogs. The
favorites API resolves registered connection keys to that namespace for reads,
adds and removals, preserving existing favorites. Legacy native names remain
accepted when a matching adapter is registered on the same owner; unknown or
disconnected owner aliases do not fall back to another owner.
The composer's Favorites tab reads favorites and catalogs for ready connections
on the draft's machine. Browsing the tab does not switch accounts. Picking a
favorite uses its catalog's exact connection ID.
Project fallback lists are filtered to the current session's account; fallthrough
never changes that session's account. A reviewer's explicit account selects only
the judge's catalog and authenticated helper transport, not the watched session's
owner or permission-reply transport. Each judgment snapshots its account, port,
authenticated client, identity projector and model through helper cleanup. Changes
in Settings apply to the next judgment, including recovery from an unavailable
reviewer without restarting the service.

Before session consumers start, the server repairs obsolete native-kind model
preferences in unbound routines, project defaults and fallback lists, and
reviewer settings. It chooses the first available enabled named
connection of the same native kind on the same owner whose catalog contains the
model. No match leaves the preference unchanged. This is persisted preference
repair, not runtime fallback. Explicit named references, bound sessions, claimed
attempt policies, and historical runs are not retargeted. Compare-and-swap writes
preserve concurrent edits and unknown configuration fields, including file-backed
settings. The external Factory plugin owns its model preferences.

## Persistence and lifecycle

`internal/platformconnections` owns the append-only module schema in each
owner's `state.db`. It stores immutable configuration metadata, enabled intent,
defaults, onboarding state, setup/creation receipts, canonical session bindings,
physical source provenance and connection-scoped provider runtime records. It
stores no credentials and does not persist readiness as authorization.

`Router.Begin` leases new-turn/creation admission through native effects and
checks native readiness. Disable/removal fences new admissions and drains active
work before changing intent. Prompt replies and abort remain possible while
draining. Failed persistence or cancellation restores admission.

Removed connections retain tombstones and history/source mappings. Read-only
canonical adapters reconstruct retained history without launching native tools.
They cannot authorize execution. Named aggregate reads are source-scoped, so
registering two accounts does not duplicate their histories across both entries.

Activation requests safe composition reload because ingestion sources are fixed
for a running generation. Active turns and prompts still gate the reload;
server-held follow-ups remain in the durable queue across activation. The queue
service shares delivery suppression with its replacement until each pending
receipt is stored.
Activation is idempotent; a failure retains the saved
identity and receipt rather than allocating another connection on retry.
The owner reports `starting` for an enabled connection awaiting reload if its
adapter is missing or still fenced after a disable. Settings polls that owner's
`GET /api/platform-connections/startup` for pending IDs without probing native
accounts, then refreshes inventory when an activation leaves that set. Failed
builds keep their diagnostics, and `starting` never qualifies for new work.

## Startup compatibility

Saved-collection startup captures installation state before native side effects.
Initialization happens once. Existing installations keep legacy mappings,
enabled intent and exact default preference; new installations start empty with
onboarding incomplete. An intentionally empty collection is never reseeded.

The deprecated `-platforms` flag only supplies the seed when no collection exists
yet and no platform selection was stored, completing onboarding even on a new
installation. An initialized collection
ignores it. There is no composition path outside the saved collection. Original migrated machine configurations retain their
legacy environment, physical source and recovery behavior.
Their inventory readiness also follows that proven migration provenance; it does
not claim the strict isolation verification required for newly added accounts.

The machine OpenCode connection takes over the server record ocman kept for its
database before connections existed. It reuses that server, or stops it before
starting a replacement, so two servers never share the database.

## Native isolation

The native adapters accept explicit connection configuration instead of changing
process-global environment variables or `HOME`. Constructors, history readers,
execution, helper commands and recovery use the selected account consistently.

| Native tool | Named configuration | Verified inspection modes |
| --- | --- | --- |
| Claude Code | Saved default login or explicit canonical `CLAUDE_CONFIG_DIR`; scoped index, rules, ownership, usage, launch file and plugin marketplace | Claude 2.1.268+ within the 2.1 series; initialized native configuration and subscription login |
| Codex | Explicit canonical `CODEX_HOME`; scoped rules and supervisor state | Codex 0.164.0 or newer stable release that passes account inspection; file-stored native ChatGPT login |
| OpenCode | Explicit database and separate config/data/state/cache/runtime paths; private native server and API authentication | OpenCode 2.x with verifiable active saved key/OAuth metadata |
| Antigravity | None. Only the existing configuration at the native store; `agy` cannot pin an account | `agy` and tmux on PATH and the `agy` version; no account verification or isolation |
| Grok | None. Only the user's own Grok home and settings | `grok` and tmux on PATH and the `grok` version; no account verification or isolation |
| Junie | None. Only the user's own Junie home and settings | `junie` and tmux on PATH and the `junie` version; no account verification or isolation |
| Kiro | None. Only the user's own Kiro home and settings | `kiro-cli` 3 or later and tmux on PATH; no account verification or isolation |
| GitHub Copilot | None. Only the user's own Copilot home and settings | `copilot` 1.0.81 or newer and tmux on PATH; no account verification or isolation |

Unrecognized version strings, versions outside the listed ranges, and
unsupported authentication modes or configuration overrides fail closed. A
newer stable Codex release can proceed to inspection without being on a version
allowlist, but it still must pass the native home, configuration and account checks.
GitHub Copilot needs 1.0.81 or newer. Antigravity, Grok and Junie have no version range. Grok accepts any version, as long as
`grok --version` prints `grok <version>`, and Junie as long as
`junie --version` prints `Junie version: <version>`. Kiro needs version 3 or
later, as `kiro-cli --version` prints it. Antigravity accepts any
version text on the first line of `agy --version`, up to 64 characters.

### Claude Code

Named sessions and helpers use filtered authentication environments and user-only
native settings. `apiKeyHelper`, authentication overrides and ambiguous managed
or remote policies are unsupported. Inspection requires an initialized
`.claude.json`: the native status command can create it otherwise, so setup asks
the user to sign in rather than silently initializing it during inspection.

Supervisor records are keyed by connection ID, native platform and project root.
Owner-wide short socket parents, MCP bearer tokens and child/helper slot budgets
remain shared. Naming, judging and plugin commands select the same account as
the session they support.

### Codex

History app-server, supervisor reader and ACP execution share the pinned home
and filtered environment. Private runtime roots do not fold to a surrounding Git
checkout and are rejected if retargeted before ensure/recovery.

Inspection uses effective native configuration layers and account metadata with
token refresh disabled. Profiles, custom providers, keyring storage and unknown
layers are unsupported. Actual project `.codex/config.toml` overrides are rejected
before backend create, resume or send. Outside Git, if only an ancestor has
`.codex/config.toml`, the account-pinned Codex reader must confirm that the
working directory has no project config layer. Named runtime identities replace older
supervisors that lack this policy.

### OpenCode

Named connections never adopt the default registered background service. Only the
original migrated machine integration may reuse its matching service. Named
HTTP/SSE clients, catalogue and dialect caches, prompt-request bindings and live
discovery/status registries are account-private.

Inspection uses `/api/info` and `/api/integration`, not the credential-secret
endpoint. It follows the verified native active-first credential ordering and
rejects environment/external authentication. Pre-save inspection can initialize
the selected private database using a uniquely named no-model metadata server.
An ephemeral filtered store and bounded cancellation cleanup stop only the
process launched for that inspection.

### Antigravity

```mermaid
flowchart LR
    StandaloneCLI[Standalone agy acp<br/>read-only reader] -->|ACP list/load/close| ACPReader[Shared ACP history reader]
    Index[Antigravity summary DB &<br/>JSONL transcripts] -->|read-only fallback &<br/>native metadata| NativeReader[Antigravity history index]
    ACPReader --> Ingest[Conversation ingestion]
    NativeReader --> Ingest
    Ingest --> Store[Canonical history]
    Store --> UI[Existing session views]
    UI -->|create, send or open a managed stream| Supervisor[Owner-local supervisor]
    Supervisor <-->|ACP over stdio| CLI[Managed agy acp]
    CLI --> Owned[Private Antigravity store]
    Owned --> NativeReader
```

- External Antigravity sessions are imported periodically by Ocman's
  conversation importer (`conversationingest`) into Ocman's canonical database
  so the UI always reads from Ocman's database. When `agy` is available,
  external history uses the shared ACP `HistoryReader` (`session/list`,
  `session/load`, `session/close` with an idle-reaped read-only process) so
  reasoning, tool calls and tool outputs are imported through ACP, enriched
  with authoritative native metadata. Before ACP has imported a store, startup
  or capability-unsupported failures fall back to the read-only SQLite summary
  index and `transcript.jsonl` reader; once ACP has imported a store, losing
  ACP fails closed rather than mixing partial native writes with ACP message
  identities.
- Summary rows describe retained conversations, not live execution ownership.
  An unavailable index is a read error, not proof that all sessions were deleted.
- Settings → Platform connections offers Antigravity with only the existing
  configuration. The store accepts the kind only for the owner's native data
  directory, so each owner has at most one Antigravity connection, using the
  machine user's current `agy` sign-in. A failed build is
  reported by the connection's inspection.
- Connection inspection reports only local prerequisites: `agy` and tmux on
  PATH and the `agy` version. It launches no ACP session and never reports an
  account or isolation. Missing prerequisites show as setup required.
- Imported conversations are read-only: `agy acp` can resume a session
  while another client is writing to it and does not provide an exclusive claim.
  Their detail reports `readOnly` without a live connection. Their event
  stream stays open without platform events, so history notifications still
  refresh the page, but it never launches the supervisor and never makes the
  session live. Opening a managed session's stream re-probes through the
  serialized ensure, attaching or relaunching the supervisor as a send would.
  While another ensure holds that lock, the stream reuses the attached
  supervisor instead, which may be draining. A launch the stream started
  finishes its handoff even if the viewer leaves. The shared provider
  manager records a launched supervisor, or stops it when it cannot,
  regardless of caller cancellation. Antigravity's shutdown waits up to 25
  seconds for that handoff before owner state closes, and logs a warning if
  it is still running.
- The supervisor creates sessions in a private store under Ocman's data
  directory, separate from the standalone CLI store. It resumes them by
  native conversation ID. It uses ACP for live updates and input; canonical
  history comes from native transcript ingestion, not browser replay.
- The supervisor serves `GET /account` from the quota of an agent it already runs,
  through the shared `acpexec.QuotaReader`. `acpexecution.Runtime` exposes it for
  Antigravity, Grok, Junie and Kiro. It reports nothing until the agent advertises ACP quota
  support.
- The native store defaults to `~/.gemini/antigravity-cli`.
  `OCMAN_ANTIGRAVITY_DATA_DIR` can point at a different absolute store path.
- The history source identity is derived from the private store only. Moving
  the standalone store keeps managed sessions resumable. When the standalone
  path changes, only imported conversations absent from the new store's
  inventory are retained as removed from their source. Relocating an intact
  store keeps native conversation IDs, so its conversations stay current.
- Once a standalone store has been seen, Ocman records that in its private
  state, keyed by both the configured path and its resolved symlink target.
  If the store later disappears, including when a symlinked mount is
  unmounted or the configuration switches to another alias of the emptied
  mountpoint, history updates for Antigravity fail as unavailable instead of
  marking its conversations deleted.

### Grok

```mermaid
flowchart LR
    Worker[Conversation importer] --> Reader[platforms/grok<br/>shared ACP history reader]
    Reader -->|session/list, session/load| CLI[grok agent stdio]
    UI[Existing session views] -->|create or send| Supervisor[Owner-local supervisor]
    Supervisor <-->|ACP over stdio| Managed[Managed grok agent stdio]
    CLI --> Home[User's Grok home]
    Managed --> Home
```

- Both processes use the CLI's own home (`GROK_HOME` or `~/.grok`). Ocman sets
  only `GROK_HOME`, because tmux can hold an older environment, and changes no
  setting except automatic updates, so the user's own approval rules apply. It
  passes `--no-auto-update` to these processes and to `grok models`, so Grok does
  not update itself there.
- Building the connection syncs Ocman's bundled skills into the home's `skills`
  directory, where the CLI also sees them. A failure is logged and Grok still works.
- They select the saved sign-in, or `XAI_API_KEY`, before opening a session.
- Ocman records each session it starts under its data directory, which also
  resolves a session Grok does not list yet and includes it in worktree cleanup
  checks.
- The first message to a session from the CLI claims it. The supervisor checks the
  session's own directory from Grok's list, loads the session there and only then
  records it, so a session that cannot be opened leaves no record. Until the claim,
  worktree removal and PR watches treat the session as external. An open conversation stream carries no
  platform events before the claim and switches to the supervisor's afterwards.
- Grok lets one process hold a session. The supervisor loads a session before a
  turn, reads it back afterwards and closes it. Live messages carry the IDs that
  the importer stores.
- A session open in another Grok is deferred and read on a later pass, without
  affecting other sessions. A prompt to it is refused as busy. An import and a
  send of the same session take turns inside Ocman.
- `grok models` lists the models without using quota. The list is cached until
  the next connection check.
- Loading a session makes Grok start the MCP servers the user configured. The
  reader closes each session right after its replay and exits when idle.

### Junie

```mermaid
flowchart LR
    Worker[Conversation importer] --> Reader[platforms/junie<br/>shared ACP history reader]
    Reader -->|session/list, session/load| CLI[junie --acp=true]
    UI[Existing session views] -->|create or send| Supervisor[Owner-local supervisor]
    Supervisor <-->|ACP over stdio| Managed[Managed junie --acp=true]
    Supervisor -->|which sessions are open| Registry[processes directory]
    CLI --> Home[User's Junie home]
    Managed --> Home
    Registry --- Home
```

Junie works as described for Grok, with these differences:

- Both processes use the CLI's own home (`JUNIE_HOME` or `~/.junie`). They pass
  `--skip-update-check`. The one that runs turns also passes `--trust-project`,
  so a project's own hooks and MCP servers can run without a question.
- Ocman never calls Junie's ACP sign-in, which opens a browser. A signed-out
  Junie still lists and replays sessions, but refuses to create one.
- Junie doesn't lock a session, and two processes can write to the same one. Before a
  turn, the supervisor reads the files Junie keeps in `processes/`, one per open
  session, and refuses the prompt if a live process has the session open. Junie
  doesn't document these files. A missing or unreadable file counts as not open.
- The importer reads a session that is open in the CLI, and defers only a
  session that Ocman runs.
- Junie answers a load of an unknown session by creating an empty one, so Ocman
  first checks that the session's directory exists.
- Junie reports no message times. Ocman reads the time of a prompt from its
  message ID, and orders the answer directly after it.
- Junie sends its current state after the replayed history, such as the error of
  a failed turn. The replay ends at the first `available_commands_update`.
- Junie answers a failed prompt as cancelled. When nobody stopped the turn, Ocman
  shows it as failed, with Junie's last message as the reason.
- The model list comes from a new session, which is deleted right after. It is
  cached until the next connection check.

### Kiro

```mermaid
flowchart LR
    Worker[Conversation importer] --> Reader[platforms/kiro<br/>shared ACP history reader]
    Reader -->|session/list, session/load| CLI[kiro-cli acp]
    UI[Existing session views] -->|create or send| Supervisor[Owner-local supervisor]
    Supervisor <-->|ACP over stdio| Managed[Managed kiro-cli acp]
    CLI --> Home[User's Kiro home]
    Managed --> Home
```

Kiro works like Grok above, with these differences:

- Every process runs `kiro-cli acp --agent-engine=v3`. The older V2 engine has its
  own sessions and cannot list them. Ocman sets `KIRO_HOME` only when it is not
  `~/.kiro`.
- Kiro creates a session when it is asked to load an unknown one, so both the
  reader and the supervisor load a session only after finding it in Kiro's list.
- A session open in another Kiro program can still be loaded, but Kiro refuses a
  prompt to it. Its history imports, and the turn fails with the reason.
- Sessions that Kiro keeps in the cloud are left out.
- Signed out, Kiro answers but offers no sessions. Ocman reports that it is not
  signed in. Worktree cleanup then relies on the sessions Ocman recorded.
- `kiro-cli chat --list-models` lists the models without starting a session.
- Kiro has no per-run switch for automatic updates, so its own setting applies.

### GitHub Copilot

```mermaid
flowchart LR
    Worker[Conversation importer] --> Reader[platforms/copilot<br/>session file reader]
    Reader -->|events.jsonl, workspace.yaml| Home[User's Copilot home]
    UI[Existing session views] -->|create or send| Supervisor[Owner-local supervisor]
    Supervisor <-->|ACP over stdio| Managed[copilot --acp]
    Managed --> Home
    Supervisor -->|read a finished turn| Home
```

- Ocman uses the CLI's own home (`COPILOT_HOME` or `~/.copilot`). It sets only
  `COPILOT_HOME` and passes `--no-auto-update`, so the version it checked is the
  one that runs. It also checks the version each ACP process reports. It syncs its
  bundled skills into the home's `skills` directory.
- The connection runs on the physical home it was added for. If its directory leads
  to another one later, building the connection fails.
- History comes from `session-state/<id>/events.jsonl`, and the title and directory
  from `workspace.yaml` next to it. Reading starts no Copilot and needs no sign-in.
  Everything between two prompts becomes one message. Events of a subagent, text
  injected by a skill, and turns removed by a rewind are left out.
- Copilot records a session only from its first prompt, and forgets one that is
  closed before. The supervisor therefore keeps a new session open until then, for
  at most 12 hours, and gives up the oldest beyond eight processes. After that it opens a session for a turn and closes it again.
- Live messages carry the IDs that the importer stores, because both come from the
  same record. The importer waits while a session of Ocman's own is open, so it
  never stores part of a turn.
- Copilot lets two processes open one session and mixes their turns. The supervisor
  refuses a prompt when a running process holds `inuse.<pid>.lock` in the session's
  directory. It looks before it opens the session, once it is open, and again right
  before the prompt, after the model is set. The first message to a session from the CLI
  claims it, and that last check follows the written claim, which a refusal removes.
  That file is not documented, and nothing stops the CLI from opening the session later.
- The first message to a session from the CLI claims it, as for Grok.
- Copilot ends a failed turn as if it finished. The supervisor takes the reason from
  the record.
- Only a session lists the models, and only the selected model's reasoning levels.
  Ocman opens one without a prompt, selects each model, closes it and removes its
  empty directory. The list is cached until the next connection check.

## Suggested prompts

```mermaid
flowchart LR
    Settings[Settings page] -->|save opt-in| Module[promptsuggestmod]
    Module -->|publish| File[prompt-suggestions file<br/>in the owner data directory]
    Module -->|save| DB[(state.db)]
    File -->|read on launch and<br/>before publishing| Supervisor[Provider supervisor]
    Supervisor <-->|ask for and receive<br/>suggestions| Agent[Claude, Codex or<br/>Antigravity agent]
    Supervisor -->|latest suggestion,<br/>live only| Hub[Conversation stream]
    Hub -->|prompt.suggested or<br/>stream.hello overlay| Composer[Empty composer]
```

- Supervisors outlive the dashboard and never open `state.db`, so the owner
  publishes the opt-in to a file whose path is a launch argument for Codex and
  Antigravity. It does not depend on the MCP listener.
- Saves are serialized. Turning it on saves before publishing and turning it off
  publishes before saving, so supervisors never read an opt-in that is not saved.
  When the second step fails the first is taken back; startup publishes the
  saved value again.
- Supervisors check the opt-in again before publishing, so an agent that was
  asked for suggestions earlier adds none after an opt-out. A suggestion that was
  already published stays until the next turn starts.
- A suggestion never enters canonical history. The supervisor and the stream
  drop it when the next turn starts.

## Owner API and browser

`/api/platform-connections?remoteId=<owner>` resolves an explicit owner. Localhost
mutation guards protect setup, Save, default/enable/rename, cancellation, removal
and onboarding. A bare Host without injected configuration and lifecycle policy
reports unsupported rather than presenting an empty working setup.

The owner advertises `supportsSpecific` when it can use a separate account
folder. For a `specific` check, the owner validates the absolute directory and
rejects symbolic links before reserving it as an existing configuration.
Retries must match the reserved path. Default and generated configurations
still use owner-supplied paths.

The owner commits a durable `stp_<uuid>` receipt before directory preparation.
Private preparation rejects symlinks and permissive directories and copies no
credentials. Check, retry, Back and browser reload retain that receipt. Save
consumes its preassigned connection identity transactionally. Cancel retains
possible credentials and cannot delete a configuration after a lost successful
Save. Login instructions and shell-quoted commands come from the owner, not the
browser. The application does not perform interactive login for the user.

The authenticated app checks `GET /api/platform-connections/onboarding?remoteId=local`
without probing accounts. When setup is required, the platform manager replaces
the dashboard until the owner rechecks the default account and saves completion.
The write requires the same enabled default that passed inspection. History
import and archiving run independently of setup. Browsers without host-control
privileges retain dashboard access. Existing named Claude connections retain
explicit credential selection even when their folder matches the native default.

Settings and onboarding share the same controller and dialog. Loading, errors,
unsupported owners and successfully empty inventory remain distinct. The
composer's model picker uses named-account tabs from the explicit owner's
inventory. A named-account tab prepares that account's catalog for browsing
without changing the draft route; the Favorites tab reads across ready
accounts the same way. Only confirming a model selects its account. Closing the
picker while it shows another account returns it to the draft's account, while
Favorites stays selected for the same draft. Unavailable account tabs are
disabled, and the connection is frozen after the first submission.

## Subscription usage identity

```mermaid
flowchart LR
    Browser[Provider usage, popover and analytics] --> Usage[Analytics usage endpoints]
    Usage --> Sources[Current local registry entries and saved names]
    Sources --> Account[Exact connection adapter Account]
    Account --> Cache[Quota cache keyed by connection ID]
    Sources --> Sampler[Five-minute sampler]
    Sampler --> Account
    Sampler --> Samples[(Connection-keyed usage samples)]
    Usage --> Samples
```

- Server composition supplies exact registry routing keys, current saved names
  and enabled intent to analytics. Remote entries are excluded; account reads
  remain owner-local. Inventory failures fail closed without borrowing another
  connection or reverting to native-kind names.
- Current quotas cache by immutable connection ID. Labels resolve outside the
  quota cache, so renames appear without another account probe. The sampler uses
  the same identity, preventing same-tool connections from overwriting a bucket.
- History responses overlay current labels for matching connection IDs only.
  Removed or disabled connections retain their stored samples. Legacy native-kind
  samples are not attributed to a named account. The existing sample table accepts
  routing keys without a schema change, and the TypeSafe estimate ledger stays
  separate.

## Remote trust

Authenticated `ConnectionPlatforms` metadata carries exact routing keys, native
kind, display/default/selection metadata and physical source proof. Source paths
remain backend-only and are not published through frontend capabilities.
Legacy-peer fallback applies only to original non-connection platform keys.

The authenticated backend-only `sourceKeys` set records retained read provenance,
including the active source. It does not grant execution authority. Mutations
still require the exact active source and connection admission; historical
sources cannot borrow the active runtime. Singular-source peers remain supported.

Uncached canonical remote identities are authenticated by their owner before the
hub mirrors them. Single/batch lookups and restart routing retain native kind in
the catalogue and select the exact physical source, including when the caller
omits a platform scope. Disconnected explicit owners never fall back locally.

Tests use disposable stores, fake agents and private runtimes. Setup readiness is
a local native login/configuration snapshot, not proof of network access, model
availability or quota.
