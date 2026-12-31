# ACP execution transport

`acpexec` is the shared ACP v1 execution client. Codex uses it by default inside
its existing supervisor. It is an execution transport, not another platform ID.
OpenCode and Claude execution paths are unchanged.

## Commands

`Command` names an already-installed executable and its arguments. Codex
launches the separately installed `codex-acp` adapter from the
`@agentclientprotocol/codex-acp` package. This package installs nothing and
never runs an on-demand package manager. Credentials and the effective native configuration
must be supplied on the owning machine through the child environment.

## Contract

- `Start` launches one process, negotiates ACP v1 and exposes its handshake through
  `Info`. A failed handshake closes the pipes and reaps the child. The start
  context controls only initialization; the supervisor must call `Close`.
- `NewSession`, `LoadSession`, `ResumeSession`, `ListSessions` and `CloseSession`
  preserve native session IDs and require absolute working directories. Load,
  resume, list and close are capability-gated. Load replays history; resume does
  not. There is no implicit substitution.
- `ConfigOptions` returns the options an agent last published for a session that
  was created or loaded, and a channel that closes at the next change. Use it for
  an agent that publishes its models only after it opened the session.
- `HistoryReader` provides a reusable `platforms.HistoryReader` for ACP agents
  that support `session/list` and `session/load` (releasing sessions via
  `session/close` and reaping idle reader processes). It is driven only by
  Ocman's periodic conversation importer (`internal/conversationingest`) so the
  UI always reads from Ocman's canonical database. `ReplayConverter` folds
  replayed `UserMessageChunk`, `AgentMessageChunk`, `AgentThoughtChunk`,
  `ToolCall` and `ToolCallUpdate` notifications into v1 messages and parts.
  Set `HistoryConfig.ListedOnly` for an agent that creates a session it is asked
  to load but does not have, and `Include` to leave out some listed sessions.
  Set `HistoryConfig.Stamp` when the agent's listed `UpdatedAt` can change
  without new content; otherwise every change imports the session again.
- An update that cannot be recorded fails every operation active on its
  session, including a load replaying history. A failure while no operation
  runs fails the session's next operation; it is never silently discarded.
- `Prompt` streams typed SDK notifications into `Handlers.Update`. Notifications
  are ordered, and preceding callbacks finish before a successful prompt result.
  A failed update handler cancels and fails that session's prompt, so a
  refused event cannot appear to be a recorded successful turn. ACP
  cancellation is session-scoped, so that cancellation is fenced: the failed
  prompt does not return, and the session's next operation is not admitted,
  until it has been sent or skipped because the prompt already settled. Other
  sessions on the shared adapter keep running; only transport failures and
  failed subagent updates disconnect. Every session's updates share one
  goroutine, so handlers must not block on slow work such as RPC polling.
- Permission callbacks receive the native request and offered options. A missing
  handler or cancelled request cancels permission. Invalid or unoffered choices
  are rejected. Handlers must honor cancellation and be concurrency-safe.
- `Cancel` requests interruption; a prompt's terminal response confirms settlement.
  Timeout, transport failure and cancellation never authorize automatic replay or
  native fallback. The client does not release session ownership on these errors.
- File, terminal and terminal-auth capabilities are not advertised. Form
  elicitation is advertised only when its optional handler is provided. The
  wire dispatcher preserves the session/tool scope omitted by the SDK's
  generated elicitation union, so concurrent session questions stay isolated.
  File and terminal callbacks reject requests rather than executing host actions.
  The agent remains responsible for its own tools. `Authenticate` accepts only
  advertised agent-handled auth methods.
- The unstable `session.promptSuggestions` capability is advertised only while
  the machine's Suggested prompts setting is on, read when the adapter starts, so
  a running adapter keeps what it advertised. Incoming updates are checked
  against the current setting. A suggestion that cannot be saved is logged and
  dropped; it never fails the session's prompt.
  `PublishPromptSuggestion` forwards the first suggestion made only of text;
  anything else withdraws the current one. Vendor-specific `_meta` suggestions
  are ignored.
- `Account` reads account quota with the unstable `quota/status` request, only from
  an agent that advertises `agentCapabilities.quota`. The SDK does not know either,
  so `quota.go` defines the wire shape. It maps usage windows to `RateLimits` and
  dollar limits to `Budgets`; a value the agent leaves out stays unknown.
  A supervisor passes the clients it already runs to a `QuotaReader` and serves
  the result on `GET /account`. Reading never starts an agent. Once an agent has
  advertised quota, having none running is an error instead of unsupported, so
  the last reading stays visible with its age. `quota/status_update` is ignored
  because readers poll.
- `Close` is idempotent, closes the transport and waits up to two seconds before
  killing and reaping an uncooperative adapter process. It is not a replacement
  for platform-specific descendant cleanup and supervisor lifecycle management.
- SDK diagnostics go to logrus. A close ocman starts is logged at debug, an
  unexpected disconnect at info, and raw wire messages only as their size.

The maintained [Go ACP SDK](https://github.com/coder/acp-go-sdk) owns the JSON-RPC
wire types and framing. A small dispatcher retains scoped form fields alongside
the generated SDK payload. Tests use a disposable test executable as the agent,
never an installed agent, credentials or writable platform databases.

## Platform integration requirements

Codex implements these requirements in `codex/provider/acp_*.go`. Other platforms
must meet them before enabling this transport:

1. Launch through the owning Host/runtime and retain one execution owner per
   session. Keep native platform IDs and the owner/source-scoped identity mapping.
2. Bridge notifications and permission callbacks to the existing supervisor spool
   and prompt lifecycle. Reconcile ACP live identities with the single native
   history converter before publishing messages.
3. Retain native history readers, accounting and unsupported controls. Keep
   browsing independent of execution process startup.
4. Add explicit opt-in configuration, adapter availability checks and a tested
   capability matrix. Pin supported adapter versions. Upgrade only to the
   pin, never to the latest release.
5. Test restart, disconnect, pending permissions, native-history reconciliation
   and background tasks before replacing any native execution operation.
