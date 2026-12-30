# Run plugins as separate programs

A plugin extends ocman with work ocman should not contain. Its author should be able to write it in the language that suits the work, not only in Go because ocman is written in Go.

## Decision

A plugin is an executable that ocman starts and supervises. They exchange JSON messages, one per line, over standard input and output. Any language that can read and write text can implement this.

- **The Go SDK is optional.** The protocol is documented on its own, and the SDK is a convenience on top of it.
- **`describe` and `serve` are separate.** The first prints what the plugin is and exits. The second does the work, after ocman has accepted the plugin's versions.
- **Capabilities are versioned one by one.** A plugin and ocman use the newest version both know and leave out what either does not.
- **Ocman limits what a plugin can use up.** Message size, output, concurrency and time are bounded, and a plugin that breaks the protocol is stopped.
- **A crash does not repeat work.** Waiting calls fail, and are not sent again. Ocman restarts the plugin with growing delays, a limited number of times. After that it stays stopped until the user steps in.
- **The environment is nearly empty.** Configuration arrives separately, as described in [ADR 0034](0034-keep-plugin-settings-and-secrets-with-the-host.md).

## Considered and left out

- **Loading plugins into ocman's own process.** This ties authors to ocman's language.

## Consequences

Each running plugin costs a process, and every call crosses a process boundary. Authors ship a build for each operating system they support. A separate process is not a sandbox: a plugin still has the user's access to the machine, which is why it needs approval first ([ADR 0033](0033-approve-plugin-grants-before-running-a-plugin.md)). The messages are defined in [the protocol reference](../../sdk/protocol/README.md).
