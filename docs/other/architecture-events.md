---
title: Session and event data flow
weight: 11
---

Part of the [architecture overview](../architecture/).

```mermaid
sequenceDiagram
    participant B as Browser
    participant S as server handlers
    participant Q as routines.Service
    participant R as Registry/Router
    participant O as Remote owner
    participant A as opencode adapter
    participant D as opencode.db / OC HTTP
    participant E as SSE broadcast
    participant I as state.db

    B->>S: navigation: GET /api/session/id
    S->>I: clear local session and project archive markers
    B->>S: archive: POST /api/session/archive
    S->>I: persist owner-qualified archive marker
    S->>E: ocman.session.changed (id, platform, archived)
    E-->>B: all clients update archive state and close the active conversation
    B->>S: GET /api/sessions
    loop each sidebar checkout owner
        B->>S: GET /api/git/info?dirs=...&remoteId=owner
        S->>R: Host.GitInfo on the owning machine
        R-->>B: owner-qualified branch/worktree status
    end
    S->>R: resolve platform/host
    R->>A: ListSessions()
    D-->>A: background /global/event prompts + terminal parts
    A->>D: SQL json_extract
    A->>A: overlay pending prompt registry
    D-->>B: JSON (status settled at query time)
    D-->>E: watcher observes message/part mutation
    E-->>B: /api/events: ocman.session.activity (id, timestamp)<br/>coalesced latest-wins, ≤1 per 300 ms window
    B->>B: patch activity label; keep completion order
    S->>S: sessionupdates coalesces bounded compact-row reads
    S->>E: ocman.session.changed (id, platform, revision, compact row)
    E-->>B: apply compact row without another sidebar/session read
    opt partial patch (status, title, archive)
        E-->>B: patch the listed row; re-read other session lists
    end
    opt unknown session, legacy owner, failed or overtaken compact read
        B->>S: one coalesced sidebar read, or owner-qualified session
    end
    B->>B: sort by completion; animate moved rows
    D-->>S: settled bash part containing git commit/push
    S->>E: ocman.git.command (session, owner, project, action)
    E-->>B: debounce matching PR/Issue refresh
    B->>S: GET /api/projects
    I-->>S: cached local projects snapshot
    S-->>B: cached projects JSON
    S->>D: background project aggregate refresh
    S->>I: persist refreshed snapshot
    E-->>B: SSE (ocman.projects.changed)
    R->>O: gRPC Session / SessionInfo / StreamEvents (remote only)
    O->>A: Session / SessionInfo / ProxyEvents
    O->>I: read owner-local approvals, interruptions and commit observations
    O->>O: inject persisted history notices,<br/>tee synthetic approval events
    O-->>S: owner-enriched JSON / framed SSE
    S-->>B: /api/session/id/stream: OCE frames mapped from owner SSE
    Note over S,Q: every 5 s: claim due routines
    Q->>R: ensure project instance and create fresh session
    R->>A: create session and send saved prompt
    Note over Q,A: poll linked session until it settles
    E-->>B: SSE (session.updated)
    A->>I: persist owner-local commit observations / MCP inbox send
    A->>I: create permission Inbox item; archive on resolution
    Q->>I: commit run outcome and Routine Inbox notification
    B->>S: GET /api/events on connect or reconnect
    S->>E: subscribe before sending Inbox reconciliation hint
    E-->>B: SSE (ocman.inbox.changed) on connect and changes
    B->>S: on stream open or window focus: retry failing visible polls
    B->>S: GET /api/inbox with If-None-Match when available; 10 s polling fallback
    S->>I: read current local state or owner-routed remote RPC
    S-->>B: current categorized JSON or 304 (reuse previous body)
    B->>S: REST Inbox mutations and session permission replies
    Note over B,S: inbox/notify event bursts coalesce;<br/>in-flight requests finish before one follow-up
    Note over S,E: queue snapshot invalidations coalesce;<br/>one owner-local read runs at a time
    B->>S: GET draft recovery before mounting composer
    B->>S: serialized PUT with If-Match and submit intent, then POST /start
    S->>I: persist complete first payload before acknowledgement
    S-->>B: 202 accepted, composer can clear
    B->>S: POST /api/session-drafts/{id}/messages
    S->>I: hold follow-ups in existing queue until first delivery succeeds
    B->>S: GET/DELETE/POST /api/session-drafts/{id}/queue[/item[/move]]
    S->>I: validate admission and read/edit held queue with committed platform
    S->>E: step progress via hostsvc.WithProgress
    E-->>B: SSE (ocman.session.start.progress)
    S->>R: deliver first prompt with FirstPrompt marker
    R->>A: preserve marker through owner routing
    A->>D: submit prompt, cold-start budget up to 60 seconds
    R->>O: replace managed OpenCode server
    O->>I: prepare a hidden interruption batch
    O->>O: stop the owned server
    O->>I: confirm history after successful stop
    O->>E: ocman.session.changed for affected sessions
```

