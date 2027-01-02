# Platforms and managed runtimes

## Terminology and adapters

- A platform is the tool producing a session: OpenCode, Claude Code, Codex,
  Antigravity, Grok, Junie, Kiro or GitHub Copilot.
- A backend serves a platform through the internal socket protocol.
- A model provider is an LLM service, such as Anthropic or OpenAI.
- An agent is a composer-level role, such as `build`, `plan` or a user subagent.

Preserve legacy provider names in commands, packages, wire fields and databases.
`Hello.PlatformID` and `BackendRuntime.PlatformID` identify the platform.
Adding a platform means a new `platforms.Integration` (execution, live
observation, `HistoryReader` ingestion and `SessionIdentityProbe`) composed by
`owned.BuildCore`, with historical cutover in `owned.PrepareBuiltCore` before
session admission. Integrations never serve browsing reads; the canonical
adapter serves those from statev2.
See `spec/multi-agent-support/architecture.md`.

Saved platform connections decide which adapters register; without OpenCode its
database is not required. The deprecated `-platforms` flag only seeds the first
collection (`startupConnections`) and is ignored afterwards. Activating a saved
connection waits for active local turns and prompts, then reloads on the same
port. Durable follow-ups and unfinished delivery receipts carry across the
reload. Legacy platform selection changes also wait for queues to drain.
Completed `waiting` sessions without pending prompts do not block draining.

Make the shared `internal/mcpskills` catalog discoverable when preparing an
enabled connection or launching its wrapper. Use the connection's native skill
location. Put codebase-only skills in `.agents/skills/` and never install them
into a native runtime. Keep local `.opencode/` config out of Git.

## Tool-free helpers

`platforms.ToolFreeHelper` answers one question outside the user's sessions.
Implement it only where the platform itself enforces that no tool can run,
including MCP tools and tools allowed without a prompt. An instruction in the
prompt is not enforcement. Pass `platformtest.ToolFreeHelperConformance` with a
fake before enabling it.

- OpenCode creates a `ses_ocmhelper…` session with every permission denied and
  refuses servers that don't confirm the rules. That ID prefix is the marker:
  events, status and database views drop it on entry. Never hide a helper by
  title, and add the filter to any new native read.
- Claude runs one `claude -p` with every tool denied, no hooks, MCP servers or
  saved session, in a neutral directory. The run is discarded unless its init
  event lists zero tools. It leads its own process group; stopping and cleanup end
  the whole group, and the slot stays taken while any of it runs. Unreaped zombies
  don't count.
- Codex, Antigravity, Grok, Junie and Kiro don't implement it: no switch is known to remove
  every tool.
- GitHub Copilot answers one prompt on stdin in a process with `--available-tools=`, which
  removes every tool, also MCP ones, since 1.0.115. Older versions ignore the empty
  value and offer all tools, so the version is checked before the run and again in
  its first event. The process always saves a session in the user's Copilot home.
  Its working directory is named after the helper ID; that marks the session, and
  `historyReader.version` drops it. Only `/session delete` over ACP also clears
  Copilot's search index, so never delete just the directory. `process.json` in the
  working directory lets a restarted ocman stop a helper that survived a crash.
- `owned.Adapter` records helper usage through `statev2.RecordHelperUsage`,
  attributed to the conversation. It adds tokens and cost, never a session, a
  request, latency or an outcome.

## Internal backend protocol and Claude

Read `internal/providerprotocol/README.md` and
`spec/multi-agent-support/architecture.md` before changing the protocol. It is
internal and shared by the Claude and Codex backends. HTTP and SSE use an owner-local Unix socket, `/hello` versions
and capabilities, and OpenCode v1 event shapes plus `limited` with `resetsAt`.

