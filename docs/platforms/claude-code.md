---
title: Claude Code
aliases: [/docs/features/claude-code/]
weight: 2
---

Ocman can show and drive [Claude Code](https://docs.anthropic.com/en/docs/claude-code)
sessions next to, or instead of, OpenCode sessions. Claude sessions use the same
list, transcript view, composer, permission prompts, worktrees, routines,
Factory and multi-remote support as OpenCode sessions.

## Terms of use

Ocman does not talk to Anthropic's model API on your behalf. It runs **your own
`claude` binary**, which signs in with **your own Claude account** (a Claude
subscription or an API key, whatever `claude` is logged in with). Every turn,
judge call and worktree name ocman asks for counts against that account.
**You are responsible for using it within your plan's terms.** Ocman never
reads, stores, copies or refreshes your Claude credentials.

## Setup

1. Install Claude Code and log in once in a terminal (`claude`). Ocman requires
   an installed CLI to drive sessions, but automatic Claude updates are not
   blocked by an exact version pin. Recorded protocol fixtures use **2.1.220**;
   browsing transcripts also works when the CLI is absent.
2. Start ocman and add Claude Code. If the welcome screen is shown, choose
   **Set up a platform**; otherwise use **Settings → Platform connections**.

   Without an enabled OpenCode connection ocman does not need OpenCode, its binary or
   its database, and never runs or looks for it. OpenCode-only features are
   hidden: the reviewer model, the OpenCode MCP config
   prompt and `/restart-opencode`.
3. Pick a model when starting a new conversation: the model list holds every
   platform's models on that machine, each tagged with its platform, and the
   model you pick decides the platform. A model reference names its platform as
   a prefix, `claudecode:anthropic/sonnet`; an unprefixed `provider/model` is
   OpenCode, so existing references keep working. Without a model the
   conversation starts on OpenCode when it is enabled, otherwise on a platform
   the machine runs. Routines, Factory models, plugin conversations (`model`)
   and MCP `sessions create` (`model`) take the same references; child
   sessions, PR/Issue launches and MCP `sessions create` from a session use that
   session's platform. Project pickers list directories from both platforms.

Ocman reads transcripts from `~/.claude/projects`, or from
`$CLAUDE_CONFIG_DIR/projects` when ocman inherits that variable. Sessions ocman
starts use the `claude` binary and `CLAUDE_CONFIG_DIR` ocman itself was started
with, even though their background supervisor runs under tmux. Restarting ocman
with another `claude` or another `CLAUDE_CONFIG_DIR` replaces each supervisor
once its sessions are idle and no prompt is waiting; until then its permission
and question prompts still reach you and can be answered. A session ocman
started is tied to the `CLAUDE_CONFIG_DIR` it was started under, because its
history lives there: under another configuration it is read-only and sending
to it reports that it is unavailable, and switching back makes it drivable
again.

## Agent SDK compatibility

Ocman's Go integration mirrors Anthropic's Python Agent SDK transport revision
**0.2.166**, using your installed CLI rather than a bundled SDK executable.
Claude children, catalog/account probes, judges and naming helpers receive
`CLAUDE_CODE_ENTRYPOINT=sdk-py` and `CLAUDE_AGENT_SDK_VERSION=0.2.166`.
The CLI therefore generates the Agent SDK client identification and API headers
itself. Ocman removes the inherited `CLAUDECODE` nesting marker and sets `PWD`
to the child's working directory, while preserving the active Claude configuration
and authentication environment.
Existing supervisors from before this transport revision drain and are replaced
once idle, preserving active turns and pending prompts during the upgrade.

Each live child completes an `initialize` control handshake before receiving
its first prompt. Model changes and interrupts wait for the CLI's acknowledgment;
an interrupt preserves inputs Claude reports as still queued. Subagent text is
enabled through initialization. Ocman keeps Claude Code's native system prompt
and user/project settings, corresponding to the SDK's Claude Code preset rather
than its empty system-prompt default.

Agents started by Claude's Workflow tool are child sessions too. They appear
below the workflow call in the conversation, grouped by phase, with a link and
live status for each agent, and in the Lineage pane under their workflow label.
Live status needs a session ocman runs; in a terminal session an agent that is
still working reads as interrupted until it finishes.

A result ends one turn, but background tasks can owe another turn. Ocman reads
Claude's session-state events and delegated-task lifecycle before publishing idle.
Older CLIs that emit no session-state events use the task ledger and result frame.
The SDK's `CLAUDE_CODE_PRINT_BG_WAIT_CEILING_MS` bounds the wait between turns to
10 minutes by default; `0` disables that ceiling. A running delegated task or a
permission wait is never cut short by it. Corrupt or oversized stream messages
fail visibly, and process shutdown allows stdin EOF, then SIGTERM, then SIGKILL.

## What you get

- **Automatic session titles.** After the first accepted prompt, ocman runs a
  separate, tool-free Haiku helper using Claude Code's native title prompt,
  recorded from CLI 2.1.289. The helper has no MCP servers and saves no transcript;
  its prompt and reply never appear in your conversation. It uses the separate
  helper budget, so naming does not interrupt your running turn. Explicit titles
  and manual renames win, including a rename while generation is in progress.
  A naming failure keeps the first-prompt title. This runs on the session's owner,
  including remote machines. OpenCode keeps its own native automatic titling.

- **Browsing.** Every Claude session, including ones you started in a terminal,
  is listed with its title, directory, tokens, last activity and status; the
  model shows in the session view and on each reply.
  Subagents appear as children of the tool call that started them, also
  while they run: a live subagent's text, thinking and tool calls stream into
  its own session under the spawning Task call, never into the parent. Archive,
  seen state, pinning and auto-archive work as for OpenCode. Ocman keeps a
  disposable index of your transcripts (`claude-index.db` beside `state.db`);
  delete it and it is rebuilt.
- **Sessions ocman starts.** Send, hold for the next turn (Ctrl/Cmd+Enter),
  abort, rename, fork, compact, slash commands and skills, and attachments.
  Ocman runs `claude` with pipes, at most 20 processes alive at a time per
  machine (a stopping process keeps its place until it has exited); an idle
  process exits after 10 minutes and is resumed on the next message. A process
  with schedules that Claude reports (`/loop`, cron or wake-ups) stays alive, and
  gives up its place only when a session has waited 12 seconds and no other idle
  process freed one. Changing the session's effort, ocman's MCP address or the
  prompt suggestions setting still restarts it on the next message, which ends
  its schedules. Short
  one-shot `claude` calls (the command and account probes, the auto-approve
  judge, worktree naming) have their own limit of 2 at a time, so a judge never
  waits behind sessions that wait for its verdict. If the slot directory
  (`claude-slots` beside `state.db`) cannot be used, the turn fails with that
  error instead of waiting. A command
  whose only output is its result text (for example `/cost`) shows that text as
  the reply.
- **Suggested prompts.** Turn on **Settings → Conversation → Suggested prompts**
  to have Claude guess your next message. The guess appears as placeholder text
  in the empty composer once a turn has ended; press **Tab** or its **Tab** button
  to put it in the box, where you can edit it before sending. It disappears when
  the next turn starts and is never saved in the conversation. Claude does not
  suggest something after every turn. The setting is off by default because
  generating suggestions can add to your usage. It applies to one machine, and
  an open Claude session picks up a change with its next message. A process kept
  alive by a background task may keep generating suggestions until that task ends,
  but ocman accepts no new ones once you turn the setting off. A suggestion that
  is already showing stays until the next turn starts.
- **Slash-command discovery.** The menu combines the directory's CLI command
  catalog with commands reported by an already-running session. Opening `/`
  refreshes the list. Ocman's built-ins override matching platform names in
  both descriptions and behavior. Commands that require Claude's terminal UI
  are not available through its SDK.
- **Reasoning effort.** The composer offers the effort levels your Claude CLI
  reports for the selected model. Selecting an effort passes `--effort` to Claude;
  selecting default leaves the CLI's configured default in effect. Changing it
  resumes an idle session with the new setting. Messages sent during a running
  turn keep that turn's model and effort.
- **Turn outcome.** A turn ends when every message you sent during it has
  finished: a message sent mid-turn keeps the session busy until Claude has run
  it, and background tasks (agents, workflows, background shells and monitors)
  keep it busy until they end and their continuation finishes, as in Claude
  Code's own session runner. Abort stops them. A failed result, a crashed `claude` or a failed launch ends the turn as
  `error` (a routine run records a failure); an abort ends it without an error,
  including a turn still waiting for one of the 4 process slots, which then
  never starts.
- **Saving state.** If ocman cannot save a permission rule, an "Allow always"
  reply or which sessions it started, the action fails with an error instead of
  pretending to succeed, and an unanswered "Allow always" prompt stays open. If
  the supervisor refuses one of a turn's events because it is too large, the
  turn ends as `error`. If Claude already received your answer but ocman could
  not record it, the reply fails, and a different answer is refused because
  Claude's decision stands. An "Allow always" whose outcome ocman could not
  save is applied once it can save again, also after a restart.
- **Usage limits.** Session status follows the turn's outcome: `error` if the
  turn failed, `done` if it completed. A usage limit does not keep a finished
  session running until the quota resets. Usage windows remain available in
  Subscription Usage.

Sessions you started in a terminal can be **continued in ocman**, including
through a hub. Sending the next message adopts the existing conversation and
resumes its history on the owning machine. Opening it launches nothing.
After an upgrade, an older project supervisor drains and is replaced once idle
before it can accept these continuation requests.
Subagent transcripts cannot be continued as independent conversations, and
sessions recorded under another Claude configuration remain read-only.

When the optional hooks report another Claude instance, a small, dismissible
warning appears. It does not block sending or queueing. Detection is best effort:
ocman checks the reported process, or uses a five-minute activity hint when its
PID cannot be identified. The warning is checked when session details refresh;
no warning does not prove another instance is absent. Both instances can modify
the session and its files. Ocman's Stop button and prompt controls only affect
the instance ocman starts, not the original terminal.

## Permissions

Sessions ocman starts use Claude's `default` permission mode unless native Auto
is enabled. Tool calls the CLI still wants approved are asked of ocman. Ocman decides them the same way
as for OpenCode: the session's permission mode (Default, Plan only, Auto-accept
edits, YOLO or custom rules), "Allow always" replies, then the auto-approve judge or you. Rulesets are stored by
ocman in `~/.local/share/ocman/claude-rules.json`; nothing is written to your
Claude settings. `AskUserQuestion` appears as an ocman question, and prompts from
Claude subagents appear on the session that started them. "Allow always"
approves that exact command, path or URL, not a wider pattern: a `*` or `?` in
it is a literal character (shown as `\*` or `\?` in the prompt), and in your
own custom rules a backslash before `*`, `?` or `\` makes it literal too.
Approvals saved by earlier ocman builds, and prompts from a Claude
supervisor started by one, are upgraded to exact approvals automatically. The judge sees your recent messages
in the session. Prompts and their answers arrive on the session's event stream,
so nothing polls for them.

### Native Auto

With Claude Code **2.1.299 or newer on the session's owning machine**, open the
session's permission lock menu and choose **Enable native Auto**. Claude's own
classifier reviews tool calls. The selected model, account and provider must
support Auto; Claude reports unavailable combinations rather than ocman guessing
from model names. For an idle session, the menu marks Auto as **next turn** until
a child accepts it. Running sessions change mode after Claude acknowledges it.

To start new sessions in Auto, set `"permissions": {"defaultMode": "auto"}` in
the Claude account's user `settings.json` on the session's owning machine. Ocman
reads the selected account's config directory, normally `~/.claude`, when it
creates the session. It does not inherit other modes or project settings for
this default, and edits to the file do not change existing sessions.

Native Auto is independent of ocman's rules and auto-approve toggle. Enabling or
disabling it preserves both. On these CLI versions, ocman checks its restrictions
through a pre-execution callback before Claude's own approvals, including allow
rules in your Claude settings. An ocman approval continues native checks instead
of bypassing them, and a native denial remains denied. Unresolved permission
requests still reach ocman's judge or you. A callback left unanswered for 30
minutes stops the child rather than timing out into an approval.

Claude can return to Default after switching to an unsupported model. The menu
refreshes on session changes and window focus. Disable native Auto before
downgrading below 2.1.299; saved Auto sessions otherwise refuse to launch without
the required enforcement support. OpenCode does not expose this native option;
its existing permission rules and ocman reviewer are unchanged.

On **older Claude CLIs**, allow rules in `~/.claude/settings.json`, a project's
`.claude/settings.json` or `.claude/settings.local.json` resolve before ocman is
asked. Calls they allow bypass ocman's rules and judge. Remove those allow rules
if ocman should decide, or upgrade to use the pre-execution checks.

When no OpenCode instance is reachable, the auto-approve judge runs
`claude -p --model haiku --no-session-persistence --strict-mcp-config` with no
tools. An OpenCode-only ocman never uses Claude for judging.

## Claude hook plugin

Terminal sessions get their status from their transcripts. A transcript that ends
mid-turn reads as interrupted, however recently it was written.

Ocman installs the plugin automatically at startup. It writes the plugin to
`~/.local/share/ocman/claude-marketplace`, versioned by its content, then runs
`claude plugin marketplace add` and `claude plugin install ocman@ocman --scope user`
when it is missing, or `claude plugin marketplace update ocman` and
`claude plugin update ocman@ocman --scope user` when Claude's cached copy is
stale. This runs in the background and never edits `~/.claude` directly. Running
Claude sessions load updated hooks after a restart. Settings → Hooks
still offers **Install** and **Uninstall**; uninstalling lasts until the next start.

The plugin has two kinds of hooks, all running `ocman hook`, which gives up after
one second and always exits 0, so Claude is never failed when ocman is stopped
or its binary has moved:

- **History hooks** (`SessionStart`, `UserPromptSubmit`, `PostToolUse`, `Stop`,
  `SubagentStop`, `PreCompact`, `SessionEnd`) run in every Claude session,
  including ones started in a terminal. They append the session id and
  transcript path to `~/.local/share/ocman/journal/claudecode`, even while ocman
  is stopped. Conversation history ingestion follows that journal instead of
  polling; see [architecture](../other/architecture.md).
- **Status hooks** post the session id to ocman's MCP listener (`-mcp-addr`),
  with the listener's bearer token, only from Claude processes ocman launched
  (`OCMAN_MANAGED=1`). `Notification`
  and `PreToolUse` are status-only, so standalone sessions never execute ocman
  for them. Hooks also report a best-effort Claude process ID for the
  external-instance warning; hooks from processes ocman starts are excluded.

The hook command holds the ocman binary path, listener address, the path of
the listener's bearer-token file and the journal path; ocman rewrites and
refreshes the plugin when any of them change. The token itself stays in the
`0600` token file and never appears in the hook command (see
[MCP authentication](../features/mcp.md#authentication)).

## Usage and subscription

Claude sessions appear in the analytics views with their transcript token
counts. Claude reports no price, so their cost is the token count priced at
public API rates and is labelled **API-equivalent**; a subscription does not
bill it. A Claude-only ocman keeps the analytics
views in the retained `state_conv.db` conversation store beside `state.db`,
without an OpenCode database. Analytics uses imported data while history sync
is incomplete; there is no native-database fallback. The retired
`analytics-cache.db` is unused and can no longer supply these views.
Analytics → Models & Cost also shows the subscription limits described below.

Provider usage shows the Claude account's subscription type and
its 5-hour, weekly and per-model weekly utilisation. Ocman asks your `claude`
binary for both in one startup handshake (no prompt is sent): the plan comes
from the handshake and utilisation from the CLI's `get_usage` request, re-checked
at most every minute. A CLI without `get_usage` is re-checked at most every 10
minutes, and its utilisation comes from the rate-limit reports the CLI emits
during sessions ocman runs. A window the CLI has not reported, or whose
reset time has passed, shows **not reported yet**; terminal-started sessions
do not contribute. Reports are kept per Claude configuration directory and per
login: after switching `CLAUDE_CONFIG_DIR` or logging another account in, the
previous account's utilisation is not shown. Ocman never reads your Claude login or calls Anthropic
itself. Sign-in stays with the CLI: run `claude` to log in or renew it.

## Limits

- Continuing a terminal-started session does not stop or take over its original
  process. External-instance warnings require hooks and are best effort.
- Sessions ocman launches run in one background supervisor per repository
  (a session on ocman's `tmux -L ocman-agents` server, shared with OpenCode), so a running turn and a pending
  permission survive an ocman restart, including a crash. A reboot ends them;
  the session stays drivable and the next send starts a new supervisor. A
  supervisor left by an incompatible ocman version keeps its waiting
  permission answerable and is replaced once it settles; until then new
  messages to that repository are refused with a retry hint, and auto-approve
  leaves that supervisor's permissions to you when it cannot tell whether an
  approval reached Claude. When ocman
  restarts on another MCP listener address, a running turn finishes on its
  current `claude` process and the next one uses the new address.
- No shell operation: the composer has no `!` shell mode for Claude, so `!cmd`
  is sent to Claude as an ordinary prompt.
- The model picker offers the `opus`, `sonnet` and `haiku` aliases. Slash
  commands are the ones your `claude` reports for the directory (its startup
  handshake, run there with ocman's plugin and cached for 10 minutes). ocman's
  own skills, your `~/.claude/skills` and the project's `.claude/skills` are
  marked as skills, as is any skill a session in that directory reported.
  Claude's composer has no agent selector or agent-cycling shortcut because
  ocman cannot change the main agent of a running Claude process. Claude's
  native `--agent` option selects an agent at startup or resume; subagent
  definitions are not selectable main agents in ocman. Without a working CLI
  the command list is empty and `/name` is still sent as prompt text.
- Forking copies the whole session: `/fork` offers only **Full session**,
  because the CLI has no measured way to fork at a chosen message.
- Revert, unrevert and the session changes view are not available; `/undo`
  and `/redo` are not offered.
- Replies stream token by token for text and thinking; a tool call appears
  once its input is complete.
- Renaming during a running turn shows the new title at once and writes it to
  the transcript after the turn, so ocman never writes while `claude` does.
- One Claude account per machine.
- Measured only through recorded fixtures, not yet checked against a live
  `claude`: the exact usage-limit message (no real limit was hit, so detection
  follows the documented `rejected` rate-limit report), whether the CLI keeps a
  title ocman appended after its own later writes, and when it reports a
  message sent mid-turn as started. There is no automated real-CLI test.
- Known issues, not yet fixed: if writing the end of one turn fails just as
  you send the next message, that new turn can be stopped and shown as an
  error (send it again); an auto-approval whose reply is interrupted (a lost
  response or an ocman crash at that moment) can be shown as yours or lose its
  audit entry; renaming works on a session started under another
  `CLAUDE_CONFIG_DIR`, which should be read-only; and after an upgrade that
  changes ocman's provider protocol, a repository's running supervisor is
  replaced once idle, so new messages there wait until its turns finish.
- [Remote machines](../features/multi-remote.md): Claude runs on, and
  signs in as, the machine that owns the session.
