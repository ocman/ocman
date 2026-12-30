# Show plugin trees in the session sidebar

Some tools keep information about a project that is useful next to a session, such as the tickets in Beads. Ocman had a built-in tab for Beads, although not every user has that tool.

## Decision

A plugin can add a tab with a tree to the session sidebar. Beads is now such a plugin.

- **The plugin supplies data, ocman draws it.** The plugin sends no code to the browser. The tree has a limited size and cannot be changed from the sidebar.
- **It runs on the machine that owns the project,** also for remote sessions, and must be enabled there.
- **It needs a separate approval,** because ocman gives the plugin the project's directory.
- **Nothing runs until the user opens the tab.** Showing the list of tabs does not call the plugin. Closing the tab stops updates and cancels a running request.
- **A failed update keeps the last tree** and offers a retry.

## Consequences

The tab is also there for projects without data, because ocman does not check that in advance. Users of the former Beads tab have to install the plugin on each machine. An example is described in [Beads plugin](../features/beads.md).
