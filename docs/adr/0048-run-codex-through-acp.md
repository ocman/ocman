# Run Codex through ACP

Codex has its own server protocol for clients, and the first version of ocman's Codex support used it to run sessions. That made ocman depend on details that belong to one product.

## Decision

Ocman runs Codex through the Agent Client Protocol (ACP), using the `codex-acp` adapter. ACP is a standard shared by several agents and gives ocman a more stable contract.

- **ACP is the only way to run a turn.** If it fails, ocman reports the error and does not try the native protocol.
- **Reading still uses Codex's own server.** A separate, read-only connection supplies history, models, skills and the account's plan. It cannot start or change a turn.
- **Usage comes through ACP while the adapter runs.** The adapter reports more than the reader, such as a monthly spend limit. Ocman uses the reader when no adapter runs, or when the adapter cannot answer, so usage stays visible without a session.
- **Rules match the command, not its shell.** The adapter names a command as Codex runs it, inside `zsh -lc`. Ocman removes that wrapper before it applies permission rules, so a rule for `git push` still applies.
- **The transport is shared.** Antigravity, Grok, Junie, Kiro and GitHub Copilot run through the same ACP code.
- **One supervisor per machine** runs the adapter, so a turn and a waiting prompt survive a restart of ocman.
- **Ocman keeps the adapter current.** When ocman starts, a machine with an enabled Codex connection upgrades an older adapter to the version ocman expects, so an ocman update also updates the adapter. The first install still needs a click on **Install**.
- **It changes only what it can safely replace.** Ocman upgrades an adapter only when pnpm installed it globally, and never replaces a newer one. If an upgrade fails, the old adapter stays in use and the setup check says what to do.
- **An adapter upgrade never refuses work.** The old adapter keeps running after its files are replaced, so ocman switches only when no Codex session is working and no new session waits for its first message. It stops the old adapter only after the new one has started, and keeps the old one if that fails. A Codex CLI update is different: it can remove files a running turn needs, so ocman asks the user to finish first.
- **Both sides use the same Codex.** The adapter gets the same executable and home directory as the reader.
- **Codex reviews its own approval requests by default.** The adapter sets each turn's approval policy and sandbox from its mode, which overrides the user's `config.toml`. Ocman starts it in `agent` mode so routine checks can run with fewer manual approvals. Ocman handles requests that the adapter forwards. The adapter does not forward unresolved automatic reviews as approval requests. Set `INITIAL_AGENT_MODE=workspace-write` to route approvals to Ocman.
- **An MCP approval names its tool.** The adapter's request holds only the call's ID, or only the server when several calls wait there. Ocman takes the tool from the calls the adapter announced and asks for `mcp__<server>__<tool>`, the name Claude Code uses, so a rule for one tool works on both. When the waiting calls are for different tools, the request stays unnamed and no rule for a tool applies: a wrong guess could approve a tool the rules deny. Subagents' requests stay unnamed too, because ocman does not follow their calls.
- **An approval is shown on the call it names.** The request holds the tool call's ID, so the conversation puts the approval lock on that call, for stored conversations too. Comparing commands is not reliable, because the request holds the command both with and without its shell. The conversation compares the request with the calls' input and start time only when there is no ID or no loaded call has it. If that finds nothing, the lock stands on its own line.
- **A turn Codex starts itself is a turn like any other.** An active goal makes Codex continue without a prompt. The adapter marks such a turn only with the thread's status, so ocman opens a turn when the thread becomes active and settles it when it stops being active. The session is busy meanwhile, and output, stopping and permission requests work as usual. Updates that arrive while the previous turn is still settling wait for it.
- **Stopping a subagent stops that subagent.** Ocman sends the adapter's own ID for it. Stopping a main session whose turn has ended still stops the subagents it left running.
- **What ACP does not offer is hidden,** such as forking from a chosen message and plain shell commands.
- **Another program's thread is left alone.** Codex allows one writer per thread. Ocman reports the conflict and does not stop the other program.

## Considered and left out

- **Using `workspace-write` by default.** Routing approvals through Ocman gave users control over those requests, but scheduled runs began interrupting users for routine tool calls. Restoring native review reduces those prompts while keeping `workspace-write` available as an explicit override.
- **Running turns through Codex's own protocol.** This was the first version. It was removed so that only one path has to be maintained.
- **Keeping it as a fallback.** Two programs could then try to write the same thread.

## Consequences

Codex needs the adapter and Node.js installed, and a Codex CLI that is new enough for that adapter. Setup checks this and refuses to install the adapter unless it can read a version that is new enough. Some features of the native protocol are lost until ACP supports them, and ocman now depends on the adapter's quality as well. After a reconnect, the adapter itself denies permission requests until the session gets a prompt, so a goal that continues before then cannot ask. Setup is in [Codex](../platforms/codex.md).
