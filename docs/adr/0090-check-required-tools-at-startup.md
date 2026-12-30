# Check required tools at startup

Ocman depends on programs that it does not install, such as Git, tmux, Node.js and the agents themselves. When one is missing, a session would fail later with an error that is hard to understand.

## Decision

Ocman checks these tools when it starts and shows what is missing and how to install it.

- **A missing required tool shows a setup page.** Tmux and Node.js must be there before the user continues with the setup.
- **A missing optional tool shows a notice** that can be dismissed, and hides only what needs it.
- **Tools for an agent are checked only when that agent is enabled.**
- **An unsupported OpenCode version turns off OpenCode only.** Other platforms and saved history keep working.
- **Each machine checks its own tools.**

## Consequences

Ocman looks for tools on its own search path, which can differ from the user's terminal. It checks that a tool is present, but not always that the user is logged in. Requirements are listed in the [Introduction](../introduction/_index.md#requirements).
