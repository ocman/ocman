# Collect messages that need attention in an Inbox

Results of routines, messages from agents and permission requests appear in many sessions and on several machines. The user should not have to open each of them to see what needs attention.

## Decision

The Inbox shows them in one list for all connected machines.

- **A message stays on the machine that made it.** The hub combines the lists and does not keep a copy.
- **Every permission request becomes one message,** and the user can answer it there. It is archived when the request is answered anywhere, by the user or automatically.
- **A failed answer keeps the message.** So does a machine that cannot be reached, because it is then unknown whether the request still exists.
- **Agents can send messages but not pin them.** Pinning is the user's own order. Agents also cannot use the category for permission requests.
- **Messages look like conversations.** The reader uses the same markdown styles, so tables, code and quotes look the same in both. Table headers keep their words whole in narrow columns, and the copy button on code stays visible on touch screens, which cannot hover.
- **Archiving happens once,** so a later message never appears in the middle of the archive.
- **No machine is skipped silently.** If one fails while older messages load, that batch fails and can be retried. A machine that is too old is named.

## Consequences

The Inbox needs the connected machines to answer, so an offline machine's messages are missing until it returns. Usage is described in [Inbox](../features/inbox.md).