- Initial prompt delivery carries a `FirstPrompt` marker through local and remote
  platform routing. OpenCode allows up to 60 seconds for cold project initialization,
  bounded by caller cancellation. Reads and follow-ups retain their 10-second
  timeout. Cancelled or timed-out prompts are not automatically resubmitted.
- Sidebar git reads batch directories per owner, independently of the active
  conversation. Query caches keep identical paths on different machines separate
  and retain still-requested same-owner labels while a directory-set refresh is
  pending. Closed mobile drawers pause these reads without clearing known labels.
- Inbox titles are indexed session-metadata reads on the owning machine,
  including native children. Remote owners enrich the existing Inbox RPC;
  the hub does not fetch a session list or transcript for a title. The app event
  stream subscribes before sending an Inbox reconciliation hint on each connect,
  so updates racing the snapshot can trigger a follow-up read. Each read checks
  current owner state. A matching validator returns 304 and reuses the previous
  body in browser memory; otherwise the hub sends current JSON. The 10-second
  poll still covers missed hints and writes that don't publish them. Notify
  snapshots carry owner-qualified prompt request IDs so a resolution received
  mid-fetch clears only that request, including a child's prompt surfaced on
  an ancestor. Periodic polling pauses in hidden tabs, but event refreshes
  remain active for background notifications.
- New conversations keep one `ocm_<uuid>` identity from draft through native
  binding. `sessionlifecycle` stores metadata, the accepted initial payload,
  setup steps and final delivery receipt in `conversation_draft` in state.db.
  IndexedDB remains the offline composer cache. Saving a draft launches nothing.
  Initial server recovery finishes before composer defaults or autosave mount.
  Saves serialize per identity and compare metadata revisions atomically. A save
  can replace an editable draft with no server text even if its revision is stale.
  Stale autosaves still conflict when the server draft contains text. An explicit
  Send may replace it if the server draft hasn't changed for at least five minutes.
  Conflict Retry previews both versions without advancing the local revision.
  Users explicitly keep local edits or restore the server text and selections;
  restoring advances the browser text fence before remounting the composer.
  A recovery route gate blocks mounting and autosave until the route matches
  the chosen server owner, directory, platform and title.
- The start endpoint acknowledges the committed payload before module-owned
  workers perform setup. The composer clears on that acknowledgement. It
  reconciles a lost initial response through the same idempotent admission before
  treating another Send as a follow-up. Admission and its receipt read commit in
  one transaction; failed receipt reads never leave unscheduled accepted work.
  The composer can queue follow-ups immediately. `queuesvc` fences every drain path until setup
  and first delivery succeed, then respects the first turn's actual busy/idle
  state. Restart marks uncertain work interrupted without replay. Explicit
  delivery retry uses an already confirmed native binding, never a new worktree.
- The draft ID also tags `ocman.session.start.progress`. Progress persists as
  well as streaming through SSE, so another tab or reload can reconstruct the
  launch timeline. The callback does not cross gRPC; the hub reports platform
  and worktree progress around a remote call. Timestamp and first prompt precede
  the Setup disclosure, which stays open while running or failed and collapses
  when complete. Completed setup remains under the first native user message.
- Draft sidebar rows use draft metadata rather than looking up an unbound ID as
  a native session. During setup, `sessionlifecycle` validates queue access against
  the accepted first payload and delegates held-queue reads and edits to
  `queuemod`. The committed platform overrides caller hints; reads do not require
  native binding or contact the owner. Established sessions retain the normal
  identity-checked queue routes and include native-held follow-ups.

