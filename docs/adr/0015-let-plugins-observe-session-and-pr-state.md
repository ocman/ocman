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
- **PR watches.** `prworkflow` compares PR snapshots and queues a message into the linked session. Only a watched link reads checks. A link that is not watched gets its open, merged or closed status refreshed, but not its checks. Gap: the result reaches the session's agent and nobody else.
- **Routines and webhooks.** Both bring work into ocman. Gap: neither reports out.
- **The in-process bus.** `module.Bus` publishes a session's idle edge and first prompt to modules. Gap: no failure, prompt or PR topic, and not a plugin interface.
- **ocman's HTTP API, MCP endpoint or databases.** A plugin process receives no ocman credential. As native code running as the user it could still find one, or open the database files. Gap: unsupported, unscoped, and it polls private formats that change without notice.

## Workflows

An event belongs in the first version only if at least two independent workflows need it. These are candidate plugins. None of them exists yet.

- **Attention relay.** Light a desk lamp or page someone when a session needs the user, fails or finishes, and withdraw the signal once it is handled.
- **Tracker sync.** Move a ticket when its session is blocked, has failed or has finished, and when the PR's checks turn green or red.
- **Machine housekeeping.** Keep the machine awake, or a test environment running, while sessions work. Release it when they stop.

| State | Attention relay | Tracker sync | Housekeeping |
| --- | --- | --- | --- |
| Session idle | finished | finished | release |
| Session failed or interrupted | alert | mark failed | release |
| Session needs the user | alert | mark blocked | |
| Session busy | withdraw the alert | mark in progress | hold |
| PR checks, merged or closed | alert on failure | update the ticket | |

Busy is included because without it nothing says that a prompt was answered or that a failed session is running again.

Left out for lack of a second workflow: session created, archived or renamed, cost and usage, commits, review comments, merge conflicts, Factory, routines, Inbox and queue changes.

## Decision

Add a capability, `observe` 1.0, through which the host tells a plugin the **current state** of the sessions and watched PRs in the projects the user approved. It reports state, not a log of events. The latest state replaces earlier ones, and a full snapshot after every start repairs whatever was missed.

### Protocol

The host makes one kind of call, `observe.update`, with a ten-second deadline. The plugin acknowledges with `{}`. There is no plugin-to-host method, so there is nothing to poll and no way to name a session.

```json
{"snapshot":false,
 "sessions":[{"sessionId":"ses_01","projectId":"project-123","state":"busy","needsUser":true,
   "occurrenceId":"occ:5f1c…","changedAtUnixMs":1791500000000,
   "url":"https://ocman.example/session/ses_01?platform=opencode"}],
 "pullRequests":[{"sessionId":"ses_01","projectId":"project-123","host":"github.com","repo":"acme/app","number":42,
   "headSha":"9d2e…","status":"open","checks":"failure","changedAtUnixMs":1791500000000,
   "url":"https://ocman.example/session/ses_01?platform=opencode"}]}
```

- `state` and `needsUser` use the words of session 1.10: `busy`, `limited`, `idle`, `error` or `interrupted`, plus a boolean. `needsUser` is stricter here than in `status`, which counts every pending prompt. It becomes true only after auto-approval has left the prompt to the user, the point where conversation notices are sent today. A prompt that the judge approves is never reported.
- `occurrenceId` identifies the finished turn or the newest waiting prompt. It is an opaque hash that stays the same when the same fact is sent again, including after a restart. It is omitted while a session is simply busy.
- `checks` is `unknown`, `pending`, `success` or `failure`. `status` is `open`, `draft`, `closed` or `merged`. A PR is identified by session, host, repository and number.
- `sessionId` is the same public ID that `session.v1` uses. It stays the same when a conversation switches platform, and no plugin method accepts it as authority.
- `projectId` is the owner's opaque project ID. It is omitted when the owner cannot resolve exactly one.
- `url` is the plugin's way to bring the user back. The host builds it, as it does for conversation notices. Without `OCMAN_PUBLIC_BASE_URL` it is a loopback address. Opening it needs ocman sign-in as usual.

Prompts, replies, titles, directories, branches, permission details, error messages, tool output, check names and PR titles are never sent. Titles are excluded because they often summarize the prompt.

This is a new capability instead of `session` 1.11 for two reasons. Every `session` declaration must request `session.run`, and watching must not imply that. Versions are also negotiated per capability, so an observer does not have to follow session minors.

