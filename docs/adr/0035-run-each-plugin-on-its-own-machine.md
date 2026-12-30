# Run each plugin on its own machine

One dashboard can manage several machines, and each may need different plugins, credentials and projects. A plugin acts on local files and sessions, so it matters where it runs.

## Decision

An installation belongs to one machine, its owner. The owner keeps the executable, grants, settings, secrets, process and data. The hub shows and manages them, but does not take them over.

- **Install a plugin on each machine that needs it.** The hub never copies executables, because platforms differ and an owner should get its own code. It passes a new secret on to the owner without storing it.
- **The owner decides.** It applies its own grants and confirmations to every request. The hub sends a fixed set of operations, not raw plugin messages.
- **A disconnected owner is an error.** Work never moves to the hub or another machine.
- **Chat plugins create sessions only on their owner.** Two machines using the same Slack app would each receive some of its messages, so each needs its own app.
- **A plugin's own React interface works only on the hub.** Plugins on other machines are shown through pages and panes that ocman renders.

## Considered and left out

- **Guessing the machine from the project.** A conversation could run on a machine the user did not approve.
- **Loading interface code from other machines.** It would run in the hub's dashboard with the user's session. A sandboxed form is future work.

## Consequences

The same plugin on two machines is configured, approved and updated twice. Nothing from a plugin is available while its machine is offline.
