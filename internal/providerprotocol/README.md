# Internal backend protocol

A **platform** is the coding tool that owns a session, such as OpenCode or Claude
Code. A **backend** implements that platform through this socket protocol. A
**model provider** supplies the LLM, such as Anthropic or OpenAI.

The Go handshake field is `Hello.PlatformID`. Its legacy JSON key `providerId`
identifies the platform, not a model provider. The `providerprotocol`,
`providersupervisor`, and `platforms/provider` package paths, `ocman provider`
command, and persisted provider names are retained for compatibility.

HTTP/1.1 with JSON bodies over an owner-local unix socket. Requests and responses
use the exported DTOs in `protocol.go`; request field spelling follows those
shared DTOs. No credentials are exchanged. The runtime owns socket permissions.
Negotiate `/hello` before other calls. Only version 4 is accepted; an explicit
`VersionError` signals runtime management to drain before replacing a backend.
Version 2 publishes exact (escaped) prompt patterns, see below, and answers a
reply the agent received but could not record with 503 `reply_unrecorded`;
version 3 marks replayed lifecycle events of acknowledged turns. Version 4
supports adopting external Claude sessions and advisory owner observations;
older supervisors are replaced once idle so new sends cannot reach the old
read-only behavior. A draining
version-1 supervisor sends raw tool arguments, which the adapter escapes on
arrival, and its generic 503 may follow a delivered reply, so the adapter
reports `ReplyOutcomes` false and the auto-approve pipeline leaves its
prompts to the user.

| Method and path | Request / response |
| --- | --- |
| GET /hello | `Hello` |
| GET /sessions?directory=&since= | `[]Session`, since is Unix milliseconds |
| GET /sessions?live=1 | `[]Session` with only id, status and resetsAt: the statuses this process settled |
| GET /sessions?runtime=1&directory= | `[]Session` owned by this supervisor, including read-only native children and pre-transcript sessions; excludes status-only helper observations. Older supervisors ignore `runtime` and return their ordinary session list. |
| GET /sessions/{id}?limit=&offset= | `SessionDetail`, message paging |
| GET /sessions/{id}/lifecycle | `SessionLifecycle`, bounded read |
| POST /sessions | `CreateSessionRequest` / `CreateSessionResponse` |
| POST /sessions/{id}/fork | `ForkSessionRequest` / `CreateSessionResponse` |
| POST /sessions/{id}/rename | `RenameSessionRequest` |
| POST /sessions/{id}/auto-title | `RenameSessionRequest`, only changes an owned session with no custom title; requires `autoTitle` |
| POST /sessions/{id}/compact | `CompactRequest` |
| POST /sessions/{id}/abort | `AbortRequest`, optional `TaskID` stops only that background task and requires `backgroundTaskStop` |
| POST /sessions/{id}/send | `SendMessageRequest` |
| POST /sessions/{id}/claim | Grok, Junie, Kiro and GitHub Copilot only: `ClaimRequest`, the first message to a session started outside Ocman, with its own directory. The backend owns the session once the agent opened it; a session that cannot be opened leaves no record |
| POST /sessions/{id}/command | `ExecuteCommandRequest` |
| POST /sessions/{id}/shell | `RunShellRequest` |
| GET /permissions?sessionID= | `[]LivePrompt`, reconciliation only |
| POST /permissions/{id}/reply | `RespondPermissionRequest` |
| GET /questions?sessionID= | `[]LivePrompt`, reconciliation only |
| POST /questions/{id}/reply | `RespondQuestionRequest` |
| POST /questions/{id}/reject | `RejectQuestionRequest` |
| GET /sessions/{id}/native-permission | Optional `nativeAutoPermission`: `NativePermissionState` |
| POST /sessions/{id}/native-permission | Optional `nativeAutoPermission`: `SetPermissionRulesRequest` with only `NativeMode`; rules are unchanged |
| GET /sessions/{id}/native-work | Optional `nativeWork`: `[]NativeWork`, the platform's own schedules, timers and loops for the session; an error when they cannot be accounted for |
| POST /sessions/{id}/native-work | Optional `nativeWork`: `StopNativeWorkRequest`; 204 only once the named work no longer runs. Usable while draining |
| GET /catalog?directory= | `DirectoryCatalog` |
| GET /events?after= | SSE, described below |
| GET /sessions/{id}/snapshot | `Snapshot`, current v1 upserts plus cursor and single-use lease |
| POST /sessions/{id}/ack | `TurnAck`, exact completed `session.idle` sequence; 204 |
| POST /sessions/{id}/history-confirmed | Optional `historyConfirm` capability: `HistoryConfirmation` of durably committed message IDs and part-content digests; reclaims matching settled child views, never acknowledges turns; 204. |
| POST /drain | `DrainState`, stops new turns before reporting whether all sessions are idle |
| POST /drain-idle?token= | `DrainState`, stops admission only when already idle; active turns, admitted requests, limited sessions and pending prompts refuse culling |
| POST /resume?token= | `DrainState`, restores admission only for the matching cleanup pause |
| GET /account | `Account`; see below for the errors |
| POST /hooks | `HookEvent`, external-session status and advisory ownership; optional `pid` and `managed` identify the originating process; 204 |

