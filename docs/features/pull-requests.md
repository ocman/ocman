---
title: Pull requests
weight: 18
---

## Source-control setup

Open **Settings → Connections → Source control** to see each configured forge,
the authenticated account, and the credential source. **Recheck credentials**
reloads the hub's CLI and environment credentials without restarting ocman.

GitHub uses `GITHUB_TOKEN`, then `GH_TOKEN`, then the hub's GitHub CLI login.
Forgejo and Gitea hosts come from the hub's tea configuration. Their credentials
use `FORGEJO_TOKEN`, then `GITEA_TOKEN`, then the tea login's token.

You can also save a token for `github.com` or an explicit Forgejo/Gitea hostname.
Ocman verifies it before saving. A saved token overrides discovered credentials
for that host. Removing it restores discovery. Use repository and pull-request
read access for PR monitoring. Account verification does not prove access to
every private repository.

Tokens are stored in the hub's private state database, not browser storage, and
are never returned by these APIs. Protect database backups as credentials.
Setup and PR mutation endpoints require privileged local access. Git fetch and
push use the checkout owner's separate Git authentication; API sign-in does not
configure SSH keys or Git credential helpers.

## Link a PR to a session

Open the session's **PRs & Issues** pane and select **Link pull request** (the
paperclip). Choose an upstream and enter the PR number. Links are persisted with the conversation's
Ocman ID, owning machine, repository and PR number, so they stay when the
conversation switches platforms. Launching a session or
worktree from a PR also saves its link. Multiple PRs can be linked to one session.

When a turn ends, Ocman also links the PRs the agent or its subagents created in
it with `gh pr create`, `tea pulls create` or the forge API. This works on every
platform and does not depend on the agent linking the PR itself. Ocman reads each
PR first and links it only if it was created while that command ran, so a PR the
agent only mentions is left alone. A PR you unlink is not linked again
automatically. This needs forge credentials on the machine that owns the session.

Once the session has a link, **Linked PRs** appears first and opens by default.
Merged PRs stay visible as compact cards below the other linked PRs. Use **PRs**
and **Issues** to browse the upstream repository separately.

Hover or focus a session row in the sidebar to preview its linked PRs. The
preview lists every link immediately and refreshes their status as needed. The
list puts open PRs first and merged PRs last, scrolls past ten rows, and only rows
in view poll CI checks.

The **Lineage** pane shows the same status badge beside each related session's
PRs, including running and failed checks. Only open and draft PRs in view poll.
Checks appear once the forge confirms the PR's current head; if it cannot, the
badge marks the saved status as last known.
The preview and linked PR panel share status for the same PR on the same host
and machine. A confirmed merge also updates matching links across machines in
the open dashboard. Until the first live response, a row shows a loading placeholder
instead of a possibly stale status; a confirmed merge shows right away.
If the check fails, the preview marks saved statuses as last known. Ocman caches
linked PR status in SQLite by PR URL. It records when it first sees a status or
sees it change, and schedules another check for open, draft, or closed PRs. A
confirmed merge has no next check and stays trusted across restarts. The cache
omits PR descriptions and is retained independently of session links, so
unlinking and relinking does not discard a confirmed merge. Select a PR title
to open it on the forge in a new tab.

Use the session icon just left of the PR timestamp, beside the forge link, to
open a linked session, including sessions in sibling worktrees on that machine.
If several sessions share a PR, the icon has a caret. Select it to list the
sessions by name, then choose one. Links preserve the session's platform and
remote owner and can open in a new tab. The current branch's PR row stays
highlighted. Refresh the sidebar to reload associations.

Agents can also link PRs from other repositories through the MCP tool by supplying
the forge `host`, `repo` in `owner/name` format, and PR `number`. The relationship
stays attached to the originating session without moving it to another project.
The host must be supported by a configured hub forge client.

