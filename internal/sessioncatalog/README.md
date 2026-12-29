# Session catalogue

`sessioncatalog` stores Ocman identities separately from native execution IDs
and conversation history. Its schema is registered in `server.ModuleSchemas()`
and lives in `state.db`. It does not launch agents or call platform adapters.
The original v1 schema is frozen. The append-only v2 migration preserves IDs,
bindings and creation receipts while upgrading earlier development layouts.

The canonical-core branch adds v3 legacy-deduplication markers and v4 canonical
remote metadata. `MirrorCanonical` stores an authenticated owner's ID without a
native execution binding on the hub. `GetCanonical` can read that metadata, but
`Resolve` cannot turn it into local execution authority. Native-link compatibility
and old creation receipts now live in `internal/platforms/owned`, not services.
Startup preparation completes the canonical cutover before enabling session
consumers. Legacy keys and creation receipts remain available for recovery.

## Current implementation

- `Reserve` persists `ocm_<uuid>`, the stable owning-machine ID, platform,
  directory, Ocman parent ID and origin before platform creation. Routine and
  factory origins require their routine/attempt ID immediately.
  Browser drafts supply `CreationIdentity.SessionID` so reservation preserves
  their existing ID. The owner still owns native binding and rejects identity
  collisions. The hub's `sessionlifecycle` draft receipt is not execution authority.
- A request key is unique within an owner. Replays return the same identity
  with `created=false`, including interrupted and failed attempts. A hash of
  the complete creation payload prevents changed execution settings from
  being treated as the same request.
- `Bind` attaches an owner/platform/source/native-ID tuple. The tuple is unique
  and immutable. A native session cannot be stolen by another reservation.
- `Attach` persists a returned native ID in `configuring` before permissions or
  linkage run. `Bind` completes it to `ready`. Interrupted configuration retains
  the native ID for recovery; confirmed disposal records a failure without
  releasing the native binding for reassignment.
  For integrations with `SessionCreationPlanner`, `Attach` records the planned
  ID before native creation instead. OpenCode V2 accepts that ID atomically;
  a lost response or a crash before POST can resume through an explicit keyed
  retry without allocating a different session. Configuration and application
  linkage must still finish before `Bind`; startup does not publish unfinished
  sessions or automatically retry prompts. Older unplanned creates and forks
  retain their explicit-reconciliation requirement.
- `Discover` imports external sessions idempotently. Existing bindings retain
   their origin. It defers unknown sessions in directories with pending creates,
   because native events may arrive before creation returns its ID. Metadata
   proven older than a reservation is not blocked by it. Incomplete identities
   are omitted from lists rather than failing unrelated rows.
- `Reconcile` batches discovery metadata, preserves native parent references
  when parents arrive later, and repairs the Ocman parent links atomically.
  Cycles fail without committing a partial hierarchy. Empty historical
  directories do not prevent identity backfill.
- The catalogue bootstrap inventories retained metadata during fenced startup
  preparation. It has no background runner, change cursor or retry buffer.
  Canonical ingestion adopts later metadata through the owning adapter.
- Discovery without a native creation time stores the discovery time and sets
  `created_estimated`. Rediscovery repairs neither. Consumers that need the real
  start, such as PR statistics, must treat an estimated time as unknown.
- `Resolve` requires an explicit owner and a ready binding. It never probes a
  different owner or falls back from an unknown Ocman ID to a native ID.

The owner ID is the persisted machine identity, not the UI's `local` alias or a
remote connection ID. Platform names are owner-local, not `r-<remote>:<platform>`
registry names. Source keys identify physical platform data stores. Callers
must use the same canonical directory representation for reserve and discovery.

`creating`, `configuring`, `ready` and `creation-failed` describe identity binding, not agent
execution status. Runtime status remains platform-owned. An uncertain creation
outcome stays `creating` or `configuring`; automatically replaying the platform call could launch
a duplicate. Recovery must find the native execution and bind it, or establish
that creation did not happen before recording a definite failure. A failed
reservation does not authorize another execution with the same request key.
Migration v7 repairs databases whose earlier metadata migration was recorded
without the `configuring` constraint, preserving identities, native bindings,
parent links, purge markers and creation receipts.

