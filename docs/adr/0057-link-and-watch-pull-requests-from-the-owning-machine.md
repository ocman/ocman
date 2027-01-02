# Link and watch pull requests from the owning machine

After an agent opens a pull request, its checks fail or reviewers comment while nobody is looking at the session. Ocman can only bring that back to the right session if it knows which pull request belongs to which session.

## Decision

Ocman saves links between sessions and pull requests, and the machine that owns the session looks after them.

- **Links are made automatically.** When a turn ends, ocman looks for pull requests that the agent or its subagents created and links them. It does not depend on the agent doing so. The forge's creation time decides, so a pull request that was only mentioned is not linked.
- **Unlinking is final.** The automatic link does not come back.
- **A link belongs to the ocman session,** not to a platform, because a conversation can move to another platform.
- **A linked pull request looks the same everywhere.** The Linked PRs panel and the Lineage pane show one badge with the same check results. Without checks, a green badge in Lineage looked like passing checks next to a yellow one in the panel. Checks are shown only for a head commit the forge has confirmed, because a saved link can still name a replaced one. The newest read by either pane decides for both.
- **A draft with failed checks shows as failed,** even while another check is pending. A check that never reported back otherwise kept an idle draft "running" for weeks. An open pull request still shows running checks first.
- **Watching is a separate choice.** Most watches are started by an agent through MCP, when the user asks for it. Ocman asks for no extra confirmation there; the tool's instructions tell the agent not to watch unasked. The dashboard does ask, because follow-ups can use model credits. A link alone never starts an agent.
- **A watch reports changes through the message queue** ([ADR 0041](0041-queue-follow-up-messages-on-the-server.md)): newly failing checks, all checks passed, new feedback and new merge conflicts. It does not interrupt a running turn.
- **The owner polls,** with its own credentials, and continues while the hub is away. A disconnected owner is skipped; the hub does not take over.
- **A watch ends by itself** when the pull request is merged or closed, after eight failed reads in a row, or after ten updates in a row with only comments. The last limit prevents two automated parties from answering each other forever.

## Consequences

Each machine that owns sessions needs its own forge credentials. Polling means that a change arrives after a few minutes, and quiet pull requests are checked less often. After a crash, a notice can arrive twice. Usage is described in [Pull requests](../features/pull-requests.md#watch-checks-and-feedback).

Dashboards and notifications count active watches every few seconds, while nearly all saved links are settled. The count uses an index that holds only the links it counts. SQLite uses it only while the query has exactly the same condition, so a change to what counts as active needs a new index in a new migration.

The watch poll reads only the links it can act on, through an index of its own with the same restriction. Those are watched links, links with an undelivered notice, and links an older hub saved for a session on another machine, which still have to move to that machine. The notice that a pull request was merged or closed is not active work, so the index for counting leaves it out.

A link does not store its platform, so every reader has to look it up. Readers of many links look all of them up together, with a number of queries that does not grow with the links. The result must be the same as looking up each link by itself. The watch poll is the exception. It looks up each link just before acting on it, because reading the forge for earlier links takes time and a conversation can move meanwhile. The pull request list of a project asks only for the pull requests on the page.
