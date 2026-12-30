# Back up the state database before migrations

The state database is migrated automatically when a new version starts. It holds data that exists nowhere else, so a failed or wrong migration must be recoverable.

## Decision

Before changing an existing database, ocman saves a consistent copy beside it.

- **No backup, no migration.** Startup stops if the copy cannot be written and synced to disk.
- **One backup covers one upgrade.** All pending migrations run after it, core before modules. If a module migration fails, the core migrations stay applied.
- **The copy is as private as the original.** Only the owner can read it.
- **The three newest backups are kept.** Older ones are deleted shortly after startup and then daily, but only after all migrations succeeded and the newest backup passes an integrity check. If it does not, nothing is deleted.
- **Ocman never restores a backup by itself.** Restoring discards newer data, which is the user's decision.

The conversation history database is also copied before a migration, unless only indexes change, but keeps its copies differently. Managed copies older than seven days are deleted, except the newest, which must pass an integrity check first. Copies from before this rule are never deleted by ocman.

## Considered and left out

- **Keeping every backup.** This was the first behavior. Each migration writes a full copy, so long-lived installations collected gigabytes.

## Consequences

Upgrading needs free disk space for a full copy. Backups cover ocman's databases, not artifact files or a platform's own data. File names and exceptions are in [Configuration](../configuration/_index.md).