`Account` optionally includes platform-reported `budgets` in USD alongside
subscription type and rate limits. Missing budgets mean no budget information
was reported, not an unlimited or zero balance. An empty `rateLimits` means the
read worked but there was nothing to show. `GET /account` answers 501 when the
platform cannot report usage and 404 when it is signed out. Any other error is
temporary, so callers keep the last reading. This additive field does not
change protocol negotiation and never contains provider credentials.

Optional Platform capabilities also support GET `/sessions/{id}/changes`, GET
`/sessions/{id}/info`, and POST `/sessions/{id}/move` using the shared Platform
DTOs. Mutations with no response return 204. Errors return JSON `Error`; 404 means
not found, 409 busy, 501 unsupported. Other 4xx errors retain the backend's
message. An answer whose event would exceed the size limit is refused with 413
before the agent sees it, so the prompt stays answerable. Supervisors of earlier
builds deliver it first and then answer `reply_unrecorded`. A prompt reply the
agent received but whose event the backend could not record is 503 with code
`reply_unrecorded` (`platforms.ErrReplyUnrecorded`): the decision took effect.
Those earlier supervisors also retry that event. Unsupported methods must be gated locally using `/hello` capabilities.

Create/fork rejections known to precede allocation include error code
`creation_rejected`, independently of their HTTP status. Adapters preserve it as
`platforms.ErrCreationRejected`. Without that explicit guarantee, even an error
response leaves allocation uncertain. Older supervisors omit the code and remain
conservative; clients must never infer safe replay from a status alone.
Composer gates creation and sending; rename and account have additional
protocol capability flags. Rulesets live in ocman (`provider.Rules`), not in
backends, and no backend holds a native follow-up queue: `SendMessageRequest`
with a `Delivery` is unsupported. Lifecycle reads are required. Browsing reads
(`GET /sessions?directory=` and `GET /sessions/{id}`) are served
only by backends whose platform browses through the adapter; Codex reads its
own app-server instead and answers them 501. Codex's `GET /catalog` returns only
cached ACP command announcements for the requested directory; it never starts
execution. A null command list means no announcement yet, while an empty list
means the adapter explicitly cleared it. Models and skills still come from the
read-only app-server.

Busy responses preserve the backend's user-facing message. A 409 with code
`session_owned_elsewhere` is a definite rejection before turn admission. It
permits bounded recovery only after verifying an idle managed owner for the
same native thread and source key. Other busy or transport errors never permit
automatic replay.

Idle culling uses the optional `/drain-idle` route rather than `/drain`. A random
token scopes each cleanup pause and its rollback; replacement `/drain` clears
the token, so rollback cannot undo replacement. `/hello` exposes an optional
`idleDrainToken` while paused, letting the owner recover interrupted cleanup on
the next Ensure, including after a dashboard restart or lost response. Rollback
uses a bounded context independent of the cancelled cleanup request. Cleanup
and Ensure hold the owner's per-project lock, so a reconnect cannot resume a
cleanup pause between the idle drain and Stop. Older
supervisors that reject idle draining stay running until replaced normally.

