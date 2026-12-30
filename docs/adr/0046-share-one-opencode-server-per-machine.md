# Share one OpenCode server per machine

OpenCode 2 expects one server per machine and has its own background service. Ocman once started a second server on the same database. After an OpenCode upgrade both tried to migrate it, locked each other out, and no session could be created.

## Decision

All projects on a machine use one OpenCode server for each database.

- **OpenCode's own service comes first.** When ocman uses the default database, it connects to the registered service. It never stops or restarts that service, and waits for it when it is busy.
- **Otherwise ocman runs one server of its own,** for example for a different database or a named account.
- **A slow server is not a dead one.** Ocman keeps a server that is alive but not answering, because it may be migrating. It does not stop a healthy server because a service appeared later. It warns, and the user can switch.
- **Only OpenCode 2 is supported.** With version 1, ocman turns the platform off and explains why.
- **Version 2 is translated in one place.** The rest of ocman still uses the older message format, and a single converter serves requests, events and database reads.

## Considered and left out

- **One server per project.** This was the model for version 1. It does not fit a version that needs one server per machine.
- **Supporting both versions.** Ocman did for a month. Every version 1 path was a second one to maintain, and was removed.

## Consequences

A problem with that server affects every OpenCode session on the machine. When ocman uses OpenCode's service, it cannot restart it for the user. Named accounts keep separate servers and databases ([ADR 0023](0023-give-each-platform-account-a-named-connection.md)). Setup is in [OpenCode](../platforms/opencode.md).
