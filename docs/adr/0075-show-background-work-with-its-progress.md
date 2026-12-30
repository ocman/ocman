# Show background work with its progress

Ocman does much work that nobody asked for at that moment: importing history, cleaning up, running routines and checking pull requests. When something fails there, the user would otherwise not see it.

## Decision

Background work reports to one task service on the machine that does it. The Background tasks page shows the results.

- **Progress is saved, the work itself is not.** After a restart, ocman does not repeat a task from its record. Each feature decides itself what still has to be done.
- **A recurring job has one entry** with its latest result and when it runs next. It does not add a row for every run.
- **Failures stay visible,** also when the next run is already planned.
- **Unknown is shown as unknown.** Ocman does not invent a percentage.
- **The page shows one machine at a time.** If that machine is offline, the page shows an error instead of this machine's tasks.

## Consequences

The page is an overview, not a full log: recurring jobs keep only their latest run, and the list is limited to 200 records. The time of the next run is an estimate. The jobs are listed in [Scheduled maintenance](../features/scheduled-maintenance.md).