Durable SSE frames carry `id: <positive uint64>` and `data: <Event JSON>`. `after` is
exclusive and defaults to 0. The sequence orders all sessions on this socket,
so one cursor can replay all sessions. A backend must not reuse a sequence
within a supervisor lifetime. The runtime must create a fresh adapter when it
replaces the supervisor. Comment heartbeats keep an idle stream alive.
Frames are limited to 8 MiB. A replay must retain the initializing
`message.part.updated` before a part's deltas, so replay reconstructs the part
rather than appending to the browser's REST snapshot. While a part streams,
backends publish only the added text as a delta and keep the whole part in their
snapshot. They publish the whole part when it is new and when it completes. A
delta extends the last published version, not the last chunk, so a publish that
failed loses no text, and is chosen in sequence with turn resets. Codex sends the
whole, truncated part again once it exceeds half the frame limit. Event properties are the existing OpenCode v1 shapes for `message.updated`, `message.part.updated`, `message.part.delta`,
`session.status`, `session.idle`, `permission.asked`, `permission.replied`,
`question.asked`, `question.replied` and `question.rejected`. Status also allows
`limited` with `resetsAt` in Unix milliseconds. Interrupted prompts are removed
by a replied event with a cancelled reason.

Backends may also publish `ocman.session.background` with
`{sessionID, count}`. This is an absolute nonnegative count of tracked background
tasks, not a delta. A leased browser snapshot includes the current count, zero
included; foreground `session.idle` does not clear it. Optional `tasks` entries
carry `id`, `description`, `kind` and `lifecycle`. `lifecycle: "service"` explicitly
declares persistent work; missing or unknown values mean a finite task. Service
classification affects completion-based archive resurfacing, never foreground
status or queue ordering. User overrides are persisted by the owning ocman
instance, separately from the native declaration.

ACP-backed providers may publish `ocman.session.reported_usage` with
`{sessionID, used, size, observedAt, cost?}`. The owner watcher stores the
snapshot before advancing its replay cursor. `cost` is an optional cumulative
amount and currency or credit unit, separate from message accounting. A
context-only update keeps the most recently reported cost.

`ocman.session.notice` carries a live ACP notice on a bounded in-memory feed,
separate from the sequenced spool. Only `/events` clients that opt in with
`notices=1` receive these frames without an `id`. Legacy readers and headless
consumers receive only sequenced frames. Notices are not replayed or added to
history and do not advance the browser cursor.

`ocman.session.plan` carries an ACP checklist or Markdown plan replacement or
removal. The headless consumer stores updates per physical source, session and
plan ID before advancing its replay cursor. Session Info reads the latest
plans from that store, separately from tool-call todos and chat history.

`ocman.session.prompt_suggestion` carries `PromptSuggestion` (`sessionID`,
`text`), a guess at the user's next message. The supervisor keeps the latest one
for browser snapshots until the session's next turn starts; empty text withdraws
it. It never enters conversation history. Backends ask their agent for
suggestions only when `promptsuggest.Enabled` says the machine's setting is on.

`ocman.session.compaction` carries an ACP context-compaction patch or summary
chunk. The owner watcher stores it before acknowledging the provider sequence.
Session detail returns a bounded set of recent entries separately from paginated messages.

