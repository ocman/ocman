# Adapt platforms behind one interface

Ocman started as a dashboard for OpenCode, and creation paths named OpenCode directly. It should also work without OpenCode installed, hold sessions of several platforms in one project, and accept the next command-line agent without changes to handlers or the frontend.

## Decision

Every platform is an adapter behind `platforms.Platform`. Session creation names its platform; it may be left out only when a single platform is available.

- **The frontend sees capabilities, never the platform's identity.** A control appears because the backend reports support for it. Until capabilities are known, everything they gate stays hidden. A lint rule rejects checks on platform names.
- **A missing feature is a capability, not an error.** OpenCode-only controls are hidden elsewhere.
- **Any subset of platforms can run.** Without OpenCode, ocman does not need its binary or database.
- **OpenCode keeps a native adapter.** Claude Code and Codex run behind ocman's own internal backend protocol, a small HTTP and event-stream interface on a local socket.
- **The platform's own tool owns the login.** Ocman runs the installed `claude` binary and never reads, stores or proxies its credentials.
- **Adapters execute and observe; browsing reads ocman's own history.** A platform does not have to be running to show its sessions.

## Considered and left out

- **Imitating OpenCode's API for Claude Code.** The OpenCode adapter lists and archives through its database, so only half would be reused, and Claude support would depend on OpenCode releases.
- **Reading Claude Code only through hooks.** An earlier version did this and was removed. Hooks remain only for sessions started in a terminal.
- **Choosing the platform from a model name while creating a session.** The caller passes the platform. Picking a model in the composer selects it earlier.

## Consequences

A new platform implements execution, observation and history reading, and its missing abilities appear as disabled capabilities. The backend protocol and its reasons are in [spec/multi-agent-support](../../spec/multi-agent-support/architecture.md).
