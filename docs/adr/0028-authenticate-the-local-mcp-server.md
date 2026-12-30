# Authenticate the local MCP server

Agents reach ocman's tools over MCP. Those clients cannot send the dashboard's login cookie, so with a password configured every local agent was refused. Skipping the login on the dashboard's port is not safe: behind a reverse proxy, every request appears to come from the local machine.

## Decision

MCP has its own listener, on a loopback address only, and requires a token.

- **A separate port keeps it away from proxies.** A proxy that points at the dashboard cannot reach it. Ocman refuses to bind it to any other address.
- **Being local is not enough.** Any user on the machine can open a loopback port, so each request needs the installation's token. The endpoint for Claude's hooks has the same rule.
- **Other users cannot read the token.** It is sealed in the state database and written to a file only the owner can read. It never appears in command arguments, URLs or the agent's main configuration.
- **It fails closed.** If the token cannot be loaded, the listener does not start.
- **The dashboard's port keeps its own rules.** Its MCP endpoint accepts local requests and applies the dashboard login.

## Considered and left out

- **Trusting the peer address.** The first version did, which let any local user drive sessions and read webhook secrets.
- **Accepting MCP clients without a login on the dashboard's port.** A reverse proxy would expose tools that start sessions.

## Consequences

Ocman configures the agents it manages. Any other MCP client must add the header itself from a private file. The token identifies the installation, not the calling session, so it does not separate one agent from another. Setup is in [MCP server](../features/mcp.md#authentication).
