# Run Codex through ACP

Codex has its own server protocol for clients, and the first version of ocman's Codex support used it to run sessions. That made ocman depend on details that belong to one product.

## Decision

Ocman runs Codex through the Agent Client Protocol (ACP), using the `codex-acp` adapter. ACP is a standard shared by several agents and gives ocman a more stable contract.

- **ACP is the only way to run a turn.** If it fails, ocman reports the error and does not try the native protocol.
- **Reading still uses Codex's own server.** A separate, read-only connection supplies history, models, skills and account details. It cannot start or change a turn.
- **The transport is shared.** Antigravity runs through the same ACP code.
- **One supervisor per machine** runs the adapter, so a turn and a waiting prompt survive a restart of ocman.
- **Both sides use the same Codex.** The adapter gets the same executable and home directory as the reader.
- **What ACP does not offer is hidden,** such as forking from a chosen message and plain shell commands.
- **Another program's thread is left alone.** Codex allows one writer per thread. Ocman reports the conflict and does not stop the other program.

## Considered and left out

- **Running turns through Codex's own protocol.** This was the first version. It was removed so that only one path has to be maintained.
- **Keeping it as a fallback.** Two programs could then try to write the same thread.

## Consequences

Codex needs the adapter and Node.js installed. Some features of the native protocol are lost until ACP supports them, and ocman now depends on the adapter's quality as well. Setup is in [Codex](../platforms/codex.md).