- Only the first successful session-detail fetch after navigation opens a local
  session and clears its archive markers. Browser reloads and history restores,
  reconnects, refreshes, pagination and
  background inspections use `peek=1`, preserving archives made in another tab
  unless newer activity meets the configured resurfacing policy. Read-watermark
  updates and tab visibility changes do not clear the browser's archived flag.
  Restore detection also checks the document's initial browser history key, so
  leaving for another page and deliberately reopening the same session works
  across session-page unmounts and remounts.
- Archive and reopen requests broadcast an owner-qualified `archived` patch
  after persistence. An open archived conversation moves to the next visible
  session or an empty conversation on every client, including hidden tabs.
  Global stream reconnects re-read the active session with `peek=1` to recover
  an archive missed while disconnected.
- The local watcher broadcasts activity for identified message/part mutations
  on the shared `/api/events` stream. The sidebar updates known rows directly,
  fetching a single session only when it is missing. This avoids list refetches
  on each token. The server debounces these token-granularity events before
  fan-out: latest-wins per session, one full publication per 300 ms window, so
  identity lookup and revision stamping run per window rather than per token.
  Terminal activity types publish immediately; an in-flight publication is
  joined at shutdown and pending windows are dropped. The broadcast hub keeps
  the latest activity per session when a subscriber falls behind.
- Sidebar snapshot freshness distinguishes event classes. Committed HTTP
  mutations and events that make browsers recheck notifications immediately
  (attention, permission and question lifecycle, inbox/settings/projects
  changes) fence the cache synchronously before fan-out. Sidebar-streaming
  events (`ocman.session.changed`, sidebar callbacks) instead accumulate in a
  300 ms window that the first reader after it applies, so a burst costs one
  cold cache; a due bump is never extended by later events. A revalidating
  poll whose ETag names the warm body is answered with 304 without
  recomputing it, even while a coalesced invalidation is pending.
- Settled bash tools containing `git commit` or `git push` emit best-effort
  `ocman.git.command` hints on `/api/events`, including failed commands and
  commands without output. The payload carries `sessionID`, `remoteId`,
  `projectId`, `directory`, and `action`, never command arguments or output.
  The local headless watcher observes these without a browser or enabled
  permission judge. Remote hints are observed by the hub while feeding a
  remote session's conversation stream, using only the remote adapter's last cached session
  identity. Unknown identities are skipped; no transcript read or RPC delays
  the stream. The visible PR/Issue tab re-reads its lists after a 750 ms
  debounce, scoped by owner and project, including sibling worktrees and
  session-loading transitions. These automatic re-reads use the server's
  one-minute GitHub cache and never clear CI results; only the pane's Refresh
  button forces fresh lists and CI checks. Matching PR previews retain repository identity while
  metadata reloads. An overlapping hint cancels the obsolete request and starts
  a fresh lookup, so its late response cannot restore an old head SHA. Canonical
  repository links can also match before the initial metadata response arrives.
  This is a command-string heuristic, not proof that git succeeded;
  commands run outside agent bash tools are not observed.
- Rows sort by the exact maximum of `lastUserPromptAt`, `lastHaltAt`, and
  `lastTurnCompletedAt`, including terminal errors, with creation
  time as fallback and compound session identity as a deterministic tie-breaker.
  Tool-call steps, compaction and streaming do not advance that key. Worktree
  groups use the same order, with the main checkout first. Stale list responses
  cannot roll these timestamps backwards or merge different owners. User message
  events carry their stored creation time in an owner-qualified patch, so a
  mid-turn follow-up promotes its session immediately. Each owner records the
  first observation of a permission/question request in `state.db`'s existing
  KV table, alongside a per-session latest-halt watermark. Replays retain that
  receipt across reconnects and restarts; resolving a prompt keeps its timestamp.
  Native subagent halts also advance their top-level parent's watermark.
- Terminal status patches carry their platform. The browser fetches the exact
  owner-qualified session and validates its identity before applying completion
  metadata, bypassing a potentially stale global list snapshot. Older events
  with ambiguous owners trigger a list refresh without patching a guessed row.
