# Group running and snoozed sessions in sidebar drawers

Archived, automated and snoozed sessions can still be running or matter later, but they are not the user's own active conversations. The session sidebar has to keep them within reach without mixing them into the main list.

## Decision

Muted, collapsible drawers sit below the main list: Background, Factory, Routines, Plugins and Snoozed. A drawer appears only when it has sessions, and its title shows how many.

- **One place per session.** A session in a drawer does not also appear in the main list. Snoozing wins over origin, and origin wins over archived state. Children follow the origin and archived state they inherit from their parent.
- **Running work.** Every drawer except Snoozed lists sessions that are busy or have background work. The selected session, pinned sessions and, when that filter is on, sessions with a pending prompt also stay in their drawer after they settle. Background keeps settled archived parents as context for their visible children.
- **Opening.** Drawers open independently. Navigating to a session opens its drawer and highlights the title. Archiving or snoozing the selected session does not open one, because that is not navigation.
- **Scrolling.** The drawers share one scroll area, limited to 45% of the sidebar height. An open drawer's title stays at the top of that area while its rows scroll, until the next drawer's title replaces it. The user can therefore always see which drawer the rows belong to and collapse it. The title has an opaque background, and the scroll area reserves its height so a row focused from the keyboard is not hidden behind it.

`frontend/src/pages/session-detail/useSidebarDrawers.ts` assigns sessions to drawers. `SidebarDrawers.tsx` and `SidebarDrawers.css` in the same folder render them.

## Consequences

The title's normal, hover and selected backgrounds must all stay opaque, or rows show through while scrolling. The reserved scroll space must match the title height.

[Snoozing](0082-snooze-sessions-until-a-chosen-time.md) and the [sidebar order](0011-order-the-sidebar-by-completed-turns.md) have their own records.
