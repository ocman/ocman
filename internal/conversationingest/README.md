# Conversation ingestion

This owner-local module populates the separate `state_conv.db`, which
serves settled conversation reads and analytics. Live command routing and
active-session streaming are unchanged.

## Source contract

Adapters optionally implement `platforms.HistoryReader`, with a credential-free
physical source identity, complete session inventory, and consistent full-session
snapshots. UI-filtered lists and paginated detail responses are not valid inputs.

- OpenCode inventories every source session. Metadata and content come from one
  read-only SQLite transaction. V2 reuses `ocv2.ConvertMessage`, preserves original
  native payloads, and retains unsupported/system messages as opaque records.
- Claude borrows the browsing supervisor's existing index. Inventory includes
  finished subagents. Full transcript snapshots use the existing converter and
  verify file size, mtime and identity before and after reading. A changed or
  malformed transcript fails the snapshot rather than publishing partial history.
- Codex inventories stored threads through a separate app-server and reads turns
  and items through its JSON-RPC history APIs. Its shared converter preserves
  the same IDs as live events; rollout files supply per-turn token accounting.
  The canonical Codex home identifies the physical source.
- History sources do not launch managed execution supervisors or call live mutation/lifecycle handlers.
  Remote adapters are not history sources. Each owner imports its own data;
  a hub does not replicate its remotes' history in this increment.

## Raw replay capture

Capturing replay input reads and compresses the complete source session, so it
is throttled per session (`replay_capture.go`). An import captures inline when
the previous capture is at least five minutes old. Otherwise it skips capture and
persists a `replay-pending/` source-state marker before committing content. A
one-minute check requests an ordinary import once such a session is due, which
captures the final state without needing another source change. Markers are
restored on restart and cleared after a capture is saved, the replay window has
passed, or the source session is gone.

## Identity and worker lifetime

The stable instance ID hashes the owner ID, platform type and physical source
key. Routing adapter IDs are separate. Several sources of the same platform can
coexist, including identical native session/message/part IDs.

The server builds the module before startup, registers it in `Server.modules`,
and joins `Run` before application cleanup closes the history database. Each
source gets one independent serialized worker. A failed source cannot rebind
another source or prevent its worker progressing. Source reads have deadlines and
shutdown cancellation; notifications perform no platform/database I/O.

Historical passes share one background slot across sources. The default
`BackfillDutyPercent` is 20: after each session, the importer rests for four times
the measured work duration, with a minimum 10 ms pause. This is a wall-time duty
cycle, not a machine-wide CPU cap. No transaction is held during the pause.
Live updates and requested conversation reads bypass the background budget;
waiting readers can interrupt the cooldown or another source's slot wait.
Already committed snapshots keep their checkpoints if the worker is cancelled.
A single snapshot still runs atomically, so its individual cost can cause a
short burst before the importer yields.

Live feed batches also serve queued explicit refreshes between sessions, rather
than letting unrelated live reads starve a new-row or rename acknowledgement.
Callers queued before a snapshot share its validation. Requests arriving during
that snapshot still require a later read; neither older reads nor another
source's receipts satisfy them. This does not preempt a single slow source read.

Detailed multi-instance discovery/configuration and UI remain separate work.
Current startup binds the local adapters already configured for this owner.

## Import and repair

Fresh sources persist `initial-import=pending` before importing content. After
the first complete successful pass, the optional `OnInitialImport` callback
performs owner-local first-import cleanup. Failures remain pending for retry,
including across restarts; existing source bookkeeping or content opts out.
The server injects `autoarchive.InitialImport`, which archives only Ocman rows
once per host/platform and never mutates native history. Feed, journal and
polling workers all use the same completion check.

Each worker picks one mode for its source:

- **Feed** (OpenCode v2, `feed.go`) follows the machine server's `/api/event`
  firehose. Each (re)connection catches up by comparing OpenCode's durable
  per-session event sequences with those already applied; live events read only
  the messages they name. It does not poll content.
- **Journal** (Claude, `journal_mode.go`) compares version hints once at
  startup, then targets only the sessions named by hook journal records.
  A subagent completion uses the optional `HistoryFamilyReader` to discover new
  children under that root, without inventorying unrelated projects. Sources
  without scoped discovery fall back to inventory hints, not forced rereads.
  Unassociated hooks also request hint discovery instead of full repairs. Claude
  resumes conversion at the last message group's byte offset, replaying that
  group for appended tool results and upserting only the transcript tail.
  Its shared index likewise persists last-group scan state and updates tail rows
  on append. Directory events are path-scoped; a five-minute recovery sweep
  covers missed events and unhooked external appends. Transcript progress and
  content commit atomically. Invalid cursors or
  detected replacements/truncations fall back to a full snapshot. The shared
  Claude index may still reindex the changed file to refresh its metadata.
