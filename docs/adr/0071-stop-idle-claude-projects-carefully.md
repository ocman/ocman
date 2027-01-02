# Stop idle Claude projects carefully

Ocman keeps a supervisor running for each project that uses Claude Code. These use memory and other resources, also for projects the user has put away.

## Decision

The user can let ocman stop a project's supervisor after a chosen idle time. This is off by default.

- **Archiving shows that a project is put away.** Its normal sessions must all be archived. Nothing may be running, queued, waiting for an answer or paused by a usage limit.
- **Doubt keeps it running.** New activity or an unclear reading starts the waiting time again.
- **Ocman checks again just before it stops anything,** with fresh data instead of the data from the first check.
- **Nothing is lost.** Sessions, transcripts, branches and worktrees stay.
- **It starts again when needed,** when a message is sent or a routine runs.
- **Checking costs little.** A check reads only the few stored fields that decide whether a project is idle, not everything the session list shows. When there are no sessions to look at, the time between checks grows from one to ten minutes.

OpenCode is excluded because all projects share one server ([ADR 0046](0046-share-one-opencode-server-per-machine.md)). Ocman also leaves alone what it did not start.

## Consequences

One session that is not archived keeps the whole project running. The waiting time starts again when ocman restarts. Each machine has its own setting. Usage is described in [Idle projects](../features/idle-projects.md).
