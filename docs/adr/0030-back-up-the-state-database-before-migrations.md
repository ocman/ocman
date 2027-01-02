# Back up the state database before migrations

The state database is migrated automatically when a new version starts. It holds data that exists nowhere else, so a failed or wrong migration must be recoverable.

## Decision

Before changing an existing database, ocman saves a consistent copy beside it.

- **No backup, no migration.** Startup stops if the copy cannot be written and synced to disk.
- **One backup covers one upgrade.** All pending migrations run after it, core before modules. If a module migration fails, the core migrations stay applied.
- **The copy is a filesystem clone where possible.** On APFS, and on Linux filesystems with reflinks such as btrfs and XFS, the copy shares its disk blocks with the database, so it is near-instant at any size. Ocman first moves all committed data into the main file, then locks out writers in every process while it clones.
- **Otherwise the copy is written in full.** When the filesystem cannot clone, another process blocks the preparation, or the clone does not match the database, SQLite writes the copy with `VACUUM INTO`. Doubt about a clone never leaves the user without a backup.
- **The copy is as private as the original.** Only the owner can read it.
- **The three newest backups are kept.** Older ones are deleted shortly after startup and then daily, but only after all migrations succeeded and the newest backup passes an integrity check. If it does not, nothing is deleted.
- **Ocman never restores a backup by itself.** Restoring discards newer data, which is the user's decision.

The conversation history database is also copied before a migration, unless only indexes change, but keeps its copies differently. Managed copies older than seven days are deleted, except the newest, which must pass an integrity check first. Copies from before this rule are never deleted by ocman.

## Considered and left out

- **Keeping every backup.** This was the first behavior. Each migration writes a full copy, so long-lived installations collected gigabytes.

- **Always writing a full copy.** This was the earlier behavior. An 18 GB conversation history took over two minutes, and the UI was unavailable until it finished.
- **Cloning the database file without preparation.** Recent transactions can exist only in SQLite's write-ahead log, so the clone would miss them.

## Consequences

Without clone support, upgrading needs free disk space for a full copy. A clone takes little space at first and grows as the database changes, up to a full copy.

A clone is opened and compared with the database before it is used, but not read in full, because that would take minutes again. Damage already in the database is copied along. The integrity check still runs before older backups are deleted.

On Linux, each backup keeps one file descriptor open until ocman exits, because closing it would release SQLite's locks on the database.

Backups cover ocman's databases, not artifact files or a platform's own data. File names and exceptions are in [Configuration](../configuration/_index.md).
