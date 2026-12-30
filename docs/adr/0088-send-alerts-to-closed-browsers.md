# Send alerts to closed browsers

A session can finish or need an answer while the ocman page is closed or the user is on another device.

## Decision

Ocman's backend sends alerts with Web Push, the browser's own notification service. The user turns this on for each device.

- **No extra app or service is needed.** Ocman uses its own keys and needs no Firebase account or public address.
- **Alerts contain little.** They have the session title, a status, the project name and a link, and never the transcript, a command or permission details.
- **Only news is sent.** What already existed when the first device subscribed gives no alert. Before each attempt, ocman checks that the session still needs attention.
- **The AI judge goes first.** A permission request gives an alert only if it is left for the user.
- **Routines and plugins' own sessions are quiet,** as are archived sessions.
- **The app icon shows a mark, not a number,** because browsers and systems show numbers differently. The user chooses what sets it.
- **Alerts are quiet while the user is using ocman.**

## Consequences

Browsers require HTTPS or a local address, and an iPhone or iPad needs the app on its home screen. Delivery depends on the browser's service and the system's settings, and an old alert can stay visible until ocman opens. Usage is described in [Notifications](../features/notifications.md).
