# Render agent results from a restricted catalog

Some results are easier to use as a table, chart or form than as text. When agents had no way to show a chart, they fell back to static screenshots, which lose the values on hover and the data behind them. Letting agents send their own web content would solve that, but would also let them run code in the dashboard.

## Decision

Agents call the `render_ui` MCP tool with data, and ocman draws it with its own components. The format is A2UI v0.9.1 with a catalog that ocman restricts.

- **Data, not web content.** Every value is shown as literal text. The catalog has no HTML, scripts, styles, images or resource URLs. Adding a component that takes a URL or generated code needs a separate security review.
- **Checked twice with the same schemas,** in the Go server and in the browser. An invalid result stays visible as ordinary tool output.
- **Bounded size.** Oversized results are refused.
- **Each call is a snapshot.** It is stored in the normal conversation history and later calls do not change it.
- **Answers go through the user.** A button needs confirmation and then sends a normal message to the session. What the user types in a form is not sent before that.
- **Ocman chooses chart colours.** Agents cannot set them, and the palette is safe for colour-blind users.

## Consequences

Agents can show only what the catalog offers, and a new kind of result needs a change in ocman. A result that has to stay live does not fit, because every result is a snapshot. For a free-form report, an agent publishes an HTML artifact instead ([ADR 0050](0050-treat-html-from-agents-as-untrusted.md)). The catalog is described in [MCP](../features/mcp.md).