Ocman also rereads the status of unfinished linked PRs in the background, so a
PR merged or closed on the forge does not stay saved as open. Each open or draft
PR is reread about every 30 minutes, in small batches; a large backlog catches up
over several runs. Merged and closed PRs are not polled, except
once for [statistics](#pull-request-statistics) they lack, and watched PRs follow
their own schedule. This needs forge credentials on the machine that owns the
session. It never starts an agent.

**Unlink** removes the relationship and stops its watch. It does not close the
PR, delete its branch or archive the session. PRs opened
outside ocman must be linked manually.

## Find open pull requests

**Pull requests** in the main navigation (`/pull-requests`) lists every open or
draft PR linked to a session on this machine or a connected one. Each PR appears
once, grouped by its next step:

- **Needs you**: checks failed or the branch has merge conflicts. **Actions**
  starts a session to [fix the PR](#fix-a-pull-request-from-the-list).
- **Ready to merge**: the PR is open, checks passed and the forge reports no
  conflicts. **Merge** asks for confirmation and verifies the checks again. It
  does not look at required reviews, so the forge can still refuse the merge.
- **Waiting**: checks are running, the PR is a draft, or its checks or merge
  status are not known.
- **Stale**: no activity for two weeks, whatever its status.

Each PR shows its overall check status and how many checks fail or have finished.
Hover or select that status to load the individual checks, failing ones first.

Select the title to open the PR on the forge, or the session name to continue
working on it. When several sessions share a PR, the row shows how many. Hover
or select that count to list them. Search matches PR titles, numbers, branches
and session names. Search, repository and machine filters are kept in the URL.

**Unlink** (the cross at the end of a row) asks for confirmation, then removes the
PR from every linked session, including deleted ones, and stops its watches. The
PR, its branch and the sessions are kept. Links on a machine that is offline stay,
so the PR returns when that machine reconnects.

The list opens from saved statuses and rereads outdated ones in the background
while the page is open, longest unread first and up to 40 PRs at a time.
**Refresh** rereads them sooner. A warning names machines whose PRs may be
missing because they are offline, still syncing or running an older version.

The page needs local access: open ocman on the machine it runs on, or through a
local reverse proxy with its [public address](../../configuration/#http-serving)
configured. It is hidden from browsers that connect to ocman directly over the
network. **Merge** and **Actions** need a linked session whose machine is connected.

Only linked PRs appear. A PR opened outside ocman must be
[linked to a session](#link-a-pr-to-a-session) first. New review comments are not
shown here; [watch a PR](#watch-checks-and-feedback) to have them sent to its session.

### Fix a pull request from the list

**Actions** on a PR under **Needs you** offers **Address feedback**, **Fix failing
checks** and **Resolve conflicts**. The last two are available only when the PR
has that problem. **Address feedback** is always available, because the list does
not read review comments.

Each action opens a dialog before anything starts:

- **Project**: which linked project and machine to use, when there are several.
  If that project is not a checkout of the PR's repository, because its session
  opened the PR in another one, ocman uses the project on the same machine that is.
- **Model**: a model and, where it has them, a reasoning level. The default uses
  the platform of the linked session.
- **Additional instructions**: added below the action's prompt template, which
  you can change in Settings.

The new session works on the PR's branch, in the checkout that already has it or
in a new worktree, and is linked to the PR. A PR from a fork asks for confirmation
before its branch is fetched.

## Pull request statistics

**Analytics → Pull requests** has two daily charts. The first counts the PRs
for each day, stacked by their current state: merged, open, draft or closed.
The second shows the lines those PRs add and remove, whatever their state. Both
follow the project and date filters.

A PR counts on the day it was created. If it is older than the session it is
linked to, it counts on the day that session started instead, so linking an old
PR today does not place it far in the past. With several linked sessions, the
earliest one decides. When you linked the PR does not matter. If no session's
start date is known, for example because a connected machine runs an older ocman
or the session was imported without one, the creation day is used.

Some platforms do not report exactly when a session started. Ocman then uses the
earliest time it stored for that session: a reported activity time or, without
any, the time it imported the session. A PR can then count on a later day than
the session really began.

Only PRs linked to a session count, on this machine and on connected ones, and
each PR counts once however many sessions share it. The project filter includes
a PR when one of its linked sessions runs in that directory or in one of the
project's worktrees under `.worktrees`.

For PRs linked before ocman saved creation dates and sizes, the machine that owns
the session reads them from the forge in the background, up to 20 PRs every two
minutes. This needs forge credentials. A chart's caption says how many PRs are
still missing.

## Watch checks and feedback

**Watch PR** asks for confirmation because background follow-ups can use model
credits. Ocman records the current checks and comments as a baseline, then
checks watched PRs about every two minutes without needing an open browser.
Changes queue a session follow-up through the shared delivery queue:

- Newly failing checks or failures on a new head commit.
- All reported checks passing. This is not a merge-readiness decision.
- New or edited comments and review feedback, excluding the current forge user.
- Newly reported merge conflicts.

An active watch still delivers follow-ups to archived sessions. To stop
follow-ups, turn off the watch.

Quiet PRs with settled checks and known mergeability slow down to roughly five
to six minutes after 30 minutes without a metadata update. Feedback is reread
when the head or metadata changes, and on the first poll after ten minutes to
catch comment edits that do not update the PR timestamp. Missing
timestamps keep the full-read behavior. GitHub background reads share the same
one-minute response cache as the sidebar and previews.

The linked-PR pane shows saved cards first, from the local database or the hub's
synced snapshot for a remote session. The browser then requests current forge
metadata separately. Neither display request waits for a live session lookup on
the remote owner, and a slow forge does not delay the saved cards. The pane
refreshes once per minute while the document is visible.
The sidebar **Refresh** control updates linked PRs and the active upstream list,
if one is open. It explicitly revalidates GitHub metadata within the shared
request budget.
Reopening the pane shows saved cards first and uses the cached forge read path
for the background update.
If a newly loaded link is missing from its project's PR list, the pane fetches
that repository's list once with `refresh=1`, bypassing the backend cache too.
It waits for any older list request first and keeps the current filters and page.
Watch/status updates and unlinking do not trigger this fetch; rate-limited
lists are not retried automatically.

Active turns and sessions waiting on prompts are not interrupted. Disconnected
owners are skipped without falling back to the hub. Read failures preserve the
last good snapshot and back off. Eight consecutive failures stop the watch and
show an explanation. Ten consecutive comment-only updates also stop it, limiting
automated reply loops. A merged or closed PR stops its watch without archiving
the session.

Rate limits pause reads until the provider's retry deadline, with a two-minute
minimum pause. They do not count toward the eight-failure limit. Stale responses
do not advance the watch snapshot or its feedback watermark.

Watch state and pending notifications survive restarts. A crash after queue
acceptance but before the notification receipt is saved can repeat a notice.
**Stop watching** prevents future watch deliveries but does not retract a message
already accepted by the session queue. Ocman never automatically merges a PR.

## Merge a green linked PR

An open, mergeable linked PR shows **Merge** when its checks are green.
Confirm the action to merge with the forge's default method. Forgejo uses the
repository's configured default merge style; GitHub uses the authenticated
user's default merge method for that repository. Ocman does not choose a
fallback if the default is unavailable or refused.

Before merging, Ocman rereads the PR and checks without using stale results.
The head must still match the displayed commit, all checks must pass, and the
forge must report the PR as mergeable. The merge request pins that head commit
and leaves permission, review and branch-protection enforcement to the forge.
It never force-merges or schedules an automatic merge. On success, the session
owner saves the merged status and stops watches for every link to that PR on
that machine. Other owners still reconcile their own watches with the forge.
This action is dashboard-only, not an MCP tool action.

## Launch work from a PR or issue

Expand a row under **PRs** or **Issues** to start an agent on it. An issue offers
**Handle**, in a new session or a new worktree. A PR offers **Review** and, while
it is open, **Address feedback**, **Fix failing checks** and **Resolve conflicts**.

These actions send their prompt to a new agent session right away. The **Fix**
menu under **Linked PRs** has actions with the same names, but those only
[prepare a draft](#prepare-a-feedback-task).

PR actions start in a worktree on the PR's source branch. If a checkout of the
project already has that branch, the new session starts there instead. A PR from
a fork asks before fetching its head, unless its worktree is already up to date.
Reviews of merged or closed PRs start in a session by default, as the branch may
be gone. Ocman refuses to start a fix on a PR that is no longer open.

Each action has its own prompt under **Settings → Sessions → Launch prompt
templates**.

## Prepare a feedback task

Under **Linked PRs**, the **Fix** menu's **Address feedback**, **Fix failing
checks**, and **Resolve conflicts** fetch fresh
PR context and open an editable task. Review and copy it into the session when
ready. Nothing is sent to the agent or posted to the forge by preparing a task.
Review feedback is bounded in the draft; larger discussions direct the agent to
the forge for the remaining context. Forge content is explicitly untrusted.

## MCP tool

The `pull_requests` tool exposes these workflows to local agents. Start with
`{"action":"help"}` for inputs, output descriptions and examples.

- `overview` lists every open or draft PR linked to a session, across projects
  and machines, in the same groups as the
  [Pull requests page](#find-open-pull-requests): `needs`, `ready`, `waiting` and
  `stale`. Each PR has its linked sessions and a check summary with
  counts; use `checks` for the names.
  `unavailableMachines` names machines whose PRs may be missing. Like the page,
  it answers from saved statuses and rereads outdated ones in the background;
  `refreshing: true` means a later call returns newer values. Optional
  `remote_id`, `host` and `repo` narrow the list, and `refresh: true` rereads
  sooner. `limit` (default 50, maximum 500) drops PRs from the last groups first;
  `total` and each group's `count` still include them. A `remote_id` that isn't
  connected returns an error.
- `upstreams`, `list`, `checks`, `mergeability` read project forge information.
  Supply an absolute `directory` and explicit `remote_id`, using `local` for
  this machine. Except `upstreams`, also supply the upstream `remote` name.
- `checks` also accepts a linked PR's identity, like `watch`: the session
  identifiers, `host`, `repo` and `number`. Ocman reads the PR's current head
  commit unless `sha` is given and returns it as `sha`. Project checks keep
  requiring `sha`.
- `launch` starts a PR session or worktree. Supply the project inputs plus
  `number`, `platform`, `mode` (`session` or `worktree`) and `task` (`handle`,
  `review`, `feedback`, `checks` or `conflicts`). It does not create a PR. Cross-fork fetch confirmation stays in
  the dashboard.
- `linked`, `link`, `unlink`, `watch`, `unwatch` manage session PR links and
  watches. Supply `session_id`. An Ocman ID (`ocm_…`) needs no `platform`: Ocman finds
  where the session runs now, also after it moved to another platform. A native ID needs its exact
  `platform`, including the remote owner prefix when applicable. Mutations also need `number`; `link` accepts either `remote`
  from the session's checkout or explicit `host` and `repo`, not both. Use the
  latter for a PR created in another repository. Other mutations use the `host`
  and `repo` from the saved link returned by `link` or `linked`. `linked` returns
  a compact entry per PR (`number`, `title`, `state`, `url`, `remote`, `watching` and any
  `lastError`). `metadataUnavailable: true` means the lookup failed and `state`
  is the last saved status; `lastError` only reports watch errors. Optional `number`, `host` and `repo` filter it to matching PRs;
  `detail: true` returns the full metadata. For remote sessions, the hub asks the
  owner for the saved links and refreshes PR metadata with the hub's forge
  credentials. An explicit `refresh: true` runs watch processing on the owner
  and uses the hub when the owner cannot confirm a fresh read, including on
  older versions. If no fresh read is available, Ocman returns the saved
  metadata instead.
- `feedback`, `checks_prompt`, `conflicts_prompt` return unsent task prompts.
  Supply the session identifiers, `host`, `repo` and `number`.

A validation error names every missing field at once.

For example, to attach another repository's PR to the session that created it:

```json
{"action":"link","platform":"opencode","session_id":"ses_example","host":"github.com","repo":"other/project","number":42}
```

After creating a PR, agents link it before reporting completion. The `link`
response returns `status: "linked"` and the saved link, including the session,
repository, PR number and URL. No separate `linked` call is needed. Linking does
not start a watch.

Session actions without a session identity use the calling session, which managed
sessions name in every MCP request. Naming another session, platform, machine or
checkout selects that one instead. For clients that don't name their session,
supply `directory` with the current checkout's absolute path. The tool looks up
the session in the same call. Optional `platform`
and `remote_id` narrow the lookup. It accepts exactly one exact-directory match,
preserves supplied identity fields, and never picks by recency or status. Failed
reads or disconnected explicit owners stop the action rather than using partial
results. Multiple matches return candidate IDs and exact platforms without
performing the PR action. Confirm a candidate against the conversation using
`sessions` with `action: "get"`, or ask the user if still ambiguous, then retry.
Never recreate an already-created PR to retry linking.

Launches and watches require user authorization because they can consume model
credits. Draft actions do not send messages or post comments. No action merges,
force-pushes, archives sessions or changes credentials. Disconnected explicit
owners fail closed, just as in the dashboard.

### Issues

The separate `forge_issues` tool covers issues on the forge, which are not
Factory Issues. Its actions take the same `directory`, `remote_id` and `remote`
as the project actions above.

- `list` returns one page of issues with `pagination.hasMore`. Optional `state`
  is `open`, `closed` or `all`; `mine` is a forge login and keeps issues that
  login wrote or is assigned to. `mine` filters each page after it is read,
  and pull requests are dropped from GitHub pages, so a page can be empty while
  `hasMore` is true. Descriptions are left out unless
  `detail` is `true`.
- `launch` does what **Handle** does in the dashboard, with the same prompt
  template. Supply `number`, `platform` and `mode`: `session` starts in the
  project directory, `worktree` on a new `issue/<number>-<title>` branch. Unlike
  the dashboard, it refuses to start when the issue can't be read, for example
  because the number belongs to a pull request.

The tool never creates, edits, comments on or closes issues. Launches need user
authorization, and disconnected owners fail closed.

## How the PR workflow works


```mermaid
flowchart LR
    UI[Setup and session PR pane] --> Setup[sourcecontrol]
    UI --> Workflow[prworkflow]
    Overview[Pull requests page] -->|saved links, checks and merge| Workflow
    Overview -->|fix: linked owner, project, repository and options| Launch
    Preview[Session popover] -->|saved links, then cached metadata| Workflow
    MCP[Agent pull_requests tool] -->|session and optional explicit repository| Workflow
    MCP --> Launch
    IssueMCP[Agent forge_issues tool] -->|issue list and launch| Launch
    Launch[projectforge lists and launches] --> Workflow
    Workflow -->|owner-scoped session references on PR list rows| Launch
    UI -->|new link missing from matching list: refresh=1| Launch
    Setup --> Credentials[(Private credential overrides)]
    Workflow --> Links[(PR links and watch snapshots)]
    Links -->|unfinished task counts| UI
    Workflow -->|session invalidation: local SSE or owner gRPC to hub SSE| UI
    Workflow -->|remote saved links; owner checks and checkout operations| Host[Owning Host]
    Workflow -->|cached metadata and checks; selective feedback| Forge[GitHub or Forgejo API]
    Workflow -->|confirmed merge: fresh checks, expected head, forge default| Forge
    Setup --> Forge
    Workflow -->|changed checks or feedback| Queue[Shared session queue]
    Queue --> Platform[Owning Platform]
```

- `sourcecontrol` owns privileged setup routes, verified per-host tokens and
  live credential resolution for project PR operations and watches.
  Saved tokens override CLI/environment discovery without altering Git auth.
  Discovery itself (`sourcecontrol.DiscoverClients`: `GITHUB_TOKEN`/`GH_TOKEN`,
  `gh`, `FORGEJO_TOKEN`/`GITEA_TOKEN`, tea logins) and its credential-source
  labels live there too; the server only resolves remotes through it.
- `prworkflow` owns conversation-keyed links, feedback-task drafts and its joined
  two-minute watch worker. It persists snapshots and pending notices separately
  from conversations. The hub reads forge metadata; owner disconnection never
  routes checkout or session work to another machine.
- A fix started from the Pull requests page goes to `projectforge` with the linked
  session's machine and project directory, and the PR's repository. The owning
  machine finds the git remote for that repository, then reuses or creates the
  checkout. When the project has no such remote, `projectforge` asks `projectsmod`
  for that machine's projects of the repository and uses the first one the
  owning machine confirms. Without one, the launch is refused.
- The session popover reads saved links from the local database or the hub's
  synced remote snapshot. If there are links, it follows with a cached forge
  metadata read that does not take the watch lock or trigger watch processing.
- Project PR lists join durable session links by forge host, repository and PR
  number, scoped to the selected machine. The server reads each registered
  platform's reverse index through `prworkflow`; remote reads use the owning
  platform's authenticated PR-workflow RPC. Only platform and session IDs, titles and directories reach
  the list response, never watch snapshots or pending prompts.
- Explicit `host` and `repo` links resolve through configured hub forge clients
  without consulting the session checkout's upstreams. The session retains its
  owning project and directory; links can refer to multiple other repositories.
  The linked-PR badge reads checks through a session-qualified endpoint using
  the saved repository identity, including for links created from an upstream.
- Watch reads reuse GitHub's credential-scoped one-minute transport cache with
  live PR detail and link-preview reads. Head/metadata timestamps gate feedback pagination,
  with a ten-minute safety reread. Quiet settled PRs slow to five-minute due
  times on the two-minute worker. Provider rate limits pause the host without
  exhausting a watch's read-failure allowance. Terminal PRs skip checks/feedback.
- The overview's next step is decided once, in `prworkflow`. The page and the
  `pull_requests` overview both read it from there. `forge_issues` belongs to
  `projectforge` and calls the dashboard's issue list and launch handlers.
- The `prworkflow` module's `pull_requests` MCP tool reuses fixed session HTTP handlers and an injected
  `projectforge` PR-only handler. MCP authentication precedes dispatch; existing
  owner checks and validation still apply. Draft actions return prompts without
  sending them, and cross-fork fetch confirmation remains dashboard-only.
  Missing session identity can be resolved through a server-injected, uncapped
  exact-directory lookup using the platform registry's connection keys. The tool
  refuses ambiguous or incomplete reads before dispatching a session action.
  Remote adapters implement `platforms.SessionInventoryReader` through the existing
  inventory RPC without the cached fallback used for browsing. Failed remote
  inventory reads, including those with an empty cache, block automatic selection.
- Successful link/watch saves and removals publish an owner-qualified
  `ocman.session.changed` event on `/api/events`. The PR controls and background
  task notice refresh on matching events and SSE reconnects, alongside the
  session list. Forwarded mutations notify hub clients after owner acceptance.
  An authenticated owner-to-hub invalidation stream also carries direct owner
  mutations and automatic stops, without requiring a browser conversation
  stream. The hub qualifies identities from its connection, not the payload.
  Polling remains a backstop for missed events.
- Loaded session links also reconcile the matching owner, forge host and
  repository's project PR list. A missing new link triggers one fresh list read,
  not cache warming or a refetch on every session event. Existing rows and
  unrelated upstreams are left alone.
- Watches are opt-in, deduplicate changes and queue follow-ups rather than
  running an agent polling loop. Polling continues while a session cannot accept
  follow-ups, so merged or closed PRs stop their watches. Notification delivery
  waits until the session is ready. Stop/unlink serializes with delivery. Merging
  and session archival remain explicit user decisions.
- Session lists add durable watches to native background-task counts, keyed by
  the full platform and session identity. Active watches and pending nonterminal
  updates keep the background indicator visible and delay completion-based
  archive resurfacing without holding foreground execution busy. Stop, unlink,
  or detecting a merged or closed PR removes that watch's contribution, even
  when its final notice still awaits delivery.
