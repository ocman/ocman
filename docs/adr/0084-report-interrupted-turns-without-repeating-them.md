# Report interrupted turns without repeating them

When the OpenCode server is replaced or stops, unfinished turns end. All projects on a machine share that server, so several sessions can stop at once. The user needs to know which ones and why.

## Decision

Ocman records which turns were cut off, shows a notice in those sessions, and leaves the next step to the user.

- **Ocman never repeats an interrupted message by itself.** The user sends a follow-up to continue.
- **It prepares before it stops the server.** It saves which turns are running, and shows the notices only once the server has really stopped.
- **A failed stop changes nothing.** The old server stays in use.
- **A slow answer is not a stopped server.** A timeout fails that request and does not restart the server.
- **An unexpected stop is found later.** The notice then appears when the session is opened.
- **When it is unclear whether a turn was running, ocman does not guess.** It reads again, and stops the replacement if the state keeps changing.
- **Notices are saved,** so they remain after a refresh or restart.

## Consequences

Work continues only after the user acts, also when nobody is watching. The files that the interrupted turn changed stay as they are. More is explained in the [FAQ](../faq/_index.md#why-did-several-sessions-stop-together).
