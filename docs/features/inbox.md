---
title: Inbox
weight: 45
---

The Inbox collects messages that need attention across connected machines.
Press **Alt+I**, or **Option+I** on macOS, to open it from anywhere in the app.
The first header row combines fuzzy search with All, Unread, and Archived.
Search matches message titles, bodies, originating sessions, source machines, and permission details.
The second row contains the message categories and an actions dropdown with
Archive selected and Archive all read.
Choose **All**, **Primary**, **Factory**, **Routines**, or **Permissions** in the
message-type group. One type is selected at a time; its icon and label are shown,
while the others show icons with hover titles. Each message in the sidebar also
shows its category icon before the title. Older messages appear under Primary.

Opening a message marks it read. Mark unread returns it to the unread list.
The selected message has a unique URL, including its owning machine. Refreshing,
sharing the link, or navigating browser history restores that message. Links to
archived messages also preserve the archived view.
Middle-click a message in the list to archive it without opening it. Row actions
appear on hover or keyboard focus; clicking a message does not keep them visible
after the mouse leaves. Touch screens always show the controls.
Archiving the open message with middle-click, either archive button, or Delete/Backspace opens
the next message below that matches the current filters. If none is below, it
opens the nearest matching message above; if none remain, the reader clears.
This also works in Unread after reading has hidden the current row.
Pinning is a user-only action that keeps selected messages above the rest, in
most-recently-pinned order. Agents cannot pin or unpin messages through MCP.
Messages show their source machine in the reading pane, but there is no machine
filter. Every detail header includes the originating session link, or
"Originating session unavailable" for messages without recorded session metadata.
Archived messages remain readable, but opening them does not mark them read or
change the navigation's unread indicator. Resolved permission actions are hidden.
The Archived view loads 50 messages at a time, most recently archived first,
merged across machines. A permission resolved long after it was asked therefore
appears at the top. Scrolling to the end loads the next batch; while a search or
category filter is active, or the last batch had nothing to show, choose **Load
older messages** instead, so filters only match messages already loaded. Pinned
archived messages keep their pin but stay in archive order. A link to an
archived message that is not in a loaded batch reads that one message from its
machine; a machine too old for that asks to be updated.

Messages are archived once, so new ones only ever join the top of the archive.
While the view is open, new Inbox activity refreshes only the newest batch and
keeps the rest; if that refresh fails, the view keeps the loaded list and offers
**Retry**. When the view is hidden, its batches are dropped and it starts again
from the newest batch when shown.

The hub orders archived messages by archive time, message ID, then machine. For
an archived batch, it asks each machine for at most one batch after the last
message shown and merges the replies:

- The cursor names the last message and its machine, so machines holding a
  message with the same time and ID continue from the right place.
- A machine that answers with a shorter batch holds back older messages from
  the others until its next batch.
- If any machine fails to answer, the batch fails and retrying resumes from the
  same place, so no machine's messages are skipped.
- Machines that predate archive batches send their full archive in one reply,
  which the hub orders and trims. If that archive is too large for one reply,
  the machine is left out of every batch and the view names it until it is
  updated; the hub never walks such a machine's whole archive per batch. When
  the set of left-out machines changes, the view restarts from the newest batch.
- A cursor from a hub that ordered the archive by creation time is rejected,
  and retrying restarts from the newest batch.

The hub fetches active messages from each connected machine in one
request when they fit. If the reply exceeds the size limit, an updated hub and
machine can retry in batches. Initial reads and batch retries use separate
concurrency limits, so neither has to wait for the other to finish.
A single message that exceeds the limit on its
own can still prevent that machine's list from loading. Older versions can
still connect, but their lists remain subject to the single-response limit.

```mermaid
flowchart LR
    Browser[Inbox page] -->|Active| Hub[Hub HTTP list]
    Hub --> Reply[Owner single reply]
    Reply -->|Fits| Hub
    Reply -->|Too large| Pages[Owner indexed pages in separate slots]
    Pages -->|Complete list| Hub
    Browser -->|Archived, cursor| Batch[Hub archive batch]
    Batch --> OwnerPage[One page per owner]
    OwnerPage -->|Older owner| Legacy[Full list, sorted and trimmed, or left out if too large]
    OwnerPage --> Batch
    Legacy --> Batch
    Batch -->|Merged rows, next cursor| Browser
```

## Permission requests

Every observed permission request creates one durable Inbox message on its owning
machine, including requests from subagent sessions and sessions with auto-approval
disabled. Open the message to review its command or patterns and choose **Allow
once**, **Allow always**, or **Reject**. Allow always uses the same confirmation
step as the session's permission prompt. Permission titles include the requesting
session's title. The originating-session link in the header opens that session,
including when it is a subagent. If the session title is unavailable, its ID is shown.

Successful replies archive the message automatically, whether answered in the
Inbox, a session, another browser, the OpenCode TUI, or by auto-approval. A failed
reply keeps the message available for retry. A background check every 30 seconds
archives requests that disappeared after an aborted turn or a missed event;
failed checks against an unavailable owner leave the message intact.

### Permission identity routing

```mermaid
flowchart LR
    Prompt[Permission callback] --> Inbox[Inbox module]
    Inbox --> Registry[Permission platform resolver]
    Registry --> Adapter[Canonical owner adapter]
    Adapter --> Catalogue[Session catalogue]
    Adapter --> Key[Stable permission key]
    Key --> State[Inbox rows in state.db]
```

An explicit connection ID selects only that registered account. Callbacks that
carry a native platform kind use the canonical session's owning adapter, never
the first account of that kind. The adapter validates the owner, current physical
source and session binding before issuing a key. The key keeps the native platform
namespace and existing legacy correlations, so named and kind-based callbacks
deduplicate and resolve the same request. Missing adapters and stale or purged
identities cannot mint replacement keys. Unavailable owners do not resolve requests.
New messages store the exact connection key separately from the native-kind
audit platform. Inbox responses use the connection for session links and reply
controls; policy Requests and lifecycle joins keep their existing audit identity.
Identity warnings record the operation, platform scope, session ID, permission ID
and failure reason without logging permission contents.

Permission toast and system-notification links open the permission-filtered
Inbox. Question notifications still open the session.

Page-driven system notifications for session completion, input requests, and
Factory actions only appear when ocman is hidden or its window is unfocused.
While you are using ocman, in-app alerts remain available. Background Web Push
alerts are silent and non-sticky while an ocman window is visible and focused,
because browsers require each push to display a notification.

## Other messages

Factory actions needing your attention create a Factory Inbox message with a
link to the epic. This includes plan review, recovery, permission and project
scope decisions, planning, materialization, workflow approvals, and blocked work.
New actions also show an in-app toast and, when enabled and permitted, a system
notification. Refreshes and restarts do not duplicate messages. Resolved actions
are archived automatically; a new plan revision or failed attempt gets a new
message. Existing actions do not notify again when you open the app.
Pausing an epic preserves its pending messages. Remote Factory action messages
direct you to the owning machine; their links never open the hub's local graph.

Factory delivery notifications use the Factory category. Routine runs create a
Routine message when they succeed, fail, or are interrupted.

Agents can use the `inbox` MCP tool to send messages with an optional `category`
of `general`, `factory`, or `routine`. The default, `general`, appears as Primary
in the dashboard. The `permission`
category is reserved for actual permission requests and cannot be supplied by
an agent. Include `session_id` and the owner-local `platform` together when
sending from a session so the header can link back to it. Factory deliveries and
routine completions record their session automatically. Use the tool's `help`
action for its current schema.