An older host leaves an unknown capability out of the handshake and the plugin keeps running. Like `nav-badge` and `notice`, the host offers `observe` only once a matching grant is approved. The first snapshot is always sent, even when empty, so a plugin that receives none knows that observation is unavailable. Later minors may add fields and state values. Plugins must ignore fields they do not know and treat an unknown state as no information.

### Grants and scope

- `observe.sessions` allows session entries. `observe.pulls` allows PR entries. The declaration needs at least one of them and `scope: "owner"`. Neither implies a `session.*` grant, and no `session.*` grant implies them.
- The user picks projects from a host-rendered list when approving either grant. An empty list means nothing is observed. There is no "all projects" choice, and new projects are never added automatically.
- **The project list is stored with the grants, not as a plugin setting.** The `project` setting of `conversation.v1` is the obvious precedent, but a settings change rolls back when the plugin fails to restart. A plugin could then keep a project by refusing to start without it. Grant changes are saved first and never rolled back.
- A session belongs to the project whose repository contains its directory, worktrees included. Display associations from `session.associate` do not count.
- Subagents are not reported separately. Their prompts count as the top-level session needing the user.
- The plugin's own sessions are left out. It already has callbacks for them, and a plugin that starts a session whenever one goes idle would otherwise trigger itself.
- Scope is owner-local. A plugin sees sessions of the machine it is installed on. The hub neither forwards remote sessions to its plugins nor stands in for a disconnected owner.

Revoking a grant, removing a project or disabling the plugin takes effect before the request returns. The change is saved, and the process is stopped or restarted under the lifecycle lock that also admits calls. The host checks enablement, grant and project again for every call. After a restart the new snapshot no longer contains the removed project. What the plugin already received cannot be taken back.

### Delivery

Delivery is best effort for individual changes and convergent for state: a plugin that keeps running ends up with the current state, but may never hear about states in between.

- **Trigger.** A lifecycle, prompt or PR change only marks the session or PR as changed. The host reads the state when it sends, so an old edge cannot report an old state.
- **Coalescing.** Changes are collected for about one second, with one entry per session or PR. A session that goes idle and immediately starts its next queued message may never be reported as idle, which is what an alert wants.
- **Ordering.** Each plugin has at most one update in flight, so a newer state never arrives before an older one. Order between different sessions means nothing.
- **Deduplication.** An unchanged state is not sent again while the plugin runs. A retry or a snapshot can repeat one, so plugins remember the `occurrenceId` values they have acted on.
- **Failure.** A failed or timed-out update puts its entries back unless a newer change is already waiting, and is retried with backoff up to one minute. There is no attempt limit and no dead letter, because a retry sends the current state.
- **Backpressure.** Pending entries are limited to 500 per plugin. Beyond that the host drops them and sends a snapshot instead. A slow plugin can never delay a session, a PR watch or another plugin. An update uses one of the plugin's concurrent call slots, and a full plugin is retried later.
- **Snapshot.** A snapshot replaces everything the plugin knew: whatever is missing is gone or out of scope. It is sent whenever the process becomes ready, after an overflow, and when an entry leaves scope, for example because the session was archived or the watch stopped. It holds up to 500 unarchived sessions active in the last seven days, the limits Web Push uses, with busy and waiting sessions first, plus their watched PRs. A `truncated` flag says when there were more.
- **Restart.** Neither side stores a queue. After a plugin or host restart, the snapshot shows where each session stands now. A turn that finished while the plugin was down appears as idle with a new `occurrenceId`. Something that began and ended entirely in that gap is lost.

PR state is as fresh as the watch behind it: polled about every two minutes, and every five once a PR is quiet. Observation starts no polling of its own. The final merged or closed state is sent before the ended watch drops out of the next snapshot.

### Why not the `session.v1` outbox

| | `session.v1` outbox | `observe` |
| --- | --- | --- |
| What is owed | Reply text that exists nowhere else for the plugin | State that ocman can read again |
| Guarantee | At least once, in order per session | Latest state, eventually |
| Storage | A row per completed turn, with receipts and pruning | Memory, bounded per plugin |
| Repeated failure | Dead letter after six attempts, which blocks that session and has no retry or discard control | Retry with newer state |
| Full backlog | Refuses the plugin's new runs | Drop and send a snapshot |

The last row decides it. The outbox can push back because the plugin causes its own work. Here the user and other agents cause it, and they cannot be paused, so a durable queue could only grow or drop. A plugin that was off for a week should also not replay a week of alerts. None of the three workflows needs a complete history.

### SDK and conformance

