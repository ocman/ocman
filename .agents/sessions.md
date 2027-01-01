# Sessions, worktrees and turn lifecycle

## Creation and drafts

Read `internal/sessionlifecycle` for prepare/start and first delivery, and
`internal/sessionsvc` for shared REST/gRPC session mutations.

- Include the Ocman `session_id` on session-scoped log entries whenever it is
  known, including an allocated draft ID before native binding. Log native
  helper IDs in a separate field such as `helper_session_id`; omit unknown IDs.
- New conversations allocate an Ocman draft ID and use `/session/{id}?dir=…`
  before native setup. `sessionlifecycle` persists their metadata in state.db.
  Saving a draft never launches a platform or creates a worktree. Legacy
  `/session/new?dir=…` drafts retain their existing recovery path.
- `/api/sessions/prepare` gets catalogs through `Platform.DirectoryCatalog`,
  owner-routed through the remote `Call` RPC. It never launches OpenCode:
  use an existing instance or historical models. Submission waits for catalog
  preparation; failures have a visible retry.
  The composer requests `selectedOnly` for this gate, then loads the full model
  inventory from the cache (`modelsOnly`) independently. Optional results enrich the picker without changing
  the prepared defaults or blocking submission; owner changes cancel both reads.
- Model pickers read the backend cache (`internal/sessionmodels`), through
  `/api/session/{id}/models` or prepare's `modelsOnly`, and read again on
  `ocman.session.models`. Add no model list cache to the browser. Never use the cache
  to decide defaults, submission or whether a model can run.
- Worktree eligibility reads git info, the owner's worktrees and verified base
  ref. Linked worktrees, non-repositories and repositories without a usable
  commit use the current checkout. Prefer the remote-tracking default, then its
  local branch, current branch or detached HEAD. Never assume
  `main`. Fully qualify named refs. Git probe errors remain retryable errors,
  not missing commits.
- New worktree branches discover and fetch the origin default at creation when
  no base is selected. Explicit remote-tracking bases are fetched too. Default
  discovery and fetch share a two-second budget, fetching the cached default
  concurrently with live default discovery. Slow or failed refreshes fall back
  to the locally available base; explicit local refs/commits
  and existing branches or worktrees are never updated automatically. Local-only
  repositories need no fetch.
  Without origin, use the sole remote or skip refreshing if ambiguous. Explicit
  remote-tracking bases must still exist locally when refreshing fails.
- Machine selection changes the route only. Each draft retains its `draftId`
  query parameter and `draftKey`. Prepared local conversations appear in the
  sidebar before sessions exist.
- IndexedDB `ocman.drafts.v1` is the offline composer cache and owns legacy
  start receipts. New draft lifecycle, accepted initial payloads, setup progress
  and delivery outcomes live in `sessionlifecycle`'s `conversation_draft` table.
  Keep native binding separate in `sessioncatalog`, passing the same ID through
  `CreationIdentity.SessionID` on both local and remote worktree starts.
- Plugin UIs hand prompts over only through `@ocman/plugin-ui`
  `useSessionDraft`, which validates the project and calls
  `seedConversationDraft`: one transaction that refuses existing identities.
  It never starts or sends; the user submits from the composer.
- `composerDraft` and `newConversationDrafts` keep synchronous snapshots hydrated
  before render in `main.tsx`, which stops waiting after two seconds. Until
  `lib/draftHydration` settles an empty snapshot means unknown: put draft editors
  behind `DraftHydrationGate` and await `pendingDraftHydration()` in other writers. BroadcastChannel triggers re-reads across tabs.
  Text revisions only grow and reject stale autosaves. Attachment snapshots use
  Zustand so pending image reads survive reopening. Tests use fresh fake
  IndexedDB per case through `vitest.setup.ts`.
- `/api/sessions/start` receives directory, owner, platform, worktree, title,
  prompt and send data. Explicit owner is authoritative. Derive omitted platform
  from it and reject mismatches before launch. Apply owner/project quick-setting
  permission defaults before publication and first prompt; an explicit
  `permissionRules` from the composer's mode picker replaces them, and its
  absence means Default. Selecting YOLO or saving it as a project default needs
  no extra confirmation; existing sessions keep their rules.
  Initial agent/model/reasoning travel in `CreationIdentity` across owner routing.
  OpenCode applies these and configured permissions in its native create call;
  only an acknowledged `ConfigurationApplied` receipt skips the rules fallback.
- Worktree starts create owner-local `session-<id8>` without an LLM in the first
  message path. Current-checkout starts use the directory's project instance.
  Full Git checkouts have a separate two-minute budget, not the 15-second
  worktree metadata-command limit; caller cancellation still applies.
  Plain prompts deliver server-side in the same request, returning
  `firstMessageSent`/`firstMessageError`. Custom slash commands and shell inputs
  run client-side on the created session; ocman built-ins need an existing one.
- Show the first prompt and server progress while starting. Progress SSE events
  are `ocman.session.start.progress`, tagged with `startId`, through
  `hostsvc.WithProgress`. Context progress does not cross gRPC; the hub reports
  remote worktree progress around the call. Show parallel steps together.
