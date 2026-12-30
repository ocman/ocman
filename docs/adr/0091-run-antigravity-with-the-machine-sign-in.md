# Run Antigravity with the machine user's sign-in

The Antigravity CLI (`agy`) always uses the current sign-in of the machine user. Ocman cannot tie it to a named account or give it a separate configuration, as it can for other platforms.

## Decision

A machine has at most one Antigravity connection, and it uses the existing sign-in. The user adds it in Settings like any other platform.

- **Turns run through ACP.** One supervisor per machine drives `agy acp`, with the same transport as Codex.
- **Reading does not start the CLI.** Ocman indexes the history that `agy` stores, and never writes to it.
- **Only sessions started in ocman can be continued.** They live in a private store, so ocman can resume them safely. Conversations from the standalone CLI are read-only and refresh when the CLI adds turns.
- **The connection check covers `agy` and `tmux`,** not the login.
- **A store that cannot be read is an error,** never an empty list. Otherwise ocman could remove a worktree that a conversation still uses.

## Consequences

Two Antigravity accounts on one machine are not possible. A conversation started in the CLI has to be continued there. Setup is in [Antigravity](../platforms/antigravity.md), and the shared transport in [Run Codex through ACP](0048-run-codex-through-acp.md).
