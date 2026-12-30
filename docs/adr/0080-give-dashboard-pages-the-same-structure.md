# Give dashboard pages the same structure

Pages were built at different times and each handled loading, errors, filters and dialogs in its own way.

## Decision

All pages follow the same guidelines and use shared components.

- **One purpose per page.** A page or tab has one main list or workspace.
- **An error never looks like an empty list.** Loading, failure, "nothing yet" and "nothing matches" each have their own state. A failed refresh keeps the content that was already there.
- **The address holds the view.** Search, filters, tabs and the selected item are in the URL, so reload, Back and shared links work. Drafts and secrets are not.
- **Shared dialogs and drawers.** Dialogs name the item and the consequence. For a destructive action, Cancel has the focus. Editors warn before unsaved changes are lost.
- **Phones get their own layout.** Lists become stacked rows and the main action stays visible.
- **Everything works with a keyboard,** and colour is never the only sign of a status.
- **Colours and fonts come from fixed tokens.** A token that does not exist fails silently in the browser, so tests and lint check them.
- **No rounded corners or borders,** unless the user asks for them.

## Consequences

Existing pages are being adapted step by step, so some do not follow the guidelines yet. Progress is in [spec/page-ux-consistency](../../spec/page-ux-consistency/README.md). The guidelines are in [.agents/page-design.md](../../.agents/page-design.md) and the component rules in [.agents/frontend.md](../../.agents/frontend.md).
