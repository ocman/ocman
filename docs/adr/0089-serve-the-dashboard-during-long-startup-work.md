# Serve the dashboard during long startup work

After some updates, ocman first has to convert stored session data. That can take a while, and without an answer from ocman the user cannot tell whether it still works.

## Decision

Ocman starts its web server first and does the long work behind it.

- **What is safe is available at once:** login, progress of the work, and the existing lists of sessions and projects.
- **Everything that uses or changes sessions waits.** Requests for it get a clear "preparing" answer with advice to retry. This also applies to agents, plugins, connected machines and background work.
- **The waiting has one gate.** Work with sessions starts only after the conversion succeeds.
- **The work can be repeated,** so an interrupted start continues safely.
- **Progress shows no private details,** such as paths, session names or raw errors.
- **The log stays short.** While startup runs, it shows the current step every five seconds. When startup ends, one line gives the total time and the slowest steps. Every separate step is logged only at debug level, because work in batches repeats the same steps many times. A step that runs once per platform names the platform, both in its text and in the `platform` log field.
- **A normal start has no gate.** It exists only while data still has to be converted.

## Consequences

New background work that uses sessions has to start behind the gate. The user can see sessions before they can use them. Details are in [Conversation history](../other/architecture-history.md).