- `internal/platforms/provider` owns per-adapter known-session, status and prompt
  caches, never package globals. Its headless watcher reconnects and acknowledges
  completed turns; browser streams replay from leased snapshots.
  Once that watcher has received nothing usable past a short grace, even if it
  keeps reopening the stream, display reads drop cached status and prompts
  (`liveStateLostLocked`); `LiveStatus` keeps them for cleanup and ownership
  checks.
- `providersupervisor.Supervisor` sequences events, retains them in a per-session
  in-memory spool and applies them in one step under `Supervisor.mu`.
  `BeginTurn`, `PublishIf` and replays check and publish under that same lock.
  Nothing is written to disk: the spool serves dashboard restarts and
  reconnects, not a restarted supervisor. A publish fails only for an invalid
  or oversized event, so never retry one. When turn content is refused, fail that
  turn and still publish its status and idle edge. A prompt answer is checked
  before delivery and stays answerable; advisory events (prompt suggestions) are
  dropped. See the package doc before changing the commit order.
  Reconnect uses `/events?after=<seq>`. Truncate only
  after the headless watcher acknowledges completion; browser snapshots lease
  cursors until SSE attaches. `/drain` stops new turns before replacement.
- Claude browsing uses one in-process supervisor per machine on a private temp
  socket in `startClaudeBrowser`. It lists transcripts and launches nothing.
  External root sessions are adopted on first send with a nonblocking,
  best-effort external-instance warning.
- Launched/adopted sessions use one tmux-hosted supervisor per repository root,
  through `ocruntime.BackendRuntime` and `hostsvc/local.ProviderManager`, persisted
  in `managed_provider`. Children run in their session worktrees.
- Machine-wide flock slots cap children at 20 under `<data>/claude-slots`.
  Helpers for probes, judging and naming have a separate cap of two through
  `claudeprovider.HelperSlot`; tool-free helpers have their own cap of four, so
  a long answer never delays a judge. Slot-store I/O errors fail the turn, not wait.
- `claude-sessions.json` ownership uses a shared file lock. Sessions record their
  launching `CLAUDE_CONFIG_DIR` and are read-only under another configuration.
- Restart re-probes persisted endpoints and replays unacknowledged turns and
  prompts. Dead supervisors relaunch on next send. Protocol or CLI/config
  identity mismatch drains and replaces only when idle. A supervisor from another
  ocman build, on any platform, is stopped only by `/drain-idle?preserve=1` and
  keeps serving until then (`ProviderManager.UntilCurrent` retries, and one whose
  `/hello` lacks `preserveDrain` is never stopped this way); report work held outside turns through
  `providersupervisor.Backend.Held`. While draining, keep
  prompts answerable using `provider.NewDraining`'s version-independent routes;
  new turns return `ErrBusy`.
- `<data>/p/<instance>` holds a supervisor's socket and spool. `ProviderManager`
  discards it after a confirmed stop; `local.SweepProviderRuntimes` removes crash
  leftovers at startup. Delete one only through `ocruntime`, which requires no
  tmux session and no listening socket, and never while a managed row names it.
- Each Claude child gets its own token-bearing `--mcp-config` file in its
  supervisor's `mcp` directory, removed when the child is reaped. Supervisors
  without that directory predate it and still write shared files beside the
  token; those are swept only once every such supervisor is gone.
- Launches pass the resolved CLI, config directory, skills plugin and bound MCP
  address. Keep `claude-launch.json` updated so surviving supervisors' next
  children use a rebound listener.
- Publish idle through `Supervisor.PublishIf`, atomically with `BeginTurn`.
  Never acknowledge failed rules or ownership persistence or a refused event.

