# Isolate parallel sessions in worktrees

Two sessions in one checkout overwrite each other's edits, trigger each other's rebuilds and stage each other's files. A session can therefore run in its own Git worktree.

## Decision

- **The user or caller chooses a worktree; it is one target among others.** Linked worktrees, directories without Git and repositories without a usable commit use the current checkout.
- **Paths are predictable.** A worktree lives in `<repo-parent>/.worktrees/<repo>/<slug>/`, outside the main checkout. The slug only names the directory. Git always receives the branch name unchanged.
- **Git is the source of truth for which worktrees exist.** Ocman lists them on demand. A table of its own would drift as soon as someone removed a worktree by hand.
- **New branches start from the remote's default branch,** unless the caller chooses another base. Ocman uses `origin`, or the only remote if it has another name.
- **Fetching is best effort.** Ocman refreshes the base at creation, within two seconds. If that fails, it uses the last known remote or local state, so a new branch can miss recent commits. Existing branches and explicit local refs are never updated automatically.
- **Four processes write a new checkout.** Git uses one by default. Writing thousands of files was what made some starts take many times longer than others on a busy machine. A `checkout.workers` setting in the user's Git configuration takes precedence.
- **Worktree sessions share the project's runtime.** Each session has its own working directory, not its own agent server or tmux session.
- **Approvals do not travel.** A worktree or child session never copies another session's approvals, rules or permission mode.

## Considered and left out

- **One agent process in tmux per worktree.** This was the first design. It was removed when all sessions of a project moved to one shared instance.
- **Assuming `main` as the base.** The origin knows its default branch, and not every repository uses that name.
- **Joining worktrees and sessions in the Git code.** Listing worktrees stays independent of platforms.

## Consequences

Worktrees isolate files, not ports, databases or other machine-wide state. Checkouts accumulate, so archived sessions' worktrees are [cleaned up separately](0017-clean-up-worktrees-from-stored-sessions.md). The original design is in [spec/worktree-sessions](../../spec/worktree-sessions/architecture.md); its launch model is superseded.
