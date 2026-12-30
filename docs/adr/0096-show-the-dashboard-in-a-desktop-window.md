# Show the dashboard in a desktop window

Some users want ocman as an app with its own window, without a second user interface to maintain.

## Decision

The desktop app is the normal ocman server with a native window, built with Wails. The window loads the same dashboard as a browser.

- **The window opens the server's own address** on a free local port. The server sees normal browser requests, so its host and origin checks stay the same.
- **One app per state database.** Starting it again brings the existing window forward, before a second server can start.
- **Closing the window stops the server,** with a few seconds to finish.
- **A server that does not start gives a readable page** with a retry, not an empty window.
- **Wails is only in desktop builds.** Other builds do not contain it and reject `-gui`.

## Considered and left out

- **Passing requests through Wails.** This was the first version. The server refused those requests because of their host and origin, and WebSocket connections, which the terminal needs, did not work.

## Consequences

Features work in the browser and the app from the same code. Only details of the window, such as dragging the title bar, need code for the desktop.
