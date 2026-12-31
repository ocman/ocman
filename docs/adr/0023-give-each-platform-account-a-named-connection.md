# Give each platform account a named connection

A user can have two accounts for the same platform, such as a personal and a work Claude subscription, and wants both in one project. When a platform's kind doubles as its identity, the two share execution state and credentials.

## Decision

A named connection is a saved configuration for one platform kind. Its ID, `cnx_<uuid>`, never changes, and its name is only a label.

- **Three identities stay separate:** the platform kind, the connection that routes work, and the physical source of the history. Existing session IDs and source keys are never rewritten, so adding connections does not import history again.
- **A session keeps its connection.** It is recorded before any native work starts. Changing a default affects neither existing sessions nor retries, and a fork uses its parent's account.
- **Selection fails closed.** A disabled, removed, missing or disconnected connection is an error. Ocman never borrows another account or machine.
- **Accounts are isolated by configuration.** Claude connections pin their own configuration directory and drop inherited Anthropic variables. OpenCode connections have their own database and directories.
- **Connections hold no credentials.** The platform's own tool keeps them.
- **Saved connections decide what runs.** The older `-platforms` flag only seeds the first collection and is ignored afterwards.
- **Add connection uses the shared platform picker.** Platform logos accompany the names in the menu and in the selected value so the tools are easy to scan.
- **First-time setup favors no platform.** The platform choices appear in a random order, set once each time the screen opens. On desktop up to five share a row; more split into even rows, so added platforms do not shrink the choices or leave one alone.
- **First-time setup fills the window.** It cannot be dismissed before setup is done, so a frame around it that shows the page behind adds nothing.

## Considered and left out

- **Using the first account of the right kind.** Work could run on, and be billed to, an account the user did not choose.
- **Storing readiness as permission to run.** Readiness is checked when work starts.
- **A startup path selected by `-platforms`.** Two sources deciding what runs could disagree.

## Consequences

Removing a connection keeps its history readable, but that history can no longer start work. Activating a saved connection reloads the backend after active turns and prompts settle. Durable follow-up queues survive the reload and need not be empty before a connection can start. The process also keeps delivery receipts that still need to reach the database, so a held row cannot send a prompt twice after activation. Details are in [Named platform connections](../other/architecture-platform-connections.md) and [the spec](../../spec/named-platform-connections/README.md).
