# Serve the dashboard during long startup work

After some updates, ocman first has to convert stored session data. That can take a while, and without an answer from ocman the user cannot tell whether it still works.

## Decision

Ocman starts its web server first and does the long work behind it.

- **What is safe is available at once:** login, progress of the work, and the existing lists of sessions and projects.
- **Everything that uses or changes sessions waits.** Requests for it get a clear "preparing" answer with advice to retry. This also applies to agents, plugins, connected machines and background work.
- **The waiting has one gate.** Work with sessions starts only after the conversion succeeds.
- **The work can be repeated,** so an interrupted start continues safely.
- **Progress shows no private details,** such as paths, session names or raw errors.
- **A normal start has no gate.** It exists only while data still has to be converted.

## Consequences

New background work that uses sessions has to start behind the gate. The user can see sessions before they can use them. Details are in [Conversation history](../other/architecture-history.md).
