# Give sessions ocman-owned IDs

Each platform names its own sessions. Those IDs can collide between machines or accounts, do not exist before the platform has started, and change when a conversation moves to another platform. Links, favorites, queues and routines need an ID that lasts.

## Decision

Ocman gives every session its own ID, `ocm_<uuid>`, and uses it everywhere: in URLs, the API, MCP and stored state. The platform's ID is only a reference kept on that session.

- **The ID exists before the platform is called.** Ocman reserves it first, so an interrupted creation can be found again.
- **A platform session belongs to one ocman session.** The link between them cannot be taken over by another.
- **An uncertain creation is not repeated.** If the answer was lost, the platform may have created the session, and trying again could start a second one. A retry with the same request key returns the same session.
- **IDs belong to the owning machine.** The hub keeps a remote session's ID as metadata, which does not allow it to run that session.
- **An unknown ID is an error.** Ocman never tries it as a platform ID or on another machine. Links from older versions are translated once, when they are opened.
- **Sessions started outside ocman get an ID too,** when their history is read.

## Consequences

Adapters translate IDs in both directions, and nothing outside them should see a platform's ID. A creation whose outcome stays unknown is kept, not cleaned up as failed. Details are in [the session catalogue](../../internal/sessioncatalog/README.md).
