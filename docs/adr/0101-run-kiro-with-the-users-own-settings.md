# Run Kiro with the user's own settings

People who use the Kiro CLI want to find those conversations in ocman and start new ones there. Kiro supports the Agent Client Protocol (ACP), which can list, replay and run sessions.

## Decision

Kiro works the way [Grok](0099-run-grok-with-the-users-own-settings.md) does, with the same shared code. A machine has at most one Kiro connection.

- **The user's own configuration is used, whatever it is.** Ocman runs `kiro-cli` with the same home, settings and sign-in as the CLI. That is also needed to find the sessions started there. Kiro and the user's own permission rules decide when to ask, so files can change without a prompt in ocman. If the CLI uses another home than when the connection was added, even behind the same path, the connection does not start, because the other home can have a different sign-in and different rules.
- **Ocman adds its own `ocman-*` skills to the Kiro home.** It never replaces a skill the user put there, and it does not create the home.
- **Turns and history both go through ACP,** with Kiro's V3 engine. Kiro says not to depend on its files. The older V2 engine keeps its own sessions and cannot list them.
- **A session started in the Kiro CLI can be continued in ocman.** The first message claims it; reading claims nothing. Only the user can do that: messages from other agents and routine runs are refused until then. Until then ocman does not remove its worktree on request, and a watched pull request does not send to it.
- **Before removing a worktree, ocman also asks Kiro for its session list,** so that a session just started in the CLI counts. If the list fails, or a signed-in Kiro offers none, the worktree stays. A signed-out Kiro offers no list, and that alone would block the removal of every worktree, so ocman then relies on the sessions it already knows.
- **A session open in another Kiro program is shown, but a turn fails with the reason.** Kiro lets a second program read a session and refuses only its prompt. The user closes it there and sends again. The session counts as claimed after the first try.
- **Ocman loads only sessions that Kiro lists.** Kiro answers a request for an unknown session by creating an empty one, so without this check a deleted session would come back empty.
- **Ocman closes a session after each turn and each read,** so the CLI can use it again.
- **The answers of one turn are one message.** Kiro stores them as several. Ocman joins them, both live and in the imported history, so that both show the same.
- **Sessions in Kiro's cloud are left out,** because they do not run on this machine.
- **Sessions without a message are shown too.** Kiro lists a session as soon as it is created. Ocman does not hide the empty ones, because the user can archive them.
- **A failed turn shows only the type of the error,** because Kiro's text can contain the prompt. Being signed out and a session open elsewhere have their own message.

## Consequences

Kiro has no switch for a single run that stops its automatic updates or its conversion of agent files from V2, so both can happen when ocman starts it. Kiro accepts an unknown model name without an error. A session deleted between the check and the load can still come back empty. While ocman reads a session, another Kiro program cannot send to it for a moment. Skills that ocman adds are also visible to Kiro sessions outside ocman, as described in [Set up ocman's tools in each agent](0097-set-up-ocman-tools-in-each-agent.md).

Ocman does not offer Kiro's reasoning effort, modes, usage or forks. [Side questions](0043-answer-side-questions-without-tools.md) are not available, because no way is known to turn off every tool. Setup is in [Kiro](../platforms/kiro.md), and the shared transport in [Run Codex through ACP](0048-run-codex-through-acp.md).
