# Import Grok sessions over ACP

People who use the Grok CLI want to find those conversations in ocman. Grok supports the Agent Client Protocol (ACP), which can list and replay saved sessions.

## Decision

A machine has at most one Grok connection. It imports sessions as read-only history.

- **The user's own configuration is used, whatever it is.** Ocman runs `grok` with the same home, settings and sign-in as the CLI and overrides none of them.
- **History is read through ACP,** with the reader that Antigravity also uses. Reading does not send a prompt or use the subscription's quota.
- **A session open in another Grok is read later.** Grok lets one process hold a session, so ocman defers that one and keeps reading the others.
- **Sessions cannot be started or continued yet.** Capabilities stay off, so the composer does not offer Grok.

## Considered and left out

- **Reading Grok's SQLite files.** Their layout is undocumented and differs from Grok's own documentation, so an update could break the import.
- **A separate Grok home for ocman.** It would ignore the settings of someone who already uses Grok.

## Consequences

Loading a session makes Grok start the user's MCP servers for a moment. A session that stays open in the CLI is out of date in ocman until it is closed. Setup is in [Grok](../platforms/grok.md), and the shared transport in [Run Codex through ACP](0048-run-codex-through-acp.md).
