---
title: Archived worktree cleanup
weight: 48
---

Ocman automatically removes eligible managed worktree checkouts seven days after
their sessions are archived. It keeps the sessions, conversation history and
local branches, including unpushed commits. Main checkouts are never removed.

## Timing and activity

Cleanup runs at startup and hourly. It tries again after five minutes when an
application task or an unfinished history import held back worktrees on this
machine. Each session's deadline is seven days after
the later of its archive time and last recorded interaction. Sending messages,
running commands, changing session metadata, reading or pinning a session,
changing its queue, and opening or using its managed terminals postpone cleanup.
New activity observed from an agent also starts a fresh seven-day period, using
the owner's or hub's observation time rather than trusting remote clocks.
Background polling and repeated reads of unchanged agent timestamps do not
postpone cleanup.

Open **Background tasks** from the session sidebar footer to inspect cleanup. Its recurring
entry shows the latest result, hourly cadence, run count and next-check hint.
Progress counts checked checkouts, with counters for removed, retained,
already-removed checkouts and unavailable owners. Retained checkouts are normal
safety decisions, not failed cleanup jobs.

## Inspecting cleanup logs

At the normal INFO log level, filter on `component=worktreecleanup`. Each sweep
has a `sweep_id` shared by its checkout outcomes and unavailable-owner records.

- `worktree cleanup sweep` reports `status`, `duration_ms`, `targets`, `checked`,
  `removed`, `retained`, `already_removed`, `unavailable_owners` and
  `retained_by_reason`. Empty sweeps also produce a summary. A cancelled sweep
  reports `status=cancelled` and only counts checkouts it actually checked.
- `worktree cleanup checkout` identifies the owning machine as `remote_id` and the
  checkout as `worktree_path`, with an `outcome` and bounded `reason_code`.
- `worktree cleanup owner unavailable` identifies an owner skipped because its
  inventory is unavailable, it is disconnected, or it cannot perform cleanup.

Common retention codes are `session_not_archived`, `session_grace_period`,
`directory_grace_period`, `session_pending_work`, `owner_busy` and `removal_limit`. Checkouts can also be
retained for `unsafe_worktree_identity`, `worktree_inventory_failed`,
`eligibility_read_failed`, `receipt_write_failed`, `uncommitted_changes` or
`owner_check_failed`. `uncommitted_changes` means you have to commit, stash or
delete files before cleanup can remove the checkout. A dirty checkout on a remote
machine is still reported as `owner_check_failed`.
`owner_check_failed` includes owner-side filesystem, terminal and session
rechecks. Raw error details remain at DEBUG level rather than exposing arbitrary
owner or Git error text in INFO logs.

A completed sweep with `removed=0` means nothing was removed, not that cleanup
failed. Compare its retention counts and unavailable owners across successive
sweep IDs. Logs provide run history only for as long as your log storage retains
them; the Background tasks entry and checkout recovery records are not a complete
run-history archive.

## Eligibility

Unarchiving cancels eligibility. Archiving again starts another seven-day
period. Snoozing is not archival for cleanup purposes. When several sessions use
one checkout, every session must qualify. Native child sessions may inherit
their parent's archive, but their own activity and pending work still protect
the checkout. Unknown or orphan worktrees are not swept.

The machine that owns the worktrees reads all of this from its own databases,
not from the agent platforms. Sessions of a platform or connection you disabled,
removed or uninstalled therefore still count: archived ones can be cleaned up,
and unarchived ones still protect their checkout.

Existing archives receive a fresh seven-day grace period when this feature's
schema is first installed. Deadlines and recovery receipts survive restarts.

## Safety checks

Cleanup retains a checkout when any check fails or cannot be completed:

- An owning session is active, has an unanswered permission or
  question, queued messages, or background work. A finished session that only
  waits for your next message doesn't count. Pending owner-local application tasks also
   defer cleanup. Inline observations of scheduled checks do not count as pending
   executions, so tracking maintenance cannot block cleanup itself.
- A managed terminal or tmux session still uses the checkout.
- A connected platform reports a session in the checkout that Ocman has not
  imported, or an Antigravity conversation has it as an additional workspace.
  A platform that is gone or can't answer doesn't block cleanup. This list can be
  up to 20 minutes old. Listing gets 20 seconds in total, and a platform that
  didn't answer is asked again after a minute or two.
- GitHub Copilot has a session open in the checkout, also one that Ocman knows as
  finished. Copilot's own files tell, so this is checked right before the removal.
  It covers the Copilot home that Ocman uses on the worktree's machine, not a
  Copilot that runs with another home.
- Tracked edits or untracked files exist. Ignored files don't count: they are
  deleted with the checkout, including ones such as `.env` or a local database.
- Git reports a locked worktree, detached HEAD, submodules or an unfinished Git
  operation. Submodule checkouts are retained even when they appear clean.
- The path is not a direct child of the project's managed `.worktrees` directory,
  crosses a symlink, or its branch or HEAD changed during the checks.
- The owner is disconnected, its inventory is incomplete, or its version cannot
  perform guarded cleanup.

Removal uses `git worktree remove` without force. It never runs `git clean`,
deletes branches, or recursively deletes arbitrary directories. The owner
rechecks session inventory under the same mutation fence used by session
delivery, creation, archive changes and terminal launches. External processes
that Ocman does not manage can still race filesystem checks, so avoid running
untracked external workloads in archived worktrees.

