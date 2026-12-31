# Start the right panel closed

A session page has a right panel with panes such as Session info, Session changes and PRs & Issues. It needs a starting state for a browser that has no saved layout yet.

## Decision

- **Every pane starts closed.** Only the icon strip shows on the right. Selecting an icon opens its pane, and several panes can be open at once, one above the other.
- **The browser keeps the layout.** Open panes, their order and their sizes are stored in the browser, not on the server. A saved layout takes precedence over the default, so changing the default does not close panes for existing users.
- **A phone opens one pane.** Opening session details on a narrow screen with every pane closed opens Session info, because a full-screen overlay with only the icon strip looks broken. That choice is saved like any other.

## Consequences

The default applies per browser, not per ocman installation. A new browser or device, or one whose site data was cleared, starts with every pane closed even when ocman itself is not new.
