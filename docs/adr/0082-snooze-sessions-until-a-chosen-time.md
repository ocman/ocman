# Snooze sessions until a chosen time

Some sessions can wait until later. Archiving does not fit them, because new activity brings an archived session back and nothing brings it back at a chosen time.

## Decision

A user can snooze a session. It disappears from the sidebar until the chosen time and then returns by itself.

- **Only the time ends a snooze.** Activity does not wake a session early, also when it waits for an answer.
- **Opening a snoozed session keeps it snoozed.** The user ends a snooze with **Unsnooze**.
- **Pinned sessions can be snoozed too.** They return with their pin.
- **It survives a restart.** Ocman checks every minute and at startup.
- **Snoozing and archiving replace each other.** Archiving again ends the snooze, and a snooze cancels an archive that is still waiting for the turn to end.
- **Agents can snooze through MCP,** including their own session.
- **A snoozed session is not put away for good,** so its worktree is not removed.

## Consequences

A snoozed session can wait for an answer without appearing in the sidebar. A filter shows snoozed sessions. Usage is described in [Features](../features/_index.md).
