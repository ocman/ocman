# Keep message bookmarks in the browser

An important answer in a long conversation is hard to find again.

## Decision

A user can bookmark a message and jump back to it from the Bookmarks pane.

- **Bookmarks are stored in the browser,** per session. The server does not know them.
- **A bookmark keeps a short preview,** with the role, session title and project. The pane can therefore show it without loading the conversation.
- **The pane shows all projects,** with the current project first.
- **Bookmarks follow a session** when its identity changes from an older format.

## Consequences

Bookmarks are not shared between browsers or devices, and are lost when the browser's site data is cleared. A preview does not change when the message does.