`internal/platforms/claude/provider` owns transcript indexing in disposable `claude-index.db`
and the single Claude-to-v1 converter. Managed children use
`--permission-prompt-tool stdio`; tool controls become permission/question events,
decided by `provider.Rules`, auto-approval and the user. Without OpenCode use
`autoapprove.ClaudeJudge`. Terminal sessions use transcript status.
Session schedules (CronCreate, ScheduleWakeup, `/loop`) live in the child and
are read from the SDK Stop hook's `session_crons`; the CLI cannot cancel one,
so `StopNativeWork` ends that session's child only. A child with
reported schedules is never idle-stopped, and gives up its slot only after
`scheduleGrace`, when no other idle child on the machine did. The `yield`
lock in `SlotDir` coordinates that between supervisors, so one waiter ends one
child's schedules at most. Taking a slot and removing the wait file is one
step under `admit`, which that decision locks out.

The hook plugin checks `OCMAN_MANAGED=1`, so standalone Claude skips it.
`ocman hook <event>` posts to MCP `/hook`, with the bearer token read from
`--token-file`, with a one-second timeout and always
exits zero; the server forwards to provider `/hooks`. Ignore hooks for sessions
ocman drives. Install through `hostsvc.HookPluginManager`, not application flags.
Tests use `claudetest.Binary` and versioned fixtures, never real `claude`.

`internal/platforms/claude/launch` shares the Agent SDK-compatible child
environment for sessions and helpers. Its transport mirrors the Python Agent SDK
version pinned in `launch.SDKVersion`, initializes live children before
prompting, acknowledges controls and settles foreground results from session
state independently of background-task events. Preserve the CLI's native
prompt/settings preset.

## Codex

`internal/platforms/codex` follows the same backend protocol as Claude, with
one machine-wide supervisor (keyed by `<data>/codex-supervisor`) hosting the
installed `codex-acp` adapter for execution by default. `CODEX_PATH` pins its
execution CLI to the native reader's CLI and `CODEX_HOME` is shared explicitly.
Never fall back to native execution after an ACP error. History, models, skills
and the account use a separate read-only app-server. Usage prefers the running
adapter's ACP quota and falls back to that app-server. Match permission rules
against `unwrapShell`, since the adapter sends commands with their shell wrapper. Command catalogs also read
cached ACP announcements from an already-attached supervisor; browsing never
launches or resumes execution. Token usage is the one value read from rollout files.
Native reader connections have no execution handlers or execution mutation helpers.
Ownership conflicts fail closed, including conflicts with older Ocman supervisors.
When Codex is enabled, host Doctor checks the CLI, Node.js and installed adapter;
Settings supplies the pinned install command without installing on toggle.
At startup, `hostsvc/local/adapter_upgrade.go` upgrades an older pnpm-installed
adapter to the pinned version; it never does a first install. The supervisor
reloads a replaced adapter only when idle and never refuses work for it. When
changing the pin, check `adapterMinCodex` too.
History polls use `HistoryReader.RecentInventory`, which reads only the newest
threads. It can still list a deleted thread and can miss a rename by another Codex
process, so take `Inventory` before treating a thread as absent.
`codexprovider.Converter` is the only Codex-to-v1 converter. ACP chunks retain
native item IDs, seed native reply grouping and reconcile the final native turn
before idle. Permission/question resolutions must be published before returning
their ACP callbacks. Raw shell, fork-at-message and ACP loaded-writer probes
are unsupported and capability-gated. A thread goal (`/goal`) is Codex's only
self-continuing work: native work reads it with `thread/goal/get` and pauses it
through codex-acp's `_session/goal`. Codex starts a goal's turns without a
prompt; `acp_autonomous.go` admits and settles them from `threadStatus` updates.
Those updates arrive on the notification goroutine all sessions share, so never
do RPC or wait there. The adapter's mode, not `config.toml`, sets approvals and
sandbox (`acp_mode.go`). Tests use
`codextest` fakes and the recorded fixtures under
`codex/provider/testdata/<version>` plus `codex/acptest`, never real agents; re-record with the
`codexrecord`-tagged recorder. A new installation starts without connections; `platformsettings.Default` only seeds upgraded installations that never saved a platform choice, and excludes Codex.

## Antigravity

