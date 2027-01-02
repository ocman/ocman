# Remote ownership, projects and forges

Read `docs/features/multi-remote.md`, `spec/multi-remote-support/` and
`spec/pr-issue-sidebar/` for full designs.

## Ownership

The browser talks REST/SSE only to the hub. The hub connects to other ocman
instances over long-lived authenticated gRPC and re-emits events as SSE.

- Remote access is opt-in through `-remote-listen`. Persist a stable random
  instance ID and token in state.db; reveal them only from that instance's
  Settings. TLS uses `-remote-tls-cert`/`-remote-tls-key` or `grpcs://`.
- Register a compound remote platform, `r-<remoteID>:opencode`, and a remote Host.
  Use `platforms` helpers to parse IDs, never import `remote` just for parsing.
- Session work uses Platform/Registry. Git, worktrees, terminals and directory
  operations execute on the owning Host. Explicit owner resolution must fail
  with 503 if disconnected. Only inferred `ForDir` may degrade to the hub.
  It picks a remote only when exactly one lists the directory and the path does
  not exist on the hub. Use the known owner instead whenever there is one.
- An error the owner returned is not a lost connection. After a failed read call
  `RemoteConn.noteReadError`, which takes the machine offline only for transport
  loss; dropping the connection is the ping loop's decision.
- Duplicate live instance IDs must publish no adapters. `publishAdapters` marks
  the connection `duplicate-identity` rather than rebinding existing ownership.
  Cloned state.db files are a common source of duplicates.
- `-remote-managed` makes `state.db` read an allowlisted hub snapshot
  (`state.ManagedSettings`) instead of local values and reject local writes
  with `ErrManagedSetting`. Add a setting only if it affects running sessions
  and is not a secret, credential, installed integration or machine path.
  Hubs send on connect and after a managed setting changes. One hub per
  managed remote is advised, not enforced: the last hub to send wins.
- Per-session settings stored by the owner, such as the auto-approve toggle
  and manual rules, route through owner RPCs. Never write them to the hub.
- Machine-aware creation uses `/api/sessions/resolve-targets` and the composer
  selector; the default is local. Keep the frontend host-agnostic.
  golangci-lint's `forbidigo` rule enforces handler boundaries.

`internal/remotesmod` owns auth-gated remote CRUD/reconnect and local remote-access
settings. Status never includes the token; revealing this instance's own token
is localhost-only. Its joined worker refreshes inventory every five minutes.
Read the narrow Manager dependency at call time, using an untyped nil when absent.
Core retains manager construction/start/stop, the gRPC listener, registry, Host
router and owner resolution. Stop the manager after `Server.Start` returns and
before state.db closes.

`internal/projectsmod` owns the project list, identity resolution, archive,
merge and project settings routes. Manual project merging is hub-local display
bookkeeping, not a session move.
`projects.merges` stores owner-qualified checkout mappings. Resolve them against
current upstream groups and preserve merges across Git remote changes. Upstream
membership plus saved merges forms connected components; crossed groups cannot
undo saved merges. Multiple destinations use the lowest stable checkout key.
Keep checkout membership and disconnected-target aliases private to the backend.
The one exception is the read-only `projects` MCP tool, which lists each
machine's checkout directory because other tools require it. It must report
unavailable machines, never expose a remote's address, including as a name, and
never write state: it applies auto-unarchive without clearing the marker.
`GET /api/projects` returns only final projects with aggregated totals; directory
scope applies to those final records. `POST /api/projects/resolve` resolves known
session and draft directories to final identities without exposing merge metadata.
Never change session directories or owners to merge their display groups.

## PR and issue pane

`internal/projectforge` owns all project forge endpoints. Every request requires
`remoteId`, with `local` for the hub. Browser reads use the hub's synced
remote project inventory and display-only PR link snapshots. Never fall back
to a live owner read from those routes. Forge metadata uses hub clients.
Revalidate the repository and fetch cross-fork refs on the owner Host for
launches, using the owner's compound platform. Keep archive/quick settings in
`projectsmod` and session start in `sessionlifecycle`.

- Keep the pane available with an empty state if no supported remote exists.
  Forgejo classification uses configured hub hosts. Auth uses `GITHUB_TOKEN`,
  `FORGEJO_TOKEN`/`GITEA_TOKEN`, falling back to `gh auth token` or tea config.
- Row expansion shows Markdown and a launch split-button. Issues default
  to a session in the project. PR actions default to a worktree on the PR source
  branch. The owner's existing checkout of that branch is reused, whichever
  session is active; never infer it from the row highlight.
  Cross-fork PRs fetch the head into `ocman/pr-<n>` only after confirmation.
- Carry owner through upstream lists, checks, forge identity, branch highlighting
  and optimistic session seeding. Cache successful forge identities across tab
  remounts, but keep failures retryable.
- Key lists by owner plus OpenCode `projectId` through `useProjectTarget`, so
  sibling worktrees retain lists, filters and checks. Only highlighting and launch
  directory follow the active session. Disable launches until it resolves.
- Fetch checks only when visible; poll every five seconds until complete. Empty
  results settle after three successful reads spaced thirty seconds apart.
  Errors back off from five to sixty seconds. Honor rate-limit retry times across
  viewport changes; rate-limited reads never settle the result. Pause while hidden.
- Cache settled checks by `host/repo@sha` in `prChecksCache.ts` localStorage,
  capped at the newest 1,000. Refresh clears this cache.
- A merge confirmed through a linked PR is final in every view and for every
  owner. Read PR rows through `useCurrentForgePR` and link previews through
  `useSharedPreview`, which apply it, rather than showing a fetched status.
- `prworkflow`'s `pr-status` worker refreshes the saved status of open and draft,
  unwatched links on their owner. Keep it off the shared GitHub cache context:
  revalidation there spends the dashboard's hourly allowance.
- `prworkflow` links PRs a turn created by itself on session idle; never rely on
  agents calling `link`. The command match only selects candidates: the forge's
  creation time decides. The idle event can precede stored history and a native
  subagent can outlive its parent's turn, so reread until the turn is stored and
  scan subagents on their own idle for the root session. `unlink` leaves a receipt so the scan never restores
  a link someone removed.
- `prworkflow` never saves a link's platform, because a conversation can move.
  Resolve it from the session ID through `currentPlatform`; an unreadable one is
  an error, not a guess. Only a remote session's legacy hub row keeps its route.
  For more than one link use `currentPlatforms` or `platformLookup`, not a loop.
  The watch sweep is the exception: forge and owner calls between its links take
  time, and it must deliver to the platform a conversation is on by then.
  A change to `prPlatform` must also hold for its batch, `prPlatforms`.
- `GET /api/pull-requests` (the Pull requests page) must answer from saved links
  and remote snapshots without waiting for a forge. Forge reads belong in its
  single bounded background run, which honors host pauses. That run reads check
  summaries only, batched through `forge.CheckSummarizer` where the forge has it;
  never add per-PR check lists to it. The page loads those on hover or click. Report machines whose
  links are unavailable instead of silently leaving them out. `nextStepOf` is the
  only definition of its groups; never regroup PRs in the frontend. The
  `pull_requests` MCP overview shows agents `Machine.AgentName`, never an address.
- Launch prompts use customizable Settings templates persisted in state.db's
  `setting` table, not hard-coded client prompts.
