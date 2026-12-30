# Control permissions with session modes and rules

Agents ask for permission before some actions. Each platform has its own way to configure this, and OpenCode reads a session's rules only once per turn, so a change made during a turn would take effect too late.

## Decision

Each session has a permission mode and its own list of rules. Ocman evaluates them the same way for every platform.

- **Four modes:** Default, Plan only (no edits or shell commands), Auto-accept edits, and YOLO (allow everything except dangerous requests). The mode is chosen before the first message and applies before the first prompt runs. Default uses the machine's and project's settings.
- **Rules allow, ask or deny.** A rule names a permission and a pattern. The last matching rule wins. If a request covers several resources, one denied resource rejects it, and all must be allowed for it to pass.
- **Allow rules do not cover dangerous requests.** Those on the fixed list in [ADR 0055](0055-let-an-ai-judge-approve-permission-requests.md) must go to the user. This does not work yet: allow rules and YOLO mode currently approve them. This is a known bug, described there.
- **Rules can come from history.** The dialog shows earlier requests to make a rule from. Wildcards in them are escaped, so making a rule broader is a deliberate step.
- **A change applies immediately,** also to requests that are already waiting.
- **"Ask" always reaches the user.** The AI judge ([ADR 0055](0055-let-an-ai-judge-approve-permission-requests.md)) does not answer a request that one of these rules marks as "ask".
- **Subagents follow their parent's rules,** and their own rules go first. Separate sessions and worktrees never copy permissions.
- **Ocman's own tools follow the rules too.** Not every platform asks ocman before a tool call, so the MCP server itself hides and refuses denied tools. It also refuses calls while it cannot read the rules. OpenCode enforces them itself.
- **The owning machine keeps and evaluates the rules.**

## Consequences

Rules are not a sandbox. An allowed command has the user's full access to files and network, and patterns match the command's text, not what the shell makes of it. They also do not change a platform's own configuration, or cover actions that never ask for permission. Withholding ocman's tools limits a cooperating agent and is not a security boundary, because a client that names no session is not limited.

Usage is described in [Session permissions](../features/session-permissions.md).