- Lock only the in-flight persistence request. After the backend acknowledges
  the complete first payload, clear the composer and accept held follow-ups
  through the existing queue, without waiting for setup. Freeze machine and
  target after admission. Queue drains, including idle events, must respect the
  setup/first-delivery gate. Never replay uncertain setup after restart. An
  explicit first-delivery retry uses the confirmed session, never allocation.
  Explicit setup retry requires a persisted pre-allocation failure checkpoint
  and keeps the same ID, submitted payload and held queue. Remote worktree
  aggregate errors do not prove allocation was avoided. Failed messages stay
  visible and copyable; long error details start collapsed.
  Legacy browser start claims still prevent duplicate submission across tabs.
- Keep one sidebar row keyed by the Ocman ID through draft, setup and native
  binding. Render timestamp, prompt, Setup, then conversation. Setup is expanded
  while running or failed and collapsed when complete, including after reload.
- A message with its inline images is bounded by `httpx.MaxSendMessageBody`,
  mirrored by `MAX_MESSAGE_BYTES` in `lib/sendRefused.ts` and allowed through by
  the remote gRPC limit. Change them together. Senders serialize
  with `messageBody`, which refuses an oversized request before upload; a size
  refusal is final, so never queue, replay or offer Retry for it.
- Failed first sends retain the whole payload in shared in-memory `failedSends`.
  The capped localStorage copy is best-effort; quota errors cannot erase live
  recovery. Non-image attachments remain browser Files until creation, then
  upload before send. Upload through `Host.SaveComposerAttachment` to the owner's
  cache; remote uploads stream over gRPC and return owner-local paths.
- Upload, command, shell and delivery failures use child-keyed `firstSubmission`
  with visible retry, never overwrite the child's draft. Block follow-ups until
  first delivery finishes; keep permission/question controls available.

## Worktrees and permissions

The composer's New worktree target and the project Worktrees view use `<repo-parent>/.worktrees/<repo>/<slug>/`.
Do not create a per-worktree tmux instance. See [platforms.md](platforms.md) for
runtime sharing and `spec/worktree-sessions/` for design history.

- Name a new worktree in the background through OpenCode's `title` agent using
  `small_model` when configured, otherwise the title agent's selected model,
  and delimited branch-naming instructions. Slug the title
  into `git branch -m`; keep the path. Failure preserves the provisional name.
  Keep the session's default title for native first-message naming, not the
  branch name. Hide the helper session titled `(worktree-name subagent)`.
- `parentSessionId` on create-and-launch only selects the parent's platform.
  Never copy approvals, rules or permission modes to worktree or child sessions.
- Option/Alt+Shift+C creates a child draft through `POST /api/session-drafts`.
  Its parent lives in server-owned columns outside editable metadata and becomes
  a `creator` link before first delivery. It never grants permissions.
- Record AI and user approval provenance, including one-time decisions and
  original metadata, for command footnotes.
- Nested permission/question prompts resolve to the top-level ancestor through
  recursive `db.GetSessionParentIDs`, including native or deeply nested subagents,
  so the visible session row remains actionable.

## Status and snapshots

`db.SessionStatus` and the TypeScript union are closed sets: `busy`, `waiting`,
`done`, `error`, `interrupted`. `db.SettleSessionStatus(turn, live, inferred)` is
the single decision point. Running status comes from the agent lifecycle, never
stored-message guesses.

- OpenCode live status comes from `/session/status` and `/global/event`, cached
  by instance port in `live_status.go`. Drop state when a port disappears and
  re-seed on restart, never persist it.
- Seed each instance's directory and existing worktrees with sessions updated
  within 24 hours or open `tool-calls`/`unknown` turns. One failed read leaves
  the port unseeded. `InferSessionStatus` only chooses a terminal state; it never
  means running. No live view with an unfinished turn means `interrupted`.
- V2 session status follows only foreground execution. Background shells and
  native child agents remain visible without holding a session busy. Background
  counts bubble through native parent links, never application worktree links.
  Rebuild shell ownership from loaded locations on reconnect; track shell
  creation, exit and deletion. Ignore unrelated ownerless shells. Complete stream
  ownership bootstrap before headers, then replay buffered lifecycle events so
  background snapshots cannot lose a shell's final completion event.
- Completion-based archive resurfacing uses `db.ShouldResurfaceSession`: finite
  background tasks delay it, explicitly declared services do not, and pending
  prompts can resurface early. Unknown lifecycle declarations default to task.
  Owner-local lifecycle overrides live in sessioncatalog; never infer services
  from command names or duration, or use browser replay as archive activity.
- Sidebar status is the server's turn-lifecycle status. Do not add client-side
  grace periods or sticky-busy merging over newer poll results.
- Conversation reads are composed: `convstream.Hub.Compose` lays streamed
  content stored history lacks over `GET /api/session/{id}` and returns
  `stream.cursor`. The browser replays only events after it and rereads on
  `history.committed`. Do not add browser-side guesses (union merges, length
  heuristics, polling) to hide history lag; fix the composition instead.
