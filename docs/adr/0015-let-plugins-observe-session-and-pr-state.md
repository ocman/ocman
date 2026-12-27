# Let plugins observe session and PR state

Status: proposed. Nothing in this record is implemented. The [open decisions](#open-decisions) need an answer first.

A plugin only hears about sessions it started itself. It cannot react when another session in a project goes idle, fails or needs the user, or when the checks of a linked PR change. We want a plugin to learn those facts for projects the user picked, without gaining any control over the sessions.

## Existing mechanisms investigated

- **`session.v1` callbacks and `status`.** `completed` and `partial` go only to the plugin that started the session, and `status` accepts only the operation ID of the plugin's own run. The capability also requires `session.run`, so a plugin that only wants to watch would have to be allowed to start sessions. `completed` carries the reply text, and a failed turn without text produces no callback at all. Gap: wrong audience, too much authority, too much content, no failure signal.
- **`conversation.v1` notices.** These already say "needs a permission decision", "waiting on an answer" and "ended with an error" in fixed sentences without session content. They exist only for sessions mapped to a provider thread. Gap: same audience limit, and text meant for people. The rule of sending no content is worth keeping.
- **Protocol `event` frames.** They travel from plugin to host only, and the stream rejects the other direction. The limit of 16 buffered events protects the host from a plugin that floods it. Gap: wrong direction.
- **`tool.v1`, `action.v1`, `page.v1`, `pane.v1`.** The host calls these when an agent or user asks for something. Gap: nothing calls them when state changes.
- **`ui.v1`.** An in-app bundle runs with the user's ocman session and could read the browser's event stream. That works only while a tab is open and only for plugins on the hub, and it carries the user's full authority. Gap: not a background mechanism, and no scope.
- **Web Push and the Inbox.** They already select almost the same moments, but deliver to the user's browsers and ocman's own UI. Gap: no plugin recipient. Their choice of moments is a useful reference.
- **PR watches.** `prworkflow` compares PR snapshots and queues a message into the linked session. Only a watched link has its checks polled in the background. A link that is not watched gets its open, merged or closed status refreshed, while its checks are read only when someone looks at them. Gap: the result reaches the session's agent and nobody else.
- **Routines and webhooks.** Both bring work into ocman. Gap: neither reports out.
- **The in-process bus.** `module.Bus` publishes a session's idle edge and first prompt to modules. Gap: no failure, prompt or PR topic, and not a plugin interface.
- **ocman's HTTP API, MCP endpoint or databases.** A plugin process receives no ocman credential. As native code running as the user it could still find one, or open the database files. Gap: unsupported, unscoped, and it polls private formats that change without notice.

## Workflows

An event belongs in the first version only if at least two independent workflows need it. These are candidate plugins. None of them exists yet.

- **Attention relay.** Light a desk lamp or page someone when a session needs the user, fails or finishes, and withdraw the signal once it is handled.
- **Tracker sync.** Move a ticket when its session is blocked, has failed or has finished, when the PR's checks turn green or red, and when the PR is merged or closed.
- **Machine housekeeping.** Keep the machine awake while sessions work. Keep a test environment running until the PR it belongs to is merged or closed.

| State | Attention relay | Tracker sync | Housekeeping |
| --- | --- | --- | --- |
| Session idle | finished | finished | release |
| Session failed or interrupted | alert | mark failed | release |
| Session needs the user | alert | mark blocked | |
| Session busy | withdraw the alert | mark in progress | hold |
| PR checks | alert on failure | move to review or back | |
| PR merged or closed | withdraw the alert | close the ticket | remove the environment |

Busy is included because without it nothing says that a prompt was answered or that a failed session is running again. `limited`, a turn waiting for quota, is still work in progress and counts as busy in all three.

Left out for lack of a second workflow: session created, archived or renamed, cost and usage, commits, review comments, merge conflicts, Factory, routines, Inbox and queue changes.

## Decision

Add a capability, `observe` 1.0, through which the host tells a plugin the **current state** of the sessions and their linked PRs in the projects the user approved. It reports state, not a log of events. The latest state replaces earlier ones, and a full snapshot after every start repairs whatever was missed.

### Protocol

The host makes one kind of call, `observe.update`, with a ten-second deadline. The plugin acknowledges with `{}`. There is no plugin-to-host method, so there is nothing to poll and no way to name a session.

```json
{"snapshot":false,
 "sessions":[{"sessionId":"ses_01","project":"prj_7k2m","projectId":"project-123","state":"busy","needsUser":true,
   "occurrenceId":"occ:5f1c…","changedAtUnixMs":1791500000000,
   "url":"https://ocman.example/session/ses_01?platform=opencode"}],
 "pullRequests":[{"sessionId":"ses_01","project":"prj_7k2m","projectId":"project-123","host":"github.com","repo":"acme/app","number":42,
   "headSha":"9d2e…","status":"open","checks":"failure","occurrenceId":"occ:c07a…","changedAtUnixMs":1791500000000,
   "url":"https://ocman.example/session/ses_01?platform=opencode"}]}
```

- `state` and `needsUser` use the words of session 1.10: `busy`, `limited`, `idle`, `error` or `interrupted`, plus a boolean. `needsUser` is stricter here than in `status`, which counts every pending prompt. It becomes true only after auto-approval has left the prompt to the user, the point where conversation notices are sent today. The host reads it from the recorded decision (`agent_user_wait`) for a prompt that is still pending, not from the raw list of prompts. A prompt that the judge approves is therefore never reported, not even right after a host restart.
- `occurrenceId` identifies what happened: the finished turn or newest waiting prompt of a session, or the last change of a PR's commit, status or checks. It is an opaque hash that stays the same when the same fact is sent again, including after a restart. It is omitted while a session is simply busy.
- `changedAtUnixMs` is when that happened: the time of the session's latest message, the time the prompt was left to the user, or the time ocman saw the PR change. For PRs only the time of the last status change is stored today (`pr_status_cache.last_changed_at`), so stage 3 has to store one that covers commit and checks too. Otherwise a restart would make an old failure look new.
- `checks` is `unknown`, `pending`, `success` or `failure`. `status` is `open`, `draft`, `closed` or `merged`. A PR is identified by session, host, repository and number. Only `merged` is final. A closed PR can be reopened, and ocman does not poll closed PRs, so a plugin should not do anything irreversible on `closed`.
- `sessionId` is the same public ID that `session.v1` uses. It stays the same when a conversation switches platform, and no plugin method accepts it as authority.
- `project` is an opaque key the host creates when the user approves the project, and is always present. `projectId` is the ID that `session.v1` and project pages use, sent when there is one. Not every project has such an ID, and one ID can match several checkouts, so it cannot serve as the key.
- An omitted `sessions` or `pullRequests` list means "not covered", because the grant is missing or the host does not support it yet. An empty list means "none".
- `url` is the plugin's way to bring the user back. The host builds it, as it does for conversation notices. Without `OCMAN_PUBLIC_BASE_URL` it is a loopback address. Opening it needs ocman sign-in as usual.

Prompts, replies, titles, directories, branches, permission details, error messages, tool output, check names and PR titles are never sent. Titles are excluded because they often summarize the prompt.

This is a new capability instead of `session` 1.11 for two reasons. Every `session` declaration must request `session.run`, and watching must not imply that. Versions are also negotiated per capability, so an observer does not have to follow session minors.

An older host leaves an unknown capability out of the handshake and the plugin keeps running. Like `nav-badge` and `notice`, the host offers `observe` only once a matching grant is approved. The handshake reply already lists the accepted capabilities, and the SDK will expose it so that a plugin can tell its user that observation is unavailable. The first snapshot is always sent, even when empty. Later minors may add fields and state values. Plugins must ignore fields they do not know and treat an unknown state as no information.

### Grants and scope

- `observe.sessions` allows session entries. `observe.pulls` allows PR entries. The declaration needs at least one of them and `scope: "owner"`. Neither implies a `session.*` grant, and no `session.*` grant implies them.
- The user picks projects from a host-rendered list when approving either grant. An empty list means nothing is observed. There is no "all projects" choice, and new projects are never added automatically.
- **The project list is stored with the grants, not as a plugin setting.** The `project` setting of `conversation.v1` is the obvious precedent, but a settings change rolls back when the plugin fails to restart. A plugin could then keep a project by refusing to start without it. Grant changes are saved first and never rolled back. The list follows the grants everywhere else too: a reviewed update keeps it, and a changed executable that loses its approval loses it.
- Approval stores the main checkout's directory on the owner. A session belongs to the project if its directory is in that checkout or one of its worktrees. That comparison decides access; the IDs in the payload do not. Display associations from `session.associate` do not count.
- Subagents are not reported separately. Their prompts count as the top-level session needing the user.
- The plugin's own sessions and their PRs are left out, because a plugin that starts a session whenever one goes idle would otherwise trigger itself. This has a cost: `session.v1` reports their completed turns, but the plugin has to poll `status` with `session.control` to see failures and prompts, and learns nothing about their PRs.
- Scope is owner-local. A plugin sees sessions of the machine it is installed on. The hub neither forwards remote sessions to its plugins nor stands in for a disconnected owner.

Revoking a grant, removing a project or disabling the plugin takes effect before the request returns. The change is saved, and the process is stopped or restarted under the lifecycle lock that also admits calls. The host checks enablement, grant and project again for every call. After a restart the new snapshot no longer contains the removed project. What the plugin already received cannot be taken back.

### Delivery

Delivery is best effort for individual changes and convergent for state: a plugin that keeps running ends up with the current state, but may never hear about states in between.

- **Trigger.** A lifecycle, prompt or PR change only marks the session or PR as changed. The host reads the state when it sends, so an old edge cannot report an old state. The hook does nothing else: it takes only its own short lock, never the plugin lifecycle lock or the PR lock.
- **Reconciliation.** Agent runtimes sometimes omit an idle or changed event. Every five minutes, like the outboxes, the host reads everything in scope again and sends the differences. The promise to converge depends on this. It cannot repair what ocman itself failed to record: the decision that a prompt needs the user is a best-effort write today, so stage 2 must recover it for prompts that are still pending.
- **Coalescing.** Changes are collected for about one second, with one entry per session or PR. A session that goes idle and immediately starts its next queued message may never be reported as idle, which is what an alert wants.
- **Ordering.** Each plugin has at most one update in flight, so a newer state never arrives before an older one. Order between different sessions means nothing.
- **Deduplication.** An unchanged state is not sent again while the plugin runs. A retry or a snapshot can repeat one, so plugins remember the `occurrenceId` values they have acted on. Two failed runs on the same commit differ only if the watch saw the checks change in between.
- **Failure.** A failed or timed-out update puts its entries back unless a newer change is already waiting, and is retried with backoff up to one minute. There is no attempt limit and no dead letter, because a retry sends the current state. A handler that ignores cancellation is different: it gets the plugin terminated, and after five automatic restarts the plugin stays unhealthy, with all its capabilities, until the user retries it.
- **Backpressure.** Pending entries are limited to 500 per plugin. Beyond that the host drops them and sends a snapshot instead. Because hooks only mark entries, a slow plugin cannot delay a session, a PR watch or another plugin. An update uses one of the plugin's concurrent call slots, and a full plugin is retried later.
- **Snapshot.** A snapshot replaces everything the plugin knew: whatever is missing is no longer observed, which says nothing about how it ended. It is sent whenever the process becomes ready, after an overflow, and when an entry leaves scope, for example because the session was archived or the PR was unlinked. Growing too old does not trigger one. It holds up to 500 unarchived sessions active in the last seven days, the limits Web Push uses, with busy and waiting sessions first. PRs do not follow those limits, because a PR often outlives the activity in its session. A linked PR is included while it is open and for seven days after ocman saw it merged or closed, even when its session is archived or old. There are up to 500 of them, open ones first. If there were more, `truncated` is set, and a missing entry then means "unknown".
- **Restart.** Neither side stores a queue. After a plugin or host restart, the snapshot shows where each session stands now. A turn that finished while the plugin was down appears as idle with a new `occurrenceId`. A PR that was merged meanwhile is in the snapshot as merged, unless the plugin was down for more than seven days after that. Tracker sync should then ask the forge about tickets it still has open. Something that began and ended entirely in that gap is lost.

PR state is as fresh as the watch behind it: polled about every two minutes, and every five once a PR is quiet. Observation starts no forge polling of its own. A merge or close ends the watch, but the link keeps its status. A linked PR that is not watched is reported with `checks` set to `unknown` and a status that is usually up to about half an hour old.

### Why not the `session.v1` outbox

| | `session.v1` outbox | `observe` |
| --- | --- | --- |
| What is owed | Reply text that exists nowhere else for the plugin | State that ocman can read again |
| Guarantee | At least once, in order per session | Latest state, within minutes if a change was missed |
| Storage | A row per completed turn, with receipts and pruning | Memory, bounded per plugin |
| Repeated failure | Dead letter after six attempts, which blocks that session and has no retry or discard control | Retry with newer state |
| Full backlog | Refuses the plugin's new runs | Drop and send a snapshot |

The last row decides it. The outbox can push back because the plugin causes its own work. Here the user and other agents cause it, and they cannot be paused, so a durable queue could only grow or drop. A plugin that was off for a week should also not replay a week of alerts. None of the three workflows needs a complete history.

### SDK and conformance

- `sdk/protocol` gets the types, validation, an `ObserveBroker` for authorization and calls, and a README section. `sdk/plugin` aliases the types and adds the accepted capabilities and `ObserveHandler`, which checks and decodes an update before passing it on. The handler must acknowledge first and do slow work afterwards: a call that ignores cancellation for three seconds terminates the plugin.
- The fixture plugin gains the capability and shows how to merge updates and remember occurrences.
- `conformance.RunObserveGrants` checks the declaration, that nothing is dispatched without a grant or after revocation, that a snapshot replaces earlier state, that a repeated occurrence is acknowledged, that an omitted list is not read as an empty one, that unknown fields and states are tolerated, and that every update is acknowledged with `{}`.
- Host tests cover what an executable test cannot: project matching, remote and subagent sessions, exclusion of own sessions, judge-approved prompts, coalescing, a missed edge, overflow, restart, a PR merged while the plugin was down or after its session was archived, and a closed payload that contains no title, path or text.

## Privacy and abuse

With the grants, a plugin learns through a supported interface things it was never told before: that a session exists in a chosen project, when it works, stops, fails and waits, and which PRs belong to it, including PRs in repositories outside the project and PRs of archived sessions. Over time that shows a person's working hours and how quickly they respond. The approval screen must say so in those words, name the chosen projects and say that a plugin can pass on what it learns.

The grants are not a sandbox. A plugin is native code running as the user and can already read ocman's files. They make the honest path narrow and visible, but do not contain a hostile plugin.

An observer cannot prompt, abort, answer or open a session through this capability. A plugin that also holds `session.run` can start new sessions in response to others, and two such plugins could keep triggering each other. Excluding a plugin's own sessions does not prevent that. The session grants and their existing limits remain the control, and the approval screen should point out the combination.

## Considered and left out

- **A durable event log with cursors.** It would let a plugin catch up completely, at the cost of retention, pruning and gap rules in every plugin. Analytics or audit plugins would need it, and nobody has asked for one.
- **Separate events such as `session.idle` and `session.failed`.** Each lost event would leave a plugin wrong until the next one. State repairs itself.
- **Host-to-plugin `event` frames.** They have no acknowledgment, so the host could not tell a slow plugin from a healthy one. They would also change the direction rules of the stream that every SDK enforces.
- **A plugin-to-host read or subscribe method.** The snapshot covers it, and without one a plugin cannot probe for sessions.
- **Reporting titles or project names.** Useful in an alert, but they reveal content. The link shows them after sign-in.
- **Polling checks for linked PRs that are not watched.** Reading them would add forge polling the user did not ask for. A plugin can query a forge with its own credentials, as ADR 0013 already concluded.
- **Observing remote sessions from the hub.** Approval belongs to the owner. The plugin can be installed there.

## Staged implementation

1. **Contract.** `observe` 1.0 in the SDK with the broker, handler, fixture, conformance test and documentation. No host offers it yet.
2. **Sessions.** The project list stored with the grants, with its approval UI and remote management. State-change hooks for sessions, and coalescing, snapshots and `observe.sessions` in `pluginsmod`. Ship it together with one real plugin, preferably an attention relay.
3. **PRs.** A change hook and a stored change time in `prworkflow`, and `observe.pulls`. Until then the host omits `pullRequests`.

Each stage is its own PR and is useful or harmless without the next.

## Open decisions

1. **Is best-effort state enough, or must no event be lost?** Recommended: state with snapshots. Choose a durable log only if you want audit or analytics plugins, because it changes the whole design.
2. **Should PRs be in the first version?** Recommended: define them in the contract now and ship them as stage 3. If you doubt the tracker workflow, drop `observe.pulls` and add it in a later minor.
3. **Checks for only watched PRs, or for every linked PR?** Recommended: only watched ones. It costs no extra forge requests, but a user has to turn the watch on.
4. **May the user approve all projects at once?** Recommended: no, pick them by name. It is more work with many projects, and housekeeping does not see work in projects you did not pick, but a new client project is never exposed by accident.
5. **Should updates include the session title or project name?** Recommended: no. The cost is that a plugin watching several projects can tell them apart but not name them. If that is too vague, add a label the user types when approving a project before considering titles.
6. **Should a plugin's own sessions be left out?** Recommended: yes, because it stops a plugin from triggering itself. The cost is the polling described under grants and scope. The alternative is to send them marked `own: true` and rely on every plugin to handle that.
7. **Build it before a plugin needs it?** Recommended: do stage 1 only once you have picked the first real plugin, and build that plugin with stage 2.

## Consequences

Plugins can react to work they did not start, without receiving its content or any control over it. ocman keeps no new queue and no per-event history. Plugins must be written around state: they merge updates, accept that short-lived states can be skipped, and remember what they have already acted on. Workflows that need every event are not served. Approval gains a second dimension, a project list next to the grants, which later capabilities could reuse.
