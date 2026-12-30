# Run host work on the owning machine

Git, worktrees, terminals and directory browsing act on a path, and a path means something only on the machine that owns it. Handlers used to call local helpers directly, which silently assumed the hub. Two machines can also have the same path.

## Decision

All directory work goes through `hostsvc.Host`, the counterpart of `Platform` for machines. The local implementation wraps the local helpers. The remote one forwards the call to the owner, which runs its own local implementation.

- **Requests name the owner when it is known.** They carry a remote ID next to the directory.
- **An explicit owner fails closed.** An unknown or disconnected machine is an error, never a fallback to the hub, because that would run the action on the wrong machine.
- **Only inferred ownership may resolve to the hub.** Inference picks a remote only when exactly one lists the directory and the path does not exist on the hub.
- **An error from the owner is not a lost connection.** Only a transport failure takes a machine offline.
- **Terminals follow the same rule.** The hub tunnels the browser's connection, while the shell and its files stay on the owner.
- **A lint rule guards the boundary,** so new handlers cannot call host helpers directly.

## Considered and left out

- **Adding these methods to `Platform`.** Not every platform is a host and a host is not a platform.
- **A host service only on remote adapters.** Local handlers would keep calling helpers directly, which caused the problem.
- **One proxy per feature.** Every feature would have to solve remote support again.
- **Bare directories with inference everywhere.** It breaks when the same path exists on two machines.

## Consequences

A new host feature is one method on `Host` and works remotely from the start. The hub cannot do host work for a machine that is offline.