- **Polling** (Codex, and OpenCode before its database is migrated to the v2 schema, `worker.go`) compares inventory version hints every
  30 seconds and reads only invalidated, new or re-hinted sessions. A full
  verification rereads every session every six hours (`VerifyInterval`).
  Known-session event updates skip inventory unless verification is due.
  Scheduled polls still inventory even when such updates are queued.

Full verification is manual-only for feed and journal sources. In every mode,
`ocman.session.*` change/activity/idle/status invalidations request repairs,
coalesced with a debounce. Invalidations that arrive during an import remain
queued. Queue overflow requests a repair of every session instead of losing
identities or allowing unbounded growth.

Live activity hints are separate from explicit repairs. Feed sources skip hints
and replayed events whose durable sequence is already applied; explicit repair
requests still validate the source even when its sequence has not advanced.
When a repair or explicit refresh overlaps a live event, the worker reads the
complete session before acknowledging it; named-message updates cannot satisfy
that repair because they may omit the completed reply.

Inventory versions are only hints. Verification catches old-message changes and
late imports that do not advance a session's timestamp. Persistent
per-session snapshot fingerprints use statev2 checkpoints to avoid rewriting
unchanged content, including after restart. The `history/snapshot-v1/` stream
names this normalization contract; incompatible normalization changes must use
a new version. Inventory for scan planning and feed catch-up, and the feed
sequence listing, each have a two-minute budget by default. Per-session reads,
including absence checks, retain a 30-second budget. There is no deadline for
the whole pass beyond caller cancellation.
Within a worker lifetime, interrupted source-wide scans skip sessions already
checked unless the inventory or an invalidation calls for another read. The
verification timestamp advances only after the scan finishes without failures
or deferred work. After a restart, unfinished verification can reread sessions,
but committed content and incremental checkpoints are not lost.

Drift is content that changed under an unchanged version hint (`drift.go`). The
`verify-drift` source-state value holds the sessions that drifted in the last
completed verification, with their version and consecutive pass count. A
`verify-drift-pending/` marker per session commits with its repair, so an
unfinished verification keeps its drift even after a crash. One transaction
completes a verification: it replaces the record, clears the markers and sets
the verification time. The summary is logged after that commit.

The importer reads the retained revision and checkpoint before taking a source
snapshot. One statev2 transaction commits normalized content, revision, fingerprint
and invalidation. A concurrent writer cannot be overwritten by a stale
snapshot. A commit conflict retries the session from a fresh snapshot, with a
bounded number of attempts. Failed reads, normalization or commits are retried;
progress is recorded only after success. Retrying sessions that already failed
records a new failed task only when the failure changes. A restart safely
revisits all sources using persisted progress.

A source not-found result can race deliberate cleanup of a temporary helper.
Ingestion confirms absence with a complete inventory before treating that read
as obsolete. It retains any committed content and resolves waiting refreshes as
not-found instead of leaving them to time out. Failed or deferred inventories
never authorize disappearance. Feed batches continue past individual failures;
retries preserve each unapplied event's sequence, message IDs and deletion flag.

Missing sessions are marked source-deleted only after a complete successful
inventory. Missing messages/parts are marked only from a successful complete
snapshot. All content remains retained.

Unresolved creation reservations defer only the affected identities. Adapters
return the resolvable inventory with `platforms.HistoryDeferred`; workers import
those sessions and report a deferred counter. Such an inventory cannot authorize
source-deletion markers or complete-history verification. A feed catch-up
whose only shortfall is such deferred identities does not repeat on the
failure backoff: live events and failed reads still retry promptly, while the
next source-wide catch-up waits from 30 seconds up to 15 minutes, checked on
the poll interval.

A feed read that fails for individual sessions, live or during a catch-up,
retries only those sessions, each with its own backoff from 100 ms to 30
seconds. Their changes and repair hints stay queued and other sessions keep
ingesting, but the source is not reported ready until all are applied. A failure
that lasts also requests a catch-up on the 30-second to 15-minute schedule
above, because only an inventory can prove that a session is not in the source.
(Re)connection, queue overflow, source-wide repair requests and source-level
errors still cause a full catch-up. Ordinary source errors still reject the inventory entirely. Project browsing uses committed
history immediately. Analytics also uses committed projections from initialized
local sources during incomplete or failing imports, without native fallbacks.
Its partial-data response header is diagnostic only; users inspect sync health
in Settings → System → Application health or Background tasks. Retrying ingestion
does not produce global import toasts or replace the application shell.

## Limits of this increment

Events are repair hints, not a lossless event archive. This module imports
committed platform history; transient streamed content absent from the platform's
durable history can still be missed. Supervisor acknowledgments are unchanged.
Direct event ingestion with persistence-before-acknowledgment remains necessary
before replacing platform-backed active conversation streaming.

No historical completion dispatches a queue message, routine, permission decision
or plugin action. The statev2 outbox contains history invalidations only. Future
completion reconciliation needs its own durable idempotency receipts.

Attachments and tool payloads are retained inline in normalized extensions for
now. Blob extraction, health endpoints, explicit backfill controls and reader
cutover are not included here.