`internal/platforms/antigravity` allows one connection per machine.
`antigravity/history` indexes the native `agy` store read-only, without starting
the CLI. One owner-local tmux supervisor runs `agy acp`: `platforms/acp/backend` is the
supervisor side and `platforms/acp/execution` the owner side, both shared with
Grok, Junie, Kiro and GitHub Copilot, on the `platforms/acp` transport that Codex also uses.
Only sessions ocman creates in its private store can be resumed; standalone
conversations stay read-only. It uses the machine user's current `agy` sign-in
and cannot pin or isolate an account.
Checkout removal reads `WorktreeRuntimeSessions`, which lists every workspace
root of a conversation; display metadata names only the first. An unavailable
store or a supervisor being replaced is an error there, never an empty list.
See `docs/platforms/antigravity.md`.

## Grok

`internal/platforms/grok` reads history through `grok agent stdio` with the shared
`platforms/acp` history reader, never Grok's files, whose layout is undocumented
and differs from its docs. It runs turns with the shared `platforms/acp/backend`
and `platforms/acp/execution`. Both use the user's own home, settings and
sign-in: never override them.

The first message claims a session from the CLI (`acpexecution.Config.ClaimDirectory`,
`POST /sessions/{id}/claim`); Antigravity has no such hook, so its CLI sessions stay
read-only. `Runtime.Managed` means recorded as ocman's own, `Runtime.Writable` also
covers sessions a message can claim. Reads, rules and streams must not claim. The
backend writes the record only after the agent loaded the session in its own
directory, and takes it back if the turn is not admitted, so a refused message
leaves none. Until then `SessionLifecycle.External` stops PR watches and worktree
removal, because only the user may claim a session and its real status is unknown.
Set `SendMessageRequest.Automatic` on every send that no user wrote: the platform
then refuses with `ErrUserMustContinue` instead of claiming. The queue holds
agents' messages for such a session, but still delivers the user's own.

`WorktreeRuntimeSessions` adds the agent's own `session/list` to ocman's records, using
a separate process that opens no session. `HistoryCommitted` saves the latest
message's identity for `SessionLifecycle`, because a restarted supervisor does not
know it; never load a session to find it.

Grok refuses a session open in another process (`held_by_other_process`). An
import defers that session, and a send is refused as busy. `Agent.Replay` makes
the backend load the session around each turn and close it afterwards; close it
with `session/close`, because ending the process can leave it locked for seconds.
Live messages have the stored IDs, so never retract one because its turn expired:
`settleRetained` compares unread turns with the load before the next turn, and an
expiry retracts only what the last ingestion receipt lacks.
The adapter makes imports and sends of one session take turns, as each opens it in
its own process.

`Agent.Replay` has optional hooks for agents that differ from Grok. `Read` replaces
the ACP replay with the agent's own record, for a replay that leaves content out;
live updates must then number messages as that record does, which `Update` can
arrange. `Check` refuses a session open elsewhere when the agent would not, and `Recheck`
repeats that once the session is open and right before the prompt.
`Configure` must return a `PartialConfigError` when an earlier step of a refused model
change was applied. The next message then needs an explicit model.
`Unsaved` keeps a new session open until its first prompt is recorded, because
closing it would lose it.

Grok does not list a session before its first prompt, so identity lookups use
ocman's binding first. RPC errors can contain prompt text: `failure` passes on only
known reasons. Tests replay recorded shapes from a fake agent and never run `grok`.
See `docs/platforms/grok.md`.

## Junie

`internal/platforms/junie` works like Grok, with `junie --acp=true` and
`acpexecution.Platform`. What differs was found with Junie 26.12.2 and is
undocumented by JetBrains:

- Nothing locks a session. `checkOpen` reads `$JUNIE_HOME/processes/*.json` before a
  turn and fails open, so a changed format silently removes the protection.
- `session/load` of an unknown ID creates an empty session in the user's home.
  Always check that the session directory exists first (`checkExists`).
