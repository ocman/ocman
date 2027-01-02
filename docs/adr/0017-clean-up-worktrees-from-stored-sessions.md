# Clean up worktrees from stored sessions

Ocman creates a worktree for most sessions, and archiving a session leaves its worktree behind. Cleanup exists to remove those checkouts, but it had removed eight ever while hundreds piled up. It treated a finished turn as pending work, kept every checkout with ignored files, and depended on each agent platform answering. A platform that was slow, removed, or confused by one session blocked all the others.

## Decision

Ocman removes a managed worktree seven days after its sessions were archived and went quiet. It decides from its own databases.

- **The database is the authority.** The machine that owns the worktree reads all its sessions from the session catalog, the conversation history and the last recorded live state. Sessions of a removed platform count like any other: archived ones can be cleaned up, unarchived ones protect their checkout.
- **The last check reads only one checkout.** A sweep starts with all sessions, but that list never allows a removal. The owner checks again while work on the worktree is paused, with a new read of the sessions in that checkout, so the pause stays short. It still looks at the whole history for damage: one session without complete data, or bound to another source, stops every removal.
- **Platforms can only add a veto.** Connected platforms are asked for sessions in the checkout that ocman doesn't know. Listing them is slow, so one list serves many removals and can be up to 20 minutes old. No answer within 20 seconds is not a veto, but that platform is asked again within minutes instead of being left out for the life of the list. They are asked only when a checkout is left to remove after the early check, if that check could run. OpenCode lists its sessions without their creation time, because its database stores gigabytes of permission data in front of it. Ocman looks that time up only for a session it doesn't know yet, and a failed lookup never drops the list. GitHub Copilot's files also show which sessions are open now, in the Copilot home that ocman uses on that machine. Reading them is quick, so that is checked right before each removal.
- **Archiving says the conversation is over.** A session waiting for its next message doesn't hold its checkout. An unanswered permission or question, a queued message or background work does.
- **Ignored files are disposable.** Tracked edits and untracked files keep a checkout. Ignored files are deleted with it, including `.env` files and local databases.
- **Branches and history always stay.** The next message to the session recreates the checkout from its branch. That makes a removal recoverable, except for ignored files.
- **Merge state is not checked.** The branch survives, so unmerged work is not lost. It also means that squashing or rebasing instead of merging makes no difference.
- **A removal pauses only its own worktree.** A message or terminal must not start in a checkout that is being deleted, so both take the same lock. The lock names the path and the sessions that use it. Work on other sessions continues, and work that can't be matched to a session or directory waits for every removal. A launch into a new worktree waits for removals in its project, because Git may hand it an existing checkout.
- **Removals are spread out.** Each one pauses work on its worktree, so an hourly sweep tries at most 25.
- **A checkout that can't be removed uses no attempt.** Most checkouts that stay for long have uncommitted changes. They used up the 25 attempts and paused work each time, while removable ones waited. The owner now runs its Git and terminal checks once before the pause. That early check can only rule a checkout out: every check is repeated during the pause. Nothing remembers the result, so a checkout that is cleaned up later goes in the next sweep. A hub can't run the early check on a remote machine, so there a failed check still uses an attempt. So does the first attempt on a checkout whose activity was not recorded yet.
- **Checkouts that Git no longer lists are skipped early.** They are most of the list, and nothing is left to decide for them. Unless activity still has to be recorded, Ocman looks at the archive times before it lists a project, because listing starts Git or asks another machine.
- **Removal on request stays stricter.** It has no seven quiet days behind it, so it still asks connected platforms whether their sessions are idle, and refuses one that waits for a message.

## Considered and left out

- **One lock for all session work.** Cleanup used this first, but every message on the machine waited for each removal.
- **Looking up a session's directory for every change.** Cleanup already knows which sessions use the worktree, so the lock names those and a pin or read marker needs no lookup.
- **Asking each platform for its live state before every removal.** It catches more, but one session that changed directory made the Claude check fail for every worktree, and a removed platform can never answer.
- **A list of ignored files that are safe to delete.** Each project ignores different files, so the list would never be complete and most checkouts would stay.
- **Waiting longer after each failed check.** Later sweeps would be cheaper still, but a checkout that was cleaned up would also have to wait. The early check pauses nothing, so it can run every time.
- **Removing worktrees once their branch is merged.** Squash and rebase merges are hard to recognize, and the branch is kept anyway.

## Consequences

Cleanup is only as current as ocman's import. An agent started outside ocman that sits idle in an archived worktree for the full seven days is not noticed, unless it is GitHub Copilot with the home that ocman uses.

Activity times decide when the seven days start again. The database read and the platform adapters, which hubs still use for remote machines, must derive the same times. Otherwise every session's wait restarts.

[Archived worktree cleanup](../features/worktree-cleanup.md) describes the full list of checks.
