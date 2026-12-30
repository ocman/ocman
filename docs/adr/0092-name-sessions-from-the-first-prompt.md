# Name sessions from the first prompt

A list of sessions is hard to scan when each one is named after the raw text of its first prompt. Not every platform creates a better title itself.

## Decision

For a platform without its own naming, ocman generates a title after the first prompt. Claude Code uses this now.

- **A separate helper creates the title.** Ocman never sends a command into the user's session for it.
- **The work happens in the background.** At most two titles are generated at a time, outside the limit for running turns, and each stops after 30 seconds.
- **A title chosen by the user stays.** Ocman checks this again when it saves the generated title.
- **Failure is harmless.** The session keeps its prompt as title.
- **The owning machine names the session.** A hub leaves it to the remote.

## Consequences

Each new Claude Code session costs one extra small request. When many sessions start at once, some keep their prompt as title.
