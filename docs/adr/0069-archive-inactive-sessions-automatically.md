# Archive inactive sessions automatically

Sessions pile up. A platform's existing history can also bring in a large number at once when ocman first imports it.

## Decision

Ocman archives inactive sessions by itself. This is on by default, and the user can change the delay or turn it off.

- **Every day, ocman archives what had no activity for seven days.** This covers sessions and this machine's projects.
- **The first import is cleaned up once.** For each platform on each machine, ocman keeps the sessions of the last 24 hours and the 20 most recent ones, and archives the older rest. This does not run again. The daily archiving starts 24 hours later, so that it does not hide the sessions that were just kept.
- **Sessions that need attention stay.** The first cleanup skips pinned and running sessions and those that wait for an answer.
- **The user's choice wins.** A session or project that the user brought back is left alone for the same period.
- **Archiving only hides.** The platform's own history does not change.
- **Activity brings a session back.** By default this happens when its turn halts; a setting makes any activity count. Sending a message restores it immediately.
- **Maintenance waits for a complete import,** so missing data is not mistaken for inactivity.

## Consequences

One setting controls both forms, so turning off the daily archiving also turns off the first cleanup. Archiving has a further effect: the worktree of an archived session can be removed later ([ADR 0017](0017-clean-up-worktrees-from-stored-sessions.md)). Usage is described in [Features](../features/_index.md).
