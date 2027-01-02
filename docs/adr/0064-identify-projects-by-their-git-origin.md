# Identify projects by their Git origin

The same project can be checked out several times, on one machine or on several. The path cannot show that, because it differs per machine, and the same path can hold something else on another one.

## Decision

Ocman identifies a project by the address of its Git `origin`.

- **Different forms of the address are equal.** SSH and HTTPS addresses of the same repository give the same project.
- **Without an origin, the directory name is used.**
- **A repository is one project,** including all its worktrees and subdirectories.
- **Remotes send their project list to the hub,** which keeps it. Starting a session then does not have to ask every machine.
- **Users can merge projects that ocman does not recognize as the same.** A merge changes only how this hub displays them. Sessions keep their directory and machine, and a merge survives a change of the Git remote.
- **The backend works out the final list.** The frontend receives only the resulting projects and their totals.
- **The list on each machine is refreshed in the background.** A reader gets the last known list at once. Totals add up one stored summary per session ([ADR 0053](0053-calculate-analytics-from-stored-history.md)), which includes its number of messages.
- **Git runs only for folders that exist.** Most folders in a long history have been deleted, and asking Git about each of them made every start expensive. A deleted folder keeps its last known origin, or is identified by its name when none is known, until it exists again. Only a clear "does not exist" counts as deleted. After any other error Git is still asked.
- **New activity refreshes the list at most once every 10 seconds.** Reading the list starts the refresh, or plans one for the end of the interval. If a refresh is still running then, the planned one waits another interval. Every stored message makes the list outdated, and every changed list makes open dashboards read it again, so without a limit the two kept each other going while an agent worked. Refreshes that a caller waits for are not delayed. Open dashboards share one search in the background for new projects among the latest activity, and none of them waits for it. Each new list starts that search afresh, and a failed search is repeated by the next read. A new project it finds refreshes the list at once, but one can wait for the planned refresh when the record of its first commit was already cleaned up.

## Considered and left out

Adding up the hourly summaries would also have given the number of messages, without a database migration. It still needs a lookup for every session, and those lookups took most of the time of a refresh.

## Consequences

Message counts, tokens and last use in the project list can be about 10 seconds behind while agents work. Two unrelated repositories without an origin but with the same directory name can be taken for one project. Parts of a monorepo cannot be separate projects. A newly connected machine's projects appear only after its first list arrives. The design is in [spec/multi-remote-support](../../spec/multi-remote-support/architecture.md).
