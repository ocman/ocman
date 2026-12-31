# Set up ocman's tools in each agent

An agent can use ocman's tools only when it knows the MCP server and how to use it. Editing each agent's configuration by hand is work, and those files belong to the user.

## Decision

Ocman connects the agents it manages to its MCP server and gives them its bundled skills.

- **OpenCode's own configuration changes only after the user agrees.** Ocman offers to install its entry, makes a backup first and changes nothing else in the file.
- **An entry that is already there is kept working.** Ocman can repair it at startup, but never adds one by itself.
- **A file with comments is not rewritten,** because the comments would be lost. Ocman shows what to add by hand.
- **Other agents get the server when ocman starts them,** so their configuration files do not change. The access token stays off the command line.
- **Skills use each platform's own place for skills.** Ocman never replaces a skill the user put there. Edits to a skill that ocman installed are kept for Codex, Antigravity, Grok, Junie, Kiro and GitHub Copilot, but overwritten for OpenCode and Claude Code.

## Consequences

An agent started outside ocman needs its own setup. Skills in a shared Codex home are also visible to Codex sessions outside ocman, and skills in the Grok, Junie, Kiro or Copilot home to sessions of that CLI outside ocman. Setup is in [MCP](../features/mcp.md), and access in [Authenticate the local MCP server](0028-authenticate-the-local-mcp-server.md).