- Committed observation checkpoints publish `OnSidebarChanged` after both SQL
  completion bookkeeping and the process-local live snapshot are ready.
  Prompt changes also notify native ancestors through owner/platform/source-scoped
  bindings, including prompt removal and connection loss; application links do not
  propagate prompts.
  `internal/sessionupdates` coalesces invalidations over a 20 ms coalescing window, admits at most
  128 pending identities and bounds each compact read to 250 ms. It reads one
  row per changed identity, not once per browser. Complete row events include
  creator provenance and PR-watch background work. Unsupported readers, overload
  and read failures retain the existing invalidation path. Runtime event producers
  never wait for these reads; immediate status patches remain immediate.
- Compact row events and partial patches share per-server revisions. Browsers
  reject duplicate/older owner-qualified events, and parked broadcasts retain
  the newer revision. Revisions are ordering fences, not contiguous replay
  cursors. Reconnects reset the fence and reconcile from durable state; the
  three-minute sidebar recovery poll remains. Complete compact events bypass
  sidebar list invalidation and the terminal-session peek; accounting and other
  server-backed lists retain their normal invalidation.
- Partial patches update a listed sidebar row in place and invalidate only the
  other session lists. The sidebar reads its list for unknown sessions,
  ambiguous owners and identity-only events, not for Inbox changes: prompt flags
  arrive as compact rows. When a newer partial event overtakes a compact row or
  the identity-only event of a failed row read, the browser and the parked-event
  merge drop its data but keep the request for a list read. That request also
  survives closing or unmounting the sidebar, until a later read starts.
- Owner-local sidebar/count readers share an immutable observation snapshot
  published only after successful checkpoint commits. Sparse reads bind its
  cached tuple encoding instead of reading observation/lease tables. Counts
  bind only busy sessions and pending prompts, including ancestor prompt rules.
  SQL remains authoritative for catalogue publication, user preferences, retained
  metadata and completion timestamps. Generations, expiry and disconnected
  background-task gates are unchanged; a new process restores no live authority.
  Dense snapshots use the existing indexed SQL joins: encoding stops at 1,000
  observations and readers cap JSON at 64 KiB, avoiding the measured dense-JSON
  regression. Checkpoint writes remain durable; this is not deferred persistence.
- The optional running-count query hook refreshes on session changes and stream
  reconnects, with a three-minute recovery interval rather than five-second
  polling. Current navigation has no production consumer of that hook; no
  permanent count worker or extra event connection is started for it.
- Sending a message updates sidebar activity optimistically. Queued messages
  wait until sent. Failed sends restore the old timestamp unless newer SSE
  activity has arrived. Accepted user prompts advance the attention key; queued
  prompts advance it only upon delivery. Reading alone does not change it.
  Reorders use a 180 ms native animation and respect
  reduced-motion preferences. Pinned ordering and manual project ordering remain.
- A changed session title (OpenCode auto-title, a TUI rename, another
  client) refreshes that session's list row, then broadcasts
  `ocman.session.changed` with `patch: {title}`. The sidebar and the open
  session's header apply it in place. For a subscriber that has fallen behind,
  the hub merges pending patches for a session so a later status patch keeps
  the title. If an identity-only change is involved, the pending event stays
  identity-only: it asks for a refetch, which a later patch cannot cancel. The
  open session re-reads its title on such an event and drops a response that a
  newer title event or fetch has overtaken. The hub keeps each session's events
  in publish order: once one is parked, later ones are parked behind it, and
  the writer takes buffered then parked events as one batch under the same
  lock producers use to decide between buffering and parking. The watcher publishes
  titles one at a time, so an older title is never sent after a newer one.
  During one publication, subscribers with the same parked change share an
  immutable merged patch. Different backlogs still merge independently. The
  fan-out reuses its subscriber snapshot storage without retaining disconnected
  subscribers between publications.
- Queue-change hints in a conversation stream run at most one owner-local
  snapshot read per session. Hints received during the read request one trailing
  refresh; stale results are not published. Detaching the stream prevents further
  refreshes or publication, and a failed read allows later hints to retry.
- Reconnecting and the slow reconciliation poll recover missed events.
  Sleep or a network change can leave a stream half-open, so it never
  errors and never reconnects. The browser therefore replaces both the
  global and the session stream when the user returns: the tab becomes
  visible after 30 s hidden, the browser comes back `online`, or the clock
  jumps while visible (the machine slept), or a request fails on a dropped
  connection (at most once per 5 s). Both streams also carry a named
  `ocman.keepalive` every 15 s, and the browser replaces a stream that goes
  40 s without one, including a first connection that never opened. The new
  stream's open runs the usual reconnect reconciliation and skips any
  pending backoff. The hub maps platform bytes into the conversation stream
  only as whole SSE frames, so synthetic events never land inside one.