- `--trust-project` is a user decision; pass it only for turns.
- `session/prompt` answers `cancelled` for failures too (`CancelledIsFailure`).
- `junie list-models` lists models the account can't use, under other IDs. Use the
  `model` option of a new session and delete that session.
- Model values can contain `/` and `:`, so `ResolveModel` keeps the `junie/`
  prefix. The reasoning level travels as `@effort=<level>`.
- Every command writes a log to the Junie home, even `--version`, so always set
  `JUNIE_HOME`. Never call `authenticate`: it opens a browser.

Tests use the fake agent in `agent_test.go` and never run `junie`.
See `docs/platforms/junie.md`.

## Kiro

`internal/platforms/kiro` works like Grok, on `acpexecution.Platform`: the user's
own home, settings and sign-in, history over ACP, a claim by the first message, and a
session loaded around each turn and closed afterwards. It differs in what Kiro does:

- `session/load` of an unknown ID creates an empty session. Never load one that
  is not in `session/list`: `HistoryConfig.ListedOnly` and `Replay.ListedOnly` check
  it, and a deleted session is reported as missing.
- A session open in another process loads, but its prompt is refused
  (`SessionHeldElsewhereError`). The turn then fails; the claim stays.
- `WorktreeRuntimeSessions` asks Kiro like Grok's, but falls back to ocman's records
  when Kiro is signed out (`errSignedOut`). Any other failure is an error.
- `CheckHome` stops a connection whose saved physical home is no longer the CLI's.
- Signed out, the handshake succeeds without `loadSession` or any session
  capability. `checkReady` turns that into a sign-in message.
- Message IDs and times are in `_meta.kiro`. Kiro stores the answers of one turn as
  several messages, so `origin` keeps only the IDs of prompts and ocman shows one
  answer, live and stored.
- `--agent-engine=v3` is pinned. V2 has its own store and cannot list sessions.
- Kiro accepts an unknown model without an error.

A permission request names only the call and a title; the shared backend adds the
command from the call Kiro reported before it.

The fake agent replays shapes recorded from Kiro CLI 3.14.0, including a signed-in
turn with a shell command. Images, reasoning and file edits have not been checked
against the real CLI. Tests never run `kiro-cli`. See `docs/platforms/kiro.md`.

## GitHub Copilot

`internal/platforms/copilot` runs turns like Grok, with the user's own home,
settings and sign-in, but its own history reader (`acpexecution.NewPlatformWithHistory`)
reads `session-state/<id>/events.jsonl`.
`copilot help config` documents that file and `@github/copilot-sdk` publishes its
event types. Do not use the ACP replay: it leaves out times, images, reasoning and
errors. Skip unknown events, and use no field that the SDK does not publish.

`record.go` and `liveUpdate` must number messages alike: everything between two
prompts is one message, without subagents (`agentId`). Copilot gives each model
answer its own message ID, and one more to its reasoning, so keeping those would
also reach the backend's limit of messages per turn.

Copilot does not refuse a session that is open elsewhere. `held` detects it from
undocumented `inuse.<pid>` files, so check it again when raising the version.
`AgentSessions` reads the Copilot home, also for open sessions without a prompt. A
failed turn ends as `end_turn`; the reason is only in the record. Model references
keep `copilot/`, because IDs of custom providers contain a slash. Tests use a fake
agent and never run `copilot`. See `docs/platforms/copilot.md`.

## OpenCode v2

Ocman requires OpenCode v2; there is no v1 code path. At startup
`requireOpenCodeV2` in `internal/app` disables the OpenCode platform with an
`opencode-unsupported-version` startup issue when the installed binary reports
v1; the doctor shows it. A missing binary is not refused.
`ocv2.WatchInstalledVersion` logs a downgrade below v2. Each machine checks its
own OpenCode. Tests stub `installedOpenCodeMajor` and never run the real binary.