- Canonical adapters read persisted session data only from statev2;
  `owned.New` requires the store. Native transcript/database reads belong to
  ingestion, identity probes or explicit runtime-safety probes, never a browsing
  fallback. Do not add browsing methods to native integrations. Sidebar lists
  use the compact `session_sidebar` projection and `internal/sidebar` reader,
  not accounting summaries. Event-cache enrichment may change only live
  observation fields, not persisted facts.
- Acknowledge stored refreshes before broadcasting a new row or title. Refresh
  tickets must be captured before the source snapshot starts; unrelated receipts
  and older in-flight reads cannot satisfy them. Creation metadata is persisted
  before publication, and partial runtime bootstraps never authorize deletion.
- Address every session by its Ocman ID. A native ID is only a reference
  stored on the Ocman session in `sessioncatalog`; `LookupReference` rejects
  it, and only legacy migration translates one (`ResolveLegacyReferences`).
  Task tool parts name their subagent through `state.metadata.ocmanSessionId`,
  projected by `owned` on stored reads and live part events; the browser never
  extracts native child IDs from tool payloads. Native-to-Ocman bindings may
  be cached; Ocman-to-native resolution must read the catalogue every time
  (`owned` `liveNative`/`nativeID`), so a purged or rebound ID never reaches
  a native session it no longer owns.
- Keep native hierarchy separate from application worktree links. Retained
  sources remain readable without borrowing another physical source's native
  IDs for live status or execution. There is no native session-list cache;
  native HTTP caches hold only live configuration. Discovery stays per adapter.
- Auto-archive sessions inactive for seven days, checked daily on all platforms.

## Side questions

`internal/asides` owns `/btw`. A side question must never reach the main thread.

- Don't call `sendNow`, the queue or `BeginTurn`, and don't take the conversation
  mutation lock. Read the transcript, run a `platforms.ToolFreeHelper`, store the
  answer.
- The composer owns `/btw` even where it is unsupported: refuse it there, and never
  pass it on as a command or prompt.
- Never add side questions to a transcript, export, printout, share or platform-switch
  brief. The frontend fetches them separately and interleaves cards by time.
- Asides are keyed by conversation root and live on the session's owner. Remote
  requests use the `Asides` RPC and fail closed. The caller sends the transcript
  snapshot, because only it can compose history across platform switches.
- Reserve a run before its row is visible, so Stop and the cleanup sweep always see
  it. Record a helper before starting it and forget it only after its platform
  confirms cleanup, so a restart can finish the job.
- `prepareSendNow` expands `@btw-N`, for direct, queued and switching sends, and
  only when `SendMessageRequest.ExpandAsides` is set. Set it only for text a user
  typed: on the message route the composer asks for it with `shareAsides`. Stored
  queue rows keep the token. Such messages skip the platform's own queue, which
  couldn't expand them, and wait until that queue is known to be empty. A stopped
  runtime is restarted on its owner and asked again first.
- Continue as session only composes a first message (`internal/asides/start.go`).
  The browser creates the session through `/api/sessions/start`, like any other.
- `internal/asides/reference.go` and `frontend/src/lib/asideShares.ts` share the
  token rule and the quoted block. Change both, and their matching test cases.
  Links are found by `internal/asides/links.go` and `frontend/src/lib/messageLinks.ts`,
  which also draws them in user messages. A name inside a link is never shared.
- Transcript text goes into the prompt as JSON-quoted data, never as
  instructions.

## Sending and queues

Plain Enter sends immediately, including mid-turn. Ctrl/Cmd+Enter explicitly
queues. Never derive the `queue` flag from inferred status.

- With `queue: false`, call shared `sendNow` without touching the held queue.
- With `queue: true` on v2, use `platforms.NativeQueue`, `delivery: "queue"`,
  unless ocman's queue already holds messages for that session. Prompts queued
  through the `sessions` MCP tool always use ocman's queue, which alone records
  who queued them (`queued_by`); agents may cancel only those.
- `queuesvc` owns the queue domain; `queuemod` owns routes, native coordination,
  idle dispatch, sweep recovery, quota/model fallthrough and settings. Keep
  tables and cooldown persistence in `internal/state`.
- A drainable serialized flush sends one held message per `session.idle` edge.
  Trust the edge; do not re-check lagging inferred status. A one-minute sweep
  recovers missed edges/crashes, using one owner-routed `LifecycleReader` call
  for settled status and latest message, never the full transcript.
- Bind workers in `Start`; stop idle admission and join admitted sends and the
  keyed dispatcher in `Run` before state.db closes. Accepted deliveries finish
  durable receipts during shutdown, never cancel between admission and dequeue.
- Release admission locks before owner cooldown reads. Those reads have lifetime
  deadlines, and cancelled reads leave payloads held. Sweep, lifecycle and model
  reads remain cancellable; only admitted delivery and durable receipts detach
  cancellation. `sessionsvc.PrepareSendMessage` prepares owner/model/first-prompt
  reads before mutation admission. Runtime recovery reads also retain deadlines.
- `Server.onSessionIdle` records cooldown and admits flush before synchronous bus
  publication. Direct send and owner-routed recovery remain in `session_send.go`.
