# Register dashboard features in one list

A feature page needs a route, a title, a place in the navigation and sometimes a group of settings. These used to be listed by hand in four different files.

## Decision

Each dashboard feature is one entry in the list under `frontend/src/features`. The application, navigation, header and settings page read that list.

- **The list is fixed when the frontend is built.** Its order is the order on the screen.
- **Pages load when they are opened,** so the list itself stays small.
- **A settings group chooses how it behaves** when the user switches to another group: it stays in place to keep unsaved edits, or loads again each time.
- **Core pages are not in it.** Sessions, projects, analytics and the Inbox stay in the core files.
- **Plugins share one entry.** Their pages come from what the user approved ([ADR 0036](0036-render-plugin-pages-and-notices-in-ocman.md)).

## Consequences

Adding a feature page changes one place. The matching structure in the backend is described in [ADR 0059](0059-build-features-as-modules-with-their-own-tables.md). The rules for contributors are in [.agents/frontend.md](../../.agents/frontend.md#feature-registration).