- Always-mounted polls (plugin notices, UI and pages, machines, badge settings,
  inbox) use `resilientPolling.ts`: a request deadline, and an interval that
  doubles while requests fail, up to 60 seconds. When the global stream opens
  or the window regains focus, the mounted polls that are failing read again at
  once. A read in flight settles first and is repeated only if it fails. Hidden
  tabs wait until shown. Beta features poll through `startVisiblePolling`,
  outside the query cache, with the same backoff and recovery.
- The global stream has admission control: `/api/events` rejects a new
  subscriber with 503 while the hub already holds `maxBroadcastSubscribers`
  (64) subscriptions, so a reconnect storm cannot grow the per-publication
  fan-out without bound. Live subscribers are never evicted; the rejected
  tab treats the response as a closed stream and retries on its usual
  reconnect backoff. Rejections are marked expected backpressure, so
  request logging keeps them at DEBUG while genuine 5xx still warn.
- A permission reply that lands while the stream is down is never replayed.
  While a permission prompt is open, the page polls
  `GET /api/session/{id}/permissions?refresh=1&platform=…`. The `platform`
  parameter pins the owner, because a bare session id can resolve to another
  machine. `refresh=1` calls `Platform.RefreshPermissions`, which re-reads
  OpenCode's live list instead of ocman's observed-prompt cache, which the
  session stream can bypass. Remotes serve it over the `RefreshPermissions`
  RPC, and an owner without a live list fails instead of returning its
  cache. The prompt is dismissed only after two consecutive successful
  reads that omit it, and stays up whenever a read fails.

Ocman never persists session status. The live turn signal from the running
OpenCode instance decides whether a session is busy; the last stored message
row only settles which terminal state a finished session is in. Nothing is
written back to OpenCode's database.

Before replacing a managed server, its owner persists an interruption notice for
each active turn in `state.db`. Candidates come directly from the owner's session
table, including children hidden by the display list, and fresh lifecycle reads
select the affected turns. On v1, preparation resolves canonical managed roots
through the owner's local Host and persists membership by directory. Confirmation
reuses that membership and resolves only directories first admitted during the
scan or shutdown, saving those results too. External linked
worktrees belong to their main checkout; nested independent repositories do not.
Positively missing historical directories are excluded; permission, cancellation,
and inconclusive Git errors still block replacement.
On v2, every owner-local project belongs to the machine server.
The complete preparation batch commits before the
server is stopped, but stays hidden until Stop succeeds. An attempt-scoped
baseline records every settled status and latest message
identity. Failed-stop retries refresh that baseline after validating the original
runtime is still running; a durably stopped attempt
keeps its original evidence until confirmation recovers. Unchanged settled
history and manual aborts before the current stop are excluded. Immediately
before Stop, the owner revalidates lifecycle evidence and persists a separate
stop baseline, scan-start admission window, entry timestamp and original runtime handle. A crash between
shutdown and acknowledgment retains this evidence: recovery verifies closure
with the original handle before confirmation, even without an inventory row.
An inconclusive recovery probe blocks replacement. An explicit restart can retry
a failed Stop despite authentication mismatch only when the exact saved cleanup
handle has a matching warm authorization or managed inventory row, with a runtime
ID and the expected root. This never authorizes the unauthenticated endpoint;
automatic recovery stays blocked. Already-persisted aborts are excluded even
when the live status lags. An active turn may advance from its user message or
assistant step to an aborted envelope. New turns and sessions admitted after
the pre-stop scan starts may have envelopes older than the later Stop-entry
timestamp. Their creation is checked against the saved admission window, while
abort completion must still be at or after Stop entry. Manual aborts completed
before Stop remain excluded.
Confirmation commits before notices are broadcast, reading final owner-local turn evidence
after the old endpoint has closed, dropping normally completed turns and including
turns submitted during preparation. The new server is not launched or published
until that reconciliation commits; the stopped endpoint is the submission barrier.
Reconciliation has a durable candidate queue. Completed reads and directory
membership are checkpointed with short independent write budgets, including
when the callback's deadline expires immediately after a successful read.
Completed reads commit in pages of at most 64 candidates, flushing a partial
page on read failure or cancellation, to avoid a disk sync per session. Each
candidate carries its original baseline, so retries read pending pages instead
of decoding the entire historical snapshot again. Newly resolved membership is
saved before the lifecycle read, so a timeout in that read does not repeat git
resolution on the next attempt. The callback drains pages under its bounded
context deadline, with no session-count cutoff or forced extra request for the
final empty check. Deadline retries
resume the remaining queue after an owner restart without re-enumerating history,
repeating completed reads, or stopping the runtime again. Results remain hidden
until one SQL publication transaction commits the entire completed queue and
retires the stopped managed runtime row. Retirement happens before the same
transaction clears the original handle, so a crash or failure in the host's
later inventory cleanup cannot make a cold owner reuse the stopped endpoint.
A persisted handle must match the inventory row; a newer runtime or another
root is preserved. Legacy confirmation retires its pending root under the
same owner-root serialization and does nothing on an already-confirmed replay.
A failed stop preserves the old instance and
aborts replacement; a missing managed tmux session is considered stopped only
when its endpoint is also gone or positively belongs to another instance. The
durable runtime handle and pending evidence remain available until confirmation
succeeds, so a failed confirmation can be retried after an owner restart.
History reads restore confirmed notices, including
after a follow-up or an owner reconnect. An unfinished turn whose process has
already disappeared receives a durable notice when its history is read. These
are history entries, not persisted session status. A health-check timeout,
cancelled probe, reset/EOF transport failure, HTTP 429 or HTTP 5xx fails the ensure request without stopping
the shared server. A definite failure or an explicit restart logs the reason
at warning level before replacement. Follow-ups are never replayed automatically.