Adapters can report `ErrCreationRejected` only when rejection precedes native
allocation. Those reservations become `creation-failed` and stop deferring later
external discovery. Network failures and unmarked errors remain uncertain. The
provider protocol and authenticated remote RPCs preserve this explicit guarantee.
Metadata observed while a native binding is `configuring` stays in bounded retry
tracking until binding completes, without requiring another history update.
A creation still `configuring` a day after its last transition is no longer in
flight, since configuration and linkage take seconds. History inventories stop
deferring it and omit it, but never change its state: its outcome is still
uncertain, so an explicit keyed retry can recover and bind it later. History
also omits failed creations with a binding, like purged identities.

## Transport integration

Owner-local canonical adapters reserve before native creation and forks, attach
the native ID before configuration, and complete binding before publication.
`sessionsvc` coordinates application linkage and publication; it does not keep
a second creation reservation. Routine and factory origins travel through worktree requests
and remote RPCs. The remote owner applies the initial permission rules and
reserves the identity; the hub does not allocate another ID. Completed keyed
requests return the existing canonical ID without launching again. Unkeyed callers
receive a new request key for each invocation.

Public session lists, detail/creation responses, MCP reads, browser events and
feature stores carry canonical IDs directly. There is no HTTP/MCP projection
layer. Adapters translate native execution keys and events internally while
preserving message/part IDs and opaque payloads. Owner-scoped identity RPCs
mirror canonical metadata only, never another owner's native execution binding.
Unknown IDs, disconnected owners and inactive physical sources fail closed.
The gateway rejects raw adapters instead of discovering or mirroring native
bindings on their behalf. Legacy-link resolution still runs inside canonical
adapters, with physical-source and owner validation.

Startup migration preserves native-keyed state and receipts while rekeying
declared session references. Transport errors retain lookup causes and local
404/409 semantics. Task reads keep canonical IDs until owner selection;
explicit owners never use the native-only registry cache.
Legacy browser links resolve through `/api/session-identity` before loading
the conversation or attaching its stream. The capability is enabled by the
backend automatically, not an experimental setting.

Browser adoption relocates existing composer text and merges bookmarks and
failed-send recovery without overwriting canonical edits. It copies uncertain
first-delivery receipts without executing them, before first-delivery readiness
is published. Canonical routes and first-delivery reconciliation share the same
in-flight lookup and adoption. Receipts suppress duplicate legacy bookmark copies and prevent
reassigning those copies after a physical-source change. Unqualified native
browser state is not assigned to a remote owner with a colliding ID.

The versioned plugin `session.v1` execution protocol and its native correlation
receipts remain unchanged for in-flight completion compatibility. Plugin notice
links use the owned browser identity, or the application root if unavailable.
Changing the execution protocol's IDs requires a separate versioned migration.

This is not an idempotent start-and-first-message endpoint. Browser draft/start
receipts must be integrated before automatically retrying uncertain submissions.

Forks reserve the parent link before copying native history and include the
native fork point in the request fingerprint. Existing parents missing from
the catalogue are adopted from their owner-local summary without loading
messages. Remote forks reserve on the owner, not the hub.

Legacy routine/factory provenance is backfilled only for the selected physical
source. Native-only legacy associations cannot be safely attributed to an
inactive source with a colliding native ID. Pin, seen, archive, permissions,
queues and other native-keyed state are not rewritten or removed by indexing.

## Remaining work

1. Carry durable caller request keys through browser start and first-delivery
   receipts without replaying a first message. Reconcile interrupted native
   creation and configuration.
2. Historical identities belonging to inactive source installations are retained
   but cannot be rebound to the currently selected native source. A dedicated
   retained-source read flow can expose those without restoring live authority.

Browser draft persistence and asynchronous first delivery belong to
`internal/sessionlifecycle`. Their stable identity passes through reservations;
their durable receipt and queue gate do not live in the native binding catalogue.
