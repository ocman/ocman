# List linked pull requests across machines

Work started from ocman leads to pull requests in many projects and on several machines. The forge shows them one repository at a time and does not know which session made them.

## Decision

The Pull requests page lists every open or draft pull request that is linked to a session, on this machine and on connected ones. Those are the pull requests ocman already has data about and that matter to its user, so it does not list everything open on the forge.

- **Grouped by next step:** needs you, ready to merge, waiting, or stale. The backend decides the group, and the page and the MCP overview use the same result.
- **Saved data first.** The page opens from saved links and the synced data of remotes. It never waits for a forge.
- **One bounded background run reads the forge.** It rereads the longest unread pull requests, a limited number at a time, and respects rate limits. It reads only check summaries; individual checks load when the user asks for them.
- **Missing machines are named.** When a machine is offline or still syncing, the page says that its pull requests may be missing.
- **Merging needs a confirmation and a fresh check.** Ocman rereads the pull request and its checks, pins the commit the user saw, and uses the forge's default merge method. The forge enforces reviews and branch protection. Ocman never merges by itself, and agents cannot merge through its MCP tool.
- **Fixing starts a session** on the pull request's branch, after a dialog.

## Consequences

A pull request opened outside ocman appears only after somebody links it to a session. Statuses can be slightly old when the page opens. New review comments are not shown, because the list does not read them. The page needs local access. Usage is described in [Pull requests](../features/pull-requests.md#find-open-pull-requests).