Cleanup handles and routing authorization are separate. Only a successful probe
authorizes a machine endpoint, and that proof is process-local. An inconclusive
probe preserves an endpoint only if this owner process previously validated it;
a cold durable handle alone authorizes nothing. Identity rejection or successful
Stop revokes authorization even when the cleanup handle remains for recovery.
Startup and minute health scans update this proof in the background. Runtime
lookup reads it without probing other servers, and a successful launch invalidates
discovery before session creation continues.

The local projects index uses stale-while-refresh persistence. Both the saved
snapshot (`projects_cache`) and the totals come from the history store,
`state_conv.db`. On startup the server hydrates the last snapshot; a request
receives that snapshot immediately while the totals refresh in the background.
Totals add up the `analytics_session` summaries, one row per session with its
message count, and do not read messages. A changed result is persisted and announced over global SSE so
TanStack Query refetches the authoritative list. Remote inventories and archive
overlays remain live and are not stored in this cache.

Every history commit makes the snapshot outdated, and every announced change
makes the browser read again. Commits do not start a refresh themselves; a read
that finds newer history does, if the previous refresh began at least 10 seconds
ago. Otherwise that read arms one trailing refresh for the end of the interval.
If a refresh is still running then, the trailing one waits another interval and
is dropped when the running one already covered the newer history.

The first load, a session created through ocman and callers that wait for a
refresh skip the interval. So does a commit in a directory the
snapshot does not have yet. A read during the interval starts one shared
background check for such commits in `change_outbox` and returns without waiting.
Each history version is checked once per snapshot; a failed check is retried by
the next read. Pruning can remove the row first; the project then appears with
the trailing refresh.

Ocman owns routine state. The Routines page creates, edits, soft-deletes, and
starts routines over REST. Manual and scheduled paths first claim an immutable
run snapshot in `state.db`, then create and prompt a fresh session through the
shared session service. The run stays active until that session settles. The
same row stores success or failure, any error, and the session link shown in
history.

Remote commit observations stay on the owner. The hub neither writes raw remote
tool output to its state database nor appends hub-local observations to a remote
Session Info response. While connected, the existing proxied session event
stream triggers the browser's debounced Session Info refresh. While
disconnected, the owner can continue capturing independently; the hub follows
its normal unavailable behavior and reads the persisted owner records after
reconnect. Neither side reconstructs missed observations from transcripts.