- `sdk/protocol` gets the types, validation, an `ObserveBroker` for authorization and calls, and a README section. `sdk/plugin` aliases the types and adds `ObserveHandler`, which checks and decodes an update before passing it on. The handler must acknowledge first and do slow work afterwards: a call that ignores cancellation for three seconds terminates the plugin.
- The fixture plugin gains the capability and shows how to merge updates and remember occurrences.
- `conformance.RunObserveGrants` checks the declaration, that nothing is dispatched without a grant or after revocation, that a snapshot replaces earlier state, that a repeated occurrence is acknowledged, that unknown fields and states are tolerated, and that every update is acknowledged with `{}`.
- Host tests cover what an executable test cannot: project matching, remote and subagent sessions, exclusion of own sessions, judge-approved prompts, coalescing, overflow, restart, and a closed payload that contains no title, path or text.

## Privacy and abuse

With the grants, a plugin learns through a supported interface things it was never told before: that a session exists in a chosen project, when it works, stops, fails and waits, and which PRs belong to it, including PRs in repositories outside the project. Over time that shows a person's working hours and how quickly they respond. The approval screen must say so in those words, name the chosen projects and say that a plugin can pass on what it learns.

The grants are not a sandbox. A plugin is native code running as the user and can already read ocman's files. They make the honest path narrow and visible, but do not contain a hostile plugin.

An observer cannot prompt, abort, answer or open a session through this capability. A plugin that also holds `session.run` can start new sessions in response to others, and two such plugins could keep triggering each other. Excluding a plugin's own sessions does not prevent that. The session grants and their existing limits remain the control, and the approval screen should point out the combination.

## Considered and left out

- **A durable event log with cursors.** It would let a plugin catch up completely, at the cost of retention, pruning and gap rules in every plugin. Analytics or audit plugins would need it, and nobody has asked for one.
- **Separate events such as `session.idle` and `session.failed`.** Each lost event would leave a plugin wrong until the next one. State repairs itself.
- **Host-to-plugin `event` frames.** They have no acknowledgment, so the host could not tell a slow plugin from a healthy one. They would also change the direction rules of the stream that every SDK enforces.
- **A plugin-to-host read or subscribe method.** The snapshot covers it, and without one a plugin cannot probe for sessions.
- **Reporting titles or project names.** Useful in an alert, but they reveal content. The link shows them after sign-in.
- **Checks for linked PRs that are not watched.** Reading them would add forge polling the user did not ask for. A plugin can query a forge with its own credentials, as ADR 0013 already concluded.
- **Observing remote sessions from the hub.** Approval belongs to the owner. The plugin can be installed there.

## Staged implementation

1. **Contract.** `observe` 1.0 in the SDK with the broker, handler, fixture, conformance test and documentation. No host offers it yet.
2. **Sessions.** The project list stored with the grants, with its approval UI and remote management. State-change hooks for sessions, and coalescing, snapshots and `observe.sessions` in `pluginsmod`. Ship it together with one real plugin, preferably an attention relay.
3. **PRs.** A change hook in `prworkflow` and `observe.pulls`.

Each stage is its own PR and is useful or harmless without the next.

## Open decisions

1. **Is best-effort state enough, or must no event be lost?** Recommended: state with snapshots. Choose a durable log only if you want audit or analytics plugins, because it changes the whole design.
2. **Should PRs be in the first version?** Recommended: define them in the contract now and ship them as stage 3. If you doubt the tracker workflow, drop `observe.pulls` and add it in a later minor.
3. **Only watched PRs, or every linked PR?** Recommended: only watched ones. It costs no extra forge requests, but a user has to turn the watch on.
4. **May the user approve all projects at once?** Recommended: no, pick them by name. It is more work with many projects, but a new client project is never exposed by accident.
5. **Should updates include the session title or project name?** Recommended: no. If alerts turn out to be too vague, add a separate grant for titles later.
6. **Should a plugin's own sessions be left out?** Recommended: yes. The cost is that a status display must combine this with its own `session.v1` callbacks.
7. **Build it before a plugin needs it?** Recommended: do stage 1 only once you have picked the first real plugin, and build that plugin with stage 2.

## Consequences

Plugins can react to work they did not start, without receiving its content or any control over it. ocman keeps no new queue and no per-event history. Plugins must be written around state: they merge updates, accept that short-lived states can be skipped, and remember what they have already acted on. Workflows that need every event are not served. Approval gains a second dimension, a project list next to the grants, which later capabilities could reuse.
