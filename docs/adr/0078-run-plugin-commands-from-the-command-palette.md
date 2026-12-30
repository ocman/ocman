# Run plugin commands from the command palette

A plugin can offer a command that the user runs when needed, such as making a report about a session. The plugin should not need its own page for that, and should not receive more information than the command needs.

## Decision

A plugin declares its commands, and ocman shows them in the command palette. The command belongs to everything, a project or a session.

- **The plugin gets only approved context,** such as an ID of the project or session. An ID gives no access to transcripts, files or credentials. Commands take no other input.
- **Ocman asks for confirmation** if the command declares it, before it calls the plugin.
- **Results are typed data:** a notice, a link, a file, a page in ocman or a request to refresh. Ocman draws them. HTML and scripts are refused.
- **A command does not run twice by accident.** Ocman records each request before it calls the plugin and never retries it as a new one. After a restart, an uncertain request is refused instead of repeated.
- **Time and size are limited.**

Agents do not use these commands. Plugins offer tools to agents separately ([ADR 0012](0012-expose-plugin-operations-as-mcp-tools.md)).

## Consequences

A command that needs input from the user does not fit; the plugin then needs a page. Results are kept only in memory, except files. The format is described in [Plugins](../features/plugins.md).
