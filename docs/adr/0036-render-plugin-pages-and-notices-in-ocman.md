# Render plugin pages and notices in ocman

A plugin needs a place to show and edit its data, and a way to draw attention to it. This should look and behave like the rest of ocman, work for plugins on other machines and not require running plugin code in the browser.

## Decision

Plugins send typed data, and ocman renders it.

- **`page.v1` adds pages to navigation.** A plugin describes forms, lists, details and drawers from a fixed set of fields. It keeps its own data and checks it. Ocman supplies controls such as the project and model pickers.
- **A save is never repeated automatically.** Plugins use revisions to refuse a save based on old data.
- **Navigation icons need no grant.** An icon is a name from ocman's icon font or a small image restricted to safe shapes, shown as an image and never inserted as markup.
- **A badge is a dot or a number.** It carries no text. Opening the page does not clear it, because only the plugin knows whether the matter is handled.
- **Notices are plain text.** Their buttons can only run actions the plugin already declared, with the usual confirmation. They cannot contain links.
- **Badges and notices describe the running process.** They are kept in memory and disappear when the plugin stops or loses the grant.

When a notice poll cannot read or decode stored plugin authorization, the machine serving the notices logs the cause and plugin ID. The browser receives a generic server error. A canceled poll uses the cancellation response and produces no authorization warning.

Plugins that need their own workflow can ship a React interface instead, as described in [ADR 0009](0009-let-plugins-ship-in-app-react-ui.md).

## Considered and left out

- **HTML, styles or scripts from the plugin in these pages.** Those belong in the separate, higher-trust interface with its own grant.
- **Serving icons through the interface bundle or action files.** An icon would then need approval for executable code or for an action.

## Consequences

Each new kind of field or layout needs a change in ocman and the protocol. Notices from other machines show text only, because their actions would run on the hub. Fields and limits are in [the contribution guide](../features/plugin-contributions.md) and [the protocol reference](../../sdk/protocol/README.md).
