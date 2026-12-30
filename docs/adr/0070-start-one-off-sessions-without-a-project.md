# Start one-off sessions without a project

A session runs in the directory of a project. A quick question does not always belong to one, and registering a project only for that is extra work.

## Decision

A user can start a one-off session from the project picker or with a shortcut. Ocman creates a private temporary folder for it.

- **Every one-off session gets a new folder.** They do not share a workspace.
- **It is an ordinary session otherwise,** with the same choice of model, permissions and message queue.
- **Opening the composer does not start an agent.**
- **It runs on this machine by default,** or on a remote when the user is working there. A disconnected remote gives an error; ocman does not create a local folder instead.
- **The name is always "one-off",** without the random folder name.

## Consequences

The operating system may delete temporary folders, so files worth keeping must be moved or published as an artifact. The folder is not a sandbox: the agent has the same access as in any other session. Usage is described in [One-off sessions](../features/one-off-sessions.md).
