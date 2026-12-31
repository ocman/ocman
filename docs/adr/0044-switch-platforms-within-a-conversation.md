# Switch platforms within a conversation

A user may want to continue a conversation with another platform or model. Starting a new session there means copying the context over by hand. Users should have the freedom to change without that work.

## Decision

Choosing another platform's model moves the conversation to that platform when the next message is sent. It stays one conversation, with the same URL, sidebar row and history.

- **Ocman passes the context on.** The new platform receives a summary built from the history, as quoted data. It keeps the first request and the most recent messages, within the size the platform accepts, and marks what was left out. Going back to an earlier platform adds only what happened since.
- **Nothing is stopped without asking.** If work is running or waiting, ocman lists it and the user confirms exactly that list. Queued messages and permission rules move along.
- **A queued switch waits** for running work and never stops it.
- **It fails closed.** If ocman cannot list the old work, or the new platform cannot hold the rules, the switch is refused before anything stops.
- **Stopping is not undone.** Ocman stops the confirmed work one item at a time. If one item cannot be stopped, the conversation stays on the old platform, but what was already stopped stays stopped. That is acceptable, because the user sees it happen.
- **The old platform receives nothing more.** Messages, pull request notices and plugin prompts go to the active one.
- **It stays on the same machine.**
- **The composer cost follows the conversation.** It sums available billed and estimated costs across platform sessions. Returning to a previous platform session counts that session once. Historical costs come from binding-scoped stored accounting on the owner, with the shared pricing table for retained local history. Older connected owners supply the same totals through their existing session summary. The active platform’s reported cost in its own units appears separately.

## Considered and left out

- **Starting a new session on the other platform.** The user would have to copy the context across, and the conversation would be split.

## Consequences

The new platform knows a summary, not everything the old one had in its context, and it does not receive raw tool output. Platform commands and shell input cannot carry the history. A conversation can consist of parts from several platforms, so reading its history has to join them. The session keeps its ocman ID ([ADR 0038](0038-give-sessions-ocman-owned-ids.md)). The full flow is in [the architecture guide](../other/architecture.md).
