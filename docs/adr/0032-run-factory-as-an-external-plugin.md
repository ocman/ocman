# Run Factory as an external plugin

Factory plans, tracks and delivers larger pieces of work through agent sessions. It was built into ocman as an opt-in feature, with its own page, tools, tables and session handling.

## Decision

Factory is not core to the platform, so ocman no longer contains it. It is a plugin in its own repository, with its own page, tools and database. Ocman keeps what any plugin needs: managing sessions, worktrees, permissions and grants.

- **Ocman's contracts stay generic.** What Factory needed was added to `session.v1` for every plugin, with no knowledge of Factory. See [ADR 0013](0013-let-plugins-manage-their-own-project-sessions.md).
- **Old records stay where they are.** The built-in Factory's data remains in the state database. The plugin does not import it and cannot resume unfinished work, so users finish or stop active work before upgrading.
- **Factory's own design lives with the plugin.** Records 0001 to 0008 describe the former built-in version.

## Considered and left out

- **Keeping it built in as an opt-in feature.** Ocman would keep carrying a large feature that is not part of its core.

## Consequences

Factory users install, approve and update a plugin. Factory can change without an ocman release, but only within what the plugin contracts allow. A missing ability has to be added to ocman in a form that other plugins can use too. Setup is in [Factory](../features/factory.md).