A session you run outside Ocman counts from the moment Ocman imports it. An
external agent process that sat idle for the whole seven days isn't detected,
except for GitHub Copilot sessions in the home that Ocman uses.

The fence covers one worktree. While a removal holds it, messages, terminals and
archive, pin or queue changes wait only when they concern that worktree or a
session in it. Starting a session in a new worktree waits for removals in the same
project, because Git may give it an existing checkout. Everything else continues.
Work that Ocman can't match to a session or directory waits for every removal.

Automatic removal gets 15 seconds. One that takes longer is stopped and recorded
as a failure, and can leave a partly deleted checkout. Removing a worktree yourself does not hold the
fence and gets two minutes.

One sweep tries at most 25 removals, because each one pauses work on its worktree. The
rest are retained as `removal_limit` until a later sweep. On the machine that runs the
sweep, checkouts with uncommitted changes, an open terminal or an unsafe Git state are
normally found before that. They pause nothing and don't count toward the 25.

Agents can also remove a worktree when you ask them to, through the
[`worktrees` MCP tool](../mcp/#list-and-remove-worktrees). It uses the same file,
Git, terminal and session checks and holds the same fence, but gets two minutes
to delete the files. Unlike automatic cleanup, it refuses a session that waits on
you, even when it only waits for a next message, unless its platform is gone. It
also asks connected platforms whether their sessions are idle. It doesn't require archived sessions or the seven-day wait,
doesn't wait for pending application tasks, and accepts a detached HEAD whose
commit is on a local or remote-tracking branch.

## Resuming a cleaned session

The next session mutation or terminal launch recreates its checkout at the
original path from the retained branch. No new session is created. Ocman refuses
to overwrite an existing path or recreate a missing or changed branch. Such
recovery failures block the operation instead of silently switching directories
or losing history.

Cleanup attempts retain their latest removal failure in the application's
`worktree_cleanup_checkout` records once they reach owner-side removal admission.
Earlier eligibility skips are visible in the INFO outcome logs even when no
recovery receipt was created. Unsafe checkouts are retried on later sweeps.

## Implementation

[ADR 0017](https://github.com/ocman/ocman/blob/main/docs/adr/0017-clean-up-worktrees-from-stored-sessions.md)
explains why cleanup works this way.

```mermaid
flowchart LR
    Archive[Archive and session activity] --> State[(state.db timestamps)]
    Resume[Session creation or terminal launch] --> Directory[Owner and directory activity watermark]
    Directory --> State
    State --> Worker[worktreecleanup hourly worker]
    Worker --> Tasks[Recurring Background tasks receipt]
    Worker -->|owner-qualified request| Host[hostsvc local or remote owner]
    Host --> Fence[Activity fence and fresh safety checks]
    Fence --> Git[Guarded Git removal]
    Git --> Receipt[(Retained branch and recovery receipt)]
    Resume --> Receipt
    Receipt --> Restore[Recreate original checkout]
```

`internal/worktreecleanup` owns the joined worker, activity observations and
recovery receipts. `internal/state` owns archive persistence and the mutation
fence. A removal takes it for a path and the sessions known to use it, then checks
under it that no other session does. Paths on this machine are compared after
resolving symlinks. `internal/hostsvc/local` performs owner-side filesystem and terminal
checks through `internal/git`. Dedicated authenticated gRPC operations preserve
that boundary for remote owners and fail closed on older versions.

`StoredSessions` builds the owner's session inventory from the conversation
history, the session catalog and the last recorded live observations. It works
without an adapter. A hub reads a remote owner through that owner's adapters, and
the owner repeats the checks against its own databases.

Slow reads happen before the mutation fence, because work on the checkout waits for it.
Connected platforms list their sessions once per ten minutes at most. A sweep lists the
Git worktrees of a project at most once to find checkouts that are already gone, and
normally only for projects with sessions archived at least seven days ago. A session with
activity that isn't recorded yet can cause that listing sooner. Gone checkouts never take
the fence.

Before the fence, the sweep also runs the Git and terminal checks once, and asks the
platforms only when a checkout passed those. These checks and the ones under the fence
each read Git again instead of using the sweep's list. Two kinds of checkout skip the
early checks: one with activity that isn't recorded yet, and one whose project could not
be listed. This holds for the machine that owns the worktrees. When a hub
cleans up a remote machine, the hub holds its own fence during the request, which
can include the owner listing its sessions. That fence also covers only the one worktree. Under its own fence, the owner reads only its own database, repeats the
Git checks and removes the files.

That read covers the sessions in the one checkout. It lists the distinct stored
directories, selects the ones inside the checkout with the same path rules as the
sweep, and reads only those sessions. Prompts and halts of their child
sessions in other directories are included. A session anywhere on the machine that
has no sidebar row or belongs to another source still fails the whole check.
Removal on request works the same, and also resolves symlinks in those directories.

Each sweep reads the archive history once and groups sessions by checkout, so
ineligible checkouts are rejected without holding the mutation fence. That
snapshot never authorizes a removal or records activity. Every remaining
checkout, and any with activity not yet recorded, repeats all eligibility checks
with current archive state under the fence.

Directory admission writes one owner-scoped activity watermark instead of loading
session inventories or accounting summaries. Nested managed paths renew the whole
checkout. Both the sweep and the owner's final removal check read that watermark
under the mutation fence. Hidden children receive the same grace period without
adding history reads to session startup.
