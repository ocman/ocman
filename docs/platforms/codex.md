---
title: Codex
weight: 3
aliases: [/docs/features/codex/]
---

Ocman can show and drive [Codex CLI](https://github.com/openai/codex) sessions
next to OpenCode and Claude Code. Codex threads use the same session list,
transcript view, composer and permission prompts as the other platforms.

## Terms of use

Ocman does not call OpenAI's API on your behalf. It runs **your own `codex`
binary**, signed in with **your own account** (ChatGPT sign-in or an API key,
whatever `codex` uses). Every turn ocman starts counts against that account.
**You are responsible for using it within your plan's terms.** Ocman never
reads, stores or refreshes your Codex credentials.

## Setup

1. Install the Codex CLI and sign in once in a terminal (`codex login`).
   The adapter below needs Codex **0.166.0** or newer. Recorded protocol
   fixtures use 0.164.0.
2. Install Node.js 22 or newer and the ACP adapter on every machine that will
   execute Codex sessions:

   ```sh
   pnpm add -g @agentclientprotocol/codex-acp@2.18.0
   ```

   Ocman upgrades an older adapter by itself. See
   [Adapter upgrades](#adapter-upgrades).

   `codex-acp` must be on Ocman's PATH. Execution uses ACP automatically; there
   is no separate ACP toggle and no silent native execution fallback. Ocman
   sets `CODEX_PATH` to the same Codex executable used for native history and
   passes the same canonical `CODEX_HOME` to both.
   Selecting Codex in Settings checks the CLI, Node.js version and adapter before
   enabling its toggle. Missing dependencies open a setup modal with a copyable
   command, **Install**, **Check again** and **Close**. Install runs the pinned
   adapter command as Ocman's user on the machine running Ocman; it requires
   Node.js 22+, pnpm and Codex CLI 0.166.0+ already installed. **Install** stays
   unavailable when the Codex CLI version is older or cannot be read. An adapter
   that is already installed is refused only when both versions are known and do
   not match: an older Codex CLI with adapter 2.18.0 or newer. If either version
   cannot be read, setup accepts the installed adapter. Every modal dismissal
   checks again and leaves Codex off unless dependencies are available. Click
   **Save** to apply the selection. Login is separate and is not verified by
   the dependency check. If pnpm has no global bin directory,
   run `pnpm setup`, reopen your terminal and ensure `PNPM_HOME` is on Ocman's
   PATH. Restart Ocman if its PATH changed, then click **Check again**. The
   adapter is never installed for the first time without clicking **Install**.
3. Add a Codex connection. If the welcome screen is shown, choose **Set up a
   platform**; otherwise use **Settings → Platform connections**.

   Without an enabled OpenCode connection,
   ocman does not need OpenCode, its binary or its database.
4. Pick a Codex model when starting a new conversation. The model list holds
   the models `codex` reports (`model/list`), tagged with their platform; a
   reference names the platform as a prefix, for example
   `codex:openai/gpt-5.5`. The list is cached for ten minutes.

### Adapter upgrades

Each ocman version expects one adapter version. When ocman starts, also after an
update, each machine with an enabled Codex connection compares its adapter with
that version. If the adapter is older, ocman runs the install command above in
the background. A newer adapter is left alone.

Ocman upgrades only an adapter that pnpm installed globally, and only with Codex
0.166.0 or newer. If it cannot upgrade, the old adapter stays in use and the
**Setup** warning at the top of the page shows the reason and what to do. A
remote machine writes the reason to its own ocman log. Ocman tries again at the
next start. Older adapters keep working, but may not report a monthly spend
limit or extra usage limits.

## How it works

Ocman executes Codex through the
[Codex ACP adapter](https://github.com/agentclientprotocol/codex-acp).
Native `codex app-server` reads and rollout files still supply history,
account metadata and token accounting.

- **History.** A read-only `codex app-server` lists and reads the threads in
  `$CODEX_HOME` (default `~/.codex`), archived and subagent threads included.
  Threads started in a terminal or an editor appear too, within about 30
  seconds. Reading a thread never loads it or starts a turn. Token usage is
  the one thing the app-server does not serve: ocman reads each turn's usage
  from the thread's rollout file (`token_usage_record` lines), including the
  zstd-compressed rollouts Codex writes for older threads.
- **Session usage.** When the ACP adapter sends a usage update, Ocman stores
  the latest context-window counts and any reported cumulative cost in its
  conversation database. Session Info shows the reported cost in the agent's
  unit or falls back to the token-based estimate. Reported totals do not enter
  per-turn accounting or usage analytics.
- **Agent plans.** ACP checklists and Markdown plans appear in Session Info
  when the adapter sends them. Updates replace the matching plan without
  changing the chat transcript or other plans.
- **Sessions ocman drives.** One background supervisor per machine runs on
  ocman's `tmux -L ocman-agents` server and hosts one shared `codex-acp` process
  for all threads it drives. The adapter owns the execution app-server; native
  readers never resume its threads for execution. It starts with the first session operation, not
  with ocman. A running turn and a waiting permission survive an ocman
  restart; a reboot ends them, and the next send starts a new supervisor. If
  the supervisor stops, the next action starts a new one; an action that was
  already on its way to the old one fails and can be repeated.
- **CLI updates.** On the next execution request after the Codex executable is
  replaced, Ocman reloads the idle adapter and resumes the same conversation.
  If the adapter is still working, let it finish or stop the work before
  retrying. An update that removes a helper during a turn can still interrupt
  it. Review any changes before retrying; Ocman does not replay the turn.
- **Adapter updates.** After an adapter upgrade, Ocman starts the new adapter
  on the next execution request once no Codex session is working. Until then, or
  if the new adapter does not start, sessions keep running on the old one.
- **Composer.** Send, image attachments, abort, rename, model and reasoning
  effort. A message sent while a turn runs is added to that turn (Codex's
  ACP steering extension) rather than starting another; Ctrl/Cmd+Enter holds it for the
  next turn instead. Stopping a subagent stops it and the subagents it started;
  the main session keeps running. Replies, reasoning summaries and command output stream
  as they arrive. Native turn reconciliation publishes complete tool payloads
  and accounting before idle. File edits show as patches.
- **Slash commands.** `/review` reviews your uncommitted changes, or follows
  the instructions you type after it; `/compact` summarizes the conversation
  to free context. After a session starts or resumes, the menu also includes
  every command advertised by the installed ACP adapter. Opening the `/` menu
  refreshes this list. Terminal-only commands not exposed by ACP are unavailable.
  Ocman's own commands take precedence over platform commands with the same name,
  including their descriptions and behavior. Every enabled skill Codex reports
  for the session's directory is offered too: `/<skill> <prompt>` sends the prompt with that
  skill attached. Compaction and reviews run as turns, so the session shows as
  busy until they finish.
- **Goals.** While a `/goal` is active, Codex starts turns by itself. Each one
  shows as a normal running turn: its output streams, its permission requests
  reach you, and messages you send join it. Stopping it also pauses the goal.
- **Fork.** `/fork` copies the whole thread through ACP. Forking at a selected
  prompt is unavailable.
- **Panels and usage.** The session changes panel lists every file Codex
  edited with its diff, and the session info panel shows token totals and how
  full the context was after the latest turn. Analytics counts Codex tokens.
  Provider usage shows the Codex plan and its usage windows. While the ACP
  adapter runs, usage comes from the adapter and can include a monthly spend
  limit and extra limits. Otherwise the app-server supplies the usage windows.
- **Ocman's tools.** When ocman's MCP listener is enabled, Codex sessions ocman
  starts get it as an MCP server named `ocman`.

## Thread ownership conflicts

Codex allows only one process to write a thread at a time, even when it is idle.
Ocman reuses sessions already loaded in its ACP connection. ACP does not expose
a native loaded-writer probe, so Ocman does not stop another process or retry a
send through a native execution path. This applies to older Ocman supervisors
too; close their thread before sending it through ACP.

An external, active or unverifiable owner is never stopped. The failed message
shows recovery instructions. Close the thread in the owning Codex terminal or
app, then retry. Ocman never deletes Codex's writer-lock files.

## Permissions

Ocman starts Codex in the adapter's `agent` mode. Codex edits files in the
workspace and uses its own reviewer for approval requests. Ocman handles
requests that the adapter forwards. The adapter reports automatic review
outcomes but does not forward unresolved reviews as approval requests.

The adapter sets the mode for every turn, so the `approval_policy`,
`approvals_reviewer` and `sandbox_mode` in your `config.toml` do not apply to
turns Ocman starts. Set `INITIAL_AGENT_MODE` in the Codex supervisor's environment
to `workspace-write` to route approvals to Ocman, `read-only` to restrict writes,
or `agent-full-access` to run without approval requests. A running tmux server
keeps its existing environment.

Each request Codex makes is decided by ocman like any other platform's: the
session's permission mode, "Allow always" replies, then the
auto-approve reviewer or you. Command approvals match the exact command and
file approvals the exact paths. MCP tool approvals match the tool by name,
`mcp__<server>__<tool>`, so "Allow always" covers every later call of that tool
in the session. Ocman cannot name the tool when Codex asks while calls to
different tools of one server are waiting, or when a subagent asks. Such a
request appears as `acp_tool`, and rules for a single tool do not match it.
Rulesets live in
`~/.local/share/ocman/codex-rules.json`; nothing is written to Codex's
configuration. Questions Codex asks (`request_user_input`) appear as ocman
questions. A request Codex withdraws, for example on interrupt, disappears.

The auto-approve reviewer uses a configured reviewer endpoint, a reachable
OpenCode instance, or Claude Code's judge when that platform is enabled. With
none of these, prompts are left to you.

## Limits

- No `/undo` or `/redo`: Codex can drop turns from a thread's history, but it
  does not restore the files those turns changed and cannot redo, so ocman
  does not offer it.
- No agent selector: Codex has no main agents to switch between.
- No direct `!` shell execution or fork-at-message through ACP. Raw shell
  requests fail as unsupported; they are never sent to the model as prompts.
- After ocman reconnects to a session with an active goal, the adapter denies
  permission requests until you send that session a message.
- Form questions support strings, choices and booleans. Secret and unsupported
  structured forms are declined rather than guessed or routed to another session.
- ACP notices without native message IDs go to diagnostics rather than creating
  conversation messages that cannot be reconciled with native history.
- The session info panel lists no MCP or LSP servers, and Codex reports no
  price. Session Info shows an ACP-reported cost when supplied, otherwise it estimates cost from token counts where a price is known.
- Usage windows the plan does not have show as "not reported yet".
- One Codex home per machine: ocman reads the `CODEX_HOME` it was started with.
- Measured only through recorded fixtures and fakes. There is no automated
  real-CLI test; re-record fixtures with the tagged recorder described in
  `internal/platforms/codex/provider/testdata/0.164.0/README.md`.
