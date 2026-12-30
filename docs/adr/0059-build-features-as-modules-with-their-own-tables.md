# Build features as modules with their own tables

A feature in ocman can have routes, background work, agent tools, reactions to events and saved data. Without a fixed structure, all of that ends up on the central server object.

## Decision

Each such feature is a module under `internal/`, and `Server.modules()` is the only list of them.

- **A module implements what it needs:** startup, background work, agent tools, event reactions or cleanup. The server calls these in a fixed order.
- **Modules do not import each other or the server.** They receive narrow interfaces and functions instead.
- **Modules exchange typed events on one bus.** It is synchronous and calls subscribers in order. An event type is added only when a module needs it.
- **Background work belongs to a module's lifetime.** The server waits for it at shutdown, so it cannot outlive the database.
- **A module can own its tables.** It declares them with their own numbered migrations. Ocman runs the core migrations first and then those of all modules, each group in its own transaction. If a module migration fails, no module changes, the core migrations stay applied and startup stops.
- **Tables stay separate.** Two modules cannot declare the same table or point a foreign key at each other's tables. Startup fails if they do.
- **Migrations are only added, never changed.**

## Consequences

A new feature needs more wiring than a method on the server. Because the bus is synchronous, a slow reaction must start its own background work. Tables from before this structure stay in the core sequence in `internal/state`. The rules for contributors are in [.agents/backend.md](../../.agents/backend.md).
