# Fork and compact sessions

A long session fills the model's context. A user may also want to try another approach without losing the current one.

## Decision

Compacting replaces the model's memory of a session with a summary. Forking copies the history into a new session in the same directory. Both use what the platform itself offers.

- **A platform that lacks one does not show it.** Ocman does not imitate it.
- **A fork is a normal session** with a link to its parent, and it stays on the same platform account. It does not start a turn.
- **A fork can start from an earlier message** if the platform supports it. Claude Code can only copy the whole session, because its command line has no reliable way to stop at a message.
- **Ocman reserves the new session before the platform copies anything.** If the result is unknown, ocman says that the fork may exist instead of making a second one.
- **An agent may compact only sessions it created itself.** Compacting changes what another agent remembers. An agent cannot compact its own session, because the request is part of its running turn.
- **A busy session is not compacted.**

## Consequences

What a summary keeps depends on the platform and model. A forked Claude Code session copies the history only at its first message, so it also contains what the original did until then. The rules for agents are in [MCP](../features/mcp.md).