A permission prompt's `patterns` and `always` use OpenCode's wildcard syntax
plus one escape (`ExactPattern`, `PatternValue` in `pattern.go`): a backslash
before `*`, `?` or `\` makes it literal. A backend publishes a call's
argument as an exact pattern, so "Allow always" grants that call only.

A headless reconnect re-delivers still-pending prompts under new sequences;
that re-delivery does not reopen a turn whose idle edge was already published.
A prompt resolved after its turn was acknowledged keeps its ask in the spool
until a later acknowledgment, so a consumer replaying the resolution has the
prompt's metadata. The lifecycle events (`session.status`, `session.idle`) of
that acknowledged turn are still in the spool: the headless stream sends them
with `acknowledged: true`, and the adapter rebuilds state from them without
running turn-end side effects (queue drain, routines, prompt pipeline).

The adapter's `WatchEvents(ctx)` is the headless, reconnecting consumer. Install
the shared lifecycle sink first and `SetEventHandler` for the headless prompt
pipeline. `ProxyEvents` replays v1 payloads to the browser for its session from
sequence zero, covering changes between the REST snapshot and connection.
Prompts already consumed by the headless watcher come from the current pending
cache on connection rather than being replayed into the judge. Both update instance-local caches, with sequence
deduplication for sink delivery. Pending lists are read from those caches;
explicit refresh operations reconcile them with the backend. Session ownership
is learned from listing, details, creation and events without network calls from
`Owns`. Session-scoped catalogs resolve the cached directory, fetching detail
only when it is unknown.

Claude agent tasks publish `session.created` with their actual native parent,
then child `session.status` busy before forwarded messages. Their runtime detail
can seed history ingestion before a transcript exists. Completion publishes a
child idle edge independently of the parent, with error or interrupted status
first for failed or stopped tasks. Non-agent background tasks are not sessions.

Backends advertising `capabilities.replay` implement explicit turn acknowledgment
and snapshot leases. This is an additive extension supported on both internal
versions 1 and 0; a backend without this capability retains the legacy stream
behavior and must not truncate its spool. `/drain` is a version-independent
runtime control, including on supervisors outside the negotiated version range.
It remains available during draining, as do permission/question replies and abort.
Busy, waiting and limited sessions are not idle. These, with `GET /hello`,
the `GET /permissions` / `GET /questions` reconciliation lists and the headless
event stream `GET /events?consumer=headless&after=<n>` (SSE `id:`/`data:`
framing; of its events only `permission.*` and `question.*` are read), are the
version-independent routes: while an out-of-range supervisor drains, the
dashboard reaches it only through them (`provider.NewDraining`). Its prompts,
including ones asked later in the draining turn, are pushed to the prompt
pipeline (rules, judge, Inbox) and to the session's browser stream, never
polled, so they stay answerable and the drain can finish; turns are not
acknowledged. A supervisor launched with
another launch configuration (CLI or Claude config, `BackendRuntime.Identity`)
is drained the same way with its regular adapter. Their shapes must not change
between versions.

Only the headless watcher acknowledges turns, after applying their terminal event
to the lifecycle and prompt handlers. Failed acknowledgments retry on reconnect.
An acknowledgment cannot target an unfinished event and is idempotent. The
supervisor retains whole turns, including part initialization, until completion,
acknowledgment and all attached replay consumers have passed their end. Pending
permissions and questions prevent truncation.

For browsers, `ProxyEvents` takes a fresh snapshot containing v1 upserts for the
session's current messages, parts and status, plus unresolved prompts. It writes
those upserts before attaching to `/events?after=<cursor>&lease=<lease>`. The
snapshot's cursor is captured under the same lock as publishing and the backend's
state update. The single-use lease pins intervening events for 60 seconds; expired
leases return 409 and require a fresh snapshot. Each tab has its own lease. This
repairs a stale REST snapshot even if an earlier turn was already acknowledged
and truncated, without appending historical deltas to that snapshot. Headless
connections use `consumer=headless`; unresolved requests at or before their
cursor are reissued with a new sequence so adapter dedup does not drop them.

Backend turn-start handlers call `Supervisor.BeginTurn` synchronously before
scheduling asynchronous child work or returning success. It records busy under
the same lock as `/drain`, rejecting a start once draining begins. Publish the
terminal idle event only after that child's turn has actually finished.

Rules are decided by ocman, never evaluated in the supervisor. The rules endpoint
is a transport for the authoritative ruleset, not permission evaluation. An
adapter given an ocman-owned `Rules` store (`SetRules`, used for Claude) serves
rulesets locally and answers rule-decided prompts itself before they reach its
pending map, its event handler or a browser stream; such a backend may answer
the rules endpoints with 501.

Claude supervisors advertising `nativeAutoPermission` also register SDK
`PreToolUse` callbacks. They publish ordinary permission events with
`metadata.ocmanPreflight=true`. On these events no matching ocman rule means
continue to native permission evaluation, while explicit ask/deny rules still
apply. An approval returns an empty hook result, never a native allow; a rejection
returns a `PreToolUse` deny. Missing owner rules reject the callback. Unanswered
callbacks stop their child before the CLI hook timeout. Native mode is persisted
as launch state, not as an ocman permission ruleset.

The browser writes `PUT /api/session/{id}/native-permission-mode`; remote owners
receive the distinct `SetNativePermissionMode` Call method. Do not send native
changes through legacy rules mutation routes: an older owner would ignore the
new field and interpret it as a rules reset instead of rejecting it.
