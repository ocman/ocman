# Run GitHub Copilot with the user's own settings

People who use GitHub Copilot CLI want to find those conversations in ocman and start new ones there. Copilot supports the Agent Client Protocol (ACP), but calls that support a preview, and it differs from [Grok's](0099-run-grok-with-the-users-own-settings.md).

## Decision

A machine has at most one GitHub Copilot connection.

- **The user's own home, settings and sign-in are used,** as with Grok. Ocman adds its own `ocman-*` skills to the Copilot home and does not create that home. A connection belongs to the physical home it was added for. If its path later leads to another one, ocman refuses to start the connection, because that home has other sessions and another sign-in.
- **Automatic updates are off in ocman's processes.** The version that ocman checked is then the one that runs.
- **Turns go through ACP, history comes from Copilot's session files.** Copilot's replay over ACP leaves out times, images, reasoning, errors and stopped answers. The files have all but the last, reading them needs no sign-in and starts nothing. Copilot documents where they are, and its SDK publishes the event types.
- **A session started in the Copilot CLI can be continued in ocman.** The first message claims it, and the user can go back to the CLI after a turn. Messages from other agents and routine runs cannot claim it, as with Grok.
- **A session open in another Copilot is refused with the reason.** Copilot lets two programs open one session and mixes their turns in one history. Ocman detects the other program through a lock file that Copilot does not document. It looks before it opens the session, once it is open, and again right before the prompt. If that last look refuses the first message, ocman takes its claim back.
- **A new session stays open until its first prompt.** Copilot saves a session only then, and forgets it if it is closed before. After each turn ocman closes the session. A session that gets no prompt is given up after 12 hours, or earlier when ocman runs more than eight Copilot processes: each such session needs one of its own.
- **A turn is one message,** with its reasoning, text and tools in order. Copilot numbers every model answer separately, which would make long turns exceed ocman's limit. A subagent's steps are left out; its result is part of the task.
- **A failed turn shows Copilot's reason.** Copilot reports such a turn as finished, so ocman takes the reason from the session file. If Copilot refuses the prompt itself, only the error code is shown, because that text can contain the prompt.
- **Version 1.0.81 is the oldest one accepted,** also for a connection made from the old `-platforms` flag. Closing a session came in 1.0.78, and 1.0.81 marks the updates of a subagent. The CLI can change after the connection check, so ocman also checks the version that each ACP process reports.
- **Models are read from a session without a prompt,** because ACP lists them nowhere else. Ocman selects each model once to learn its reasoning levels, then closes the session and removes its empty directory.
- **After a half-applied model change the next message must name a model.** Copilot sets the model and the reasoning level in two steps. If it accepts the model and refuses the level, the session no longer has the model it had, and ocman can't tell which level applies. Messages without a model are refused, also in a session with a default model, until Copilot accepts an explicit choice. That choice can leave out the level, which then stays as it is, as in any other message.
- **Side questions run in a separate Copilot process without tools,** in the same home because that has the sign-in. The user's hooks are off for it. Copilot always saves a session, so ocman hides it and then has Copilot delete it. It deletes only the session that Copilot named, or else one that ran in the helper's own directory. If ocman stops halfway, it ends the process and deletes the session when it starts again. Deleting only its files would leave the quoted conversation in Copilot's search index.

## Considered and left out

- **History through ACP, as for Grok.** The replay is incomplete, and it needs a sign-in and a running Copilot for every read.
- **A separate Copilot home for ocman.** It would ignore the settings of someone who already uses Copilot.
- **Read-only CLI sessions.** The maintainer decided that they can be continued, as with Grok.
- **Sending to a session that is open elsewhere.** The two conversations would be mixed.
- **Tokens and cost.** The events that hold them are not in the published types.

## Consequences

Copilot cannot open a session exclusively. If the user opens it in the CLI after ocman's last look, both write to it. If Copilot changes its lock file, ocman no longer notices a session that is open in the CLI. If it changes its events, parts of a conversation can be missing until ocman is updated. The answer of a stopped turn and the output of Copilot's own commands disappear after the turn, because Copilot does not save them. Skills in the Copilot home are also visible to sessions outside ocman, as described in [Set up ocman's tools in each agent](0097-set-up-ocman-tools-in-each-agent.md). Listing models and asking a side question start the user's MCP servers for a moment. While a side question is answered, the user can see its session in the Copilot CLI. Setup is in [GitHub Copilot](../platforms/copilot.md), and the shared transport in [Run Codex through ACP](0048-run-codex-through-acp.md).