- The rest of ocman speaks v1-shaped routes, events and rows.
  `ocapi.Auth.Transport` wraps clients with `ocv2.Wrap`, translating them into
  v2 `/api/*` calls. A server that does not answer `GET /api/info` as v2 gets
  requests unchanged; only test fakes rely on that.
- `ocv2.ConvertMessage` is the only v2-to-v1 message converter. HTTP, SSE and DB
  TEMP views in `internal/db/v2views.go` all use it. Preserve matching synthetic
  part IDs, `prt<msg suffix><index>`. Never introduce another converter.
- Ocman uses one `opencode serve` per machine, keyed by effective `OPENCODE_DB`,
  under `~/.local/share/ocman/opencode-v2[-<db hash>]`. Discovery resolves all
  directories to that machine port.
- When `app.sharesServiceDB`, use OpenCode's registered background service via
  `Host.useService` and `ocv2.RunningService`, not another server migrating the
  same database. Read registration from `~/.local/state/opencode/service.json`
  and credentials from `~/.config/opencode/service.json`.
- Track it as `ocruntime.KindService`. Never persist, stop or restart it;
  return `ErrServiceNotManaged`. Wait for a busy service, never duplicate it.
  Re-read registration after failed probes. Keep an inconclusively probed
  launched server instead of killing and relaunching it; retry its probe within
  `runningProbeBudget` before failing the caller. Never stop a healthy launched
  server automatically for a service registered later: OpenCode cannot refuse
  new turns. Warn instead; `/restart-opencode` switches, reaching connection
  runtimes through `hostsvc.RuntimeRestarter`. Gate stops on the outgoing
  runtime's own `ocruntime.IdleReader`, not browsing status, unless the user
  confirmed interruption.
  Ocman-chosen credentials use `ocapi.Auth.WithRegisteredService` so the
  service gets its own password per request; configured passwords and named
  connections stay static and fail closed.
- Otherwise generate the required password once and store it in state.db when
  none is configured. Follow-ups use the native inbox unless ocman's queue
  already contains messages. See [sessions.md](sessions.md).

## Runtime lifecycle

`EnsureProjectOpencode` on the owner's Host is the only launch path; every
project resolves to the machine-wide server described above.
`ocruntime.Runtime` abstracts `Launch`, `Probe` and `Stop`. Native hosting uses
`tmux -L ocman-agents -f /dev/null`, isolated from user tmux configuration.

- Allocate a free loopback port with `ocruntime.AllocateLoopbackPort`, then
  launch `opencode serve --port N`. Do not discover managed ports with `lsof`.
- Probe `GET {endpoint}/config` for 200, not merely an open listener. Collapse
  concurrent ensures per root with singleflight. Reuse healthy instances.
- Results expose `Endpoint`, `Port()`, `RepoRoot`, opaque `Instance` and
  `Launched`. Persist managed instances by canonical root in `managed_opencode`.
  Always re-probe on recovery. Discard dead rows; restart stops and relaunches
  under the same singleflight key, owner-routed locally or over gRPC.
- Gate managed launch UI on `HostCaps.Worktrees` (git plus `SessionLaunch`), not `Tmux`. `SessionLaunch` travels to older peers also as `opencodeLaunch`; keep that alias until the remote protocol version changes.
- Runtime lookup uses only the published machine server, which may be
  OpenCode's registered service.
  Never adopt external instances. Cache for ten seconds. Reserve `lsof` for
  development port cleanup.
- `opencode.Discovery` is owned by each adapter, not globally. The server wires
  Host hooks to that adapter so backend reload starts with empty discovery.

Tmux path-derived names must pass `tmux.ValidComponent`, `[a-zA-Z0-9._/~-]+`.
It excludes `:` to prevent target misrouting. User targets use `ValidName`,
`[a-zA-Z0-9._/~:-]+`. Tmux displays dots as underscores. Invalid derived paths
fail launch; do not silently sanitize them into ambiguous targets.
