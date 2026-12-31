# Run Grok with the user's own settings

People who use the Grok CLI want to find those conversations in ocman and start new ones there. Grok supports the Agent Client Protocol (ACP), which can list, replay and run sessions.

## Decision

A machine has at most one Grok connection.

- **The user's own configuration is used, whatever it is.** Ocman runs `grok` with the same home, settings and sign-in as the CLI. That includes automatic approval: if the user's settings allow a tool, ocman does not ask. The one exception is automatic updates: ocman passes `--no-auto-update` when it runs sessions, reads history or lists models, so Grok does not update itself there.
- **Ocman adds its own `ocman-*` skills to the Grok home.** It never replaces a skill the user put there, and it does not create the home. Grok still works in ocman if the skills cannot be added.
- **Turns and history both go through ACP.** One supervisor per machine runs the turns, with the code that Antigravity uses. Reading history does not send a prompt or use the subscription's quota.
- **A session started in the Grok CLI can be continued in ocman.** The first message claims it, as with Claude Code; there is no separate step. Reading a session or changing its permissions claims nothing. Until then ocman does not remove its worktree on request, and a watched pull request does not send to it. Before removing a worktree, ocman also asks Grok for its session list, because a session that is open in the CLI cannot be imported. If Grok is installed but cannot answer, a requested removal is refused.
- **Only the user can claim a session.** Messages from other agents and routine runs are refused until the user has continued it, because its real status is unknown. A message the user queues is their own, so it can claim.
- **Ocman claims a session only after Grok has opened it.** If the session is open in another Grok, no longer exists or cannot be loaded, or if ocman is replacing its supervisor, the message is refused with the reason and the session stays unclaimed. A session always runs in its own directory; if that is gone, the message is refused.
- **Ocman holds a session only while it uses it.** Grok lets one process open a session. Ocman closes a session after creating it, after each turn and after each read, so the CLI and the history import can open it. The user can go back to the CLI after a turn, and ocman imports what they do there. A session open in another Grok is read later, and a prompt to it is refused with the reason.
- **Live messages have the IDs that history stores.** Ocman loads a session before a turn to learn where the new messages start. If a finished turn cannot be read back, ocman keeps showing it and later removes only the messages that were not stored.
- **A failed turn shows a known reason only,** such as the weekly limit. Other errors show a general message with the error code, because Grok's error text can contain the prompt.
- **A record that cannot be read is an error,** never an empty list. Otherwise ocman could remove a worktree that a session still uses.

## Considered and left out

- **Reading Grok's SQLite files.** Their layout is undocumented and differs from Grok's own documentation, so an update could break the import.
- **A separate Grok home for ocman.** It would ignore the settings of someone who already uses Grok.
- **Read-only CLI sessions.** The first version could continue only sessions started in ocman. The maintainer decided that sessions from the CLI can be continued too.

## Consequences

Skills that ocman adds to the Grok home are also visible to Grok sessions outside ocman, as described in [Set up ocman's tools in each agent](0097-set-up-ocman-tools-in-each-agent.md). Opening a session makes Grok start the user's MCP servers for a moment. A session that stays open in the CLI is out of date in ocman until it is closed. Once claimed, a session counts as one of ocman's own, so its worktree is checked before cleanup. Commands that a turn leaves running in the background end when ocman closes the session. Setup is in [Grok](../platforms/grok.md), and the shared transport in [Run Codex through ACP](0048-run-codex-through-acp.md).
