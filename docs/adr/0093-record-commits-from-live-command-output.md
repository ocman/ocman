# Record commits from live command output

A user wants to see which commits a session made, and where in the conversation each one happened.

## Decision

Ocman records a commit when it sees the summary line of `git commit` in the live output of an OpenCode shell command. Session Info lists these commits.

- **It is best effort.** Ocman does not search old transcripts, poll the repository, install Git hooks or catch up after a lost connection.
- **A record is what Git printed at that time:** the short SHA and the branch. A later amend, rename or deleted branch does not change it. An amended commit appears as an extra entry.
- **The owning machine records and stores.** This continues without an open browser or a connected hub. A hub reads the list from the owner and never uses its own rows instead.
- **A commit links to the command that made it.** Older history is loaded only when the user selects the commit.

## Consequences

Commits made while ocman is stopped or disconnected are missing, and so are commits in sessions of other platforms. The list is a help, not a complete record; Git is. Usage is in [Session commits](../features/session-commits.md).
