# Run agents in a separate tmux server

Ocman starts the OpenCode server and the supervisors for Claude Code, Codex, Antigravity, Grok, Junie, Kiro and GitHub Copilot. These must keep running when ocman itself restarts, and ocman must be able to find, check and stop them.

## Decision

Ocman runs them in tmux. That gives it more control, and it does not have to build its own process manager.

- **Ocman uses its own tmux server.** It is separate from the user's sessions and does not read their tmux configuration.
- **Agents outlive ocman.** After a restart, ocman finds the running sessions again.
- **OpenCode is started through an interface.** Tmux is the only method now; another one, such as containers, can be added.
- **Ocman chooses the port** and checks that the server answers before it uses it.

## Considered and left out

- **Ordinary background processes.** Ocman would then need its own way to manage them.

## Consequences

Managed sessions and terminals in ocman need tmux, and they work on macOS and Linux only. Saved history can be read without it. A server that the user started outside ocman is never stopped by ocman.
