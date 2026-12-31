# Queue follow-up messages on the server

A user often thinks of the next step while the agent is still working. Sometimes the running turn should hear it at once, and sometimes it should wait until the turn ends.

## Decision

The user chooses. Enter sends immediately, also during a turn. Ctrl or Cmd with Enter puts the message in the session's queue.

- **Ocman never decides from a guessed status.** The status can be out of date, so it does not turn a send into a queued message or the other way around.
- **The queue lives on the server,** so every browser shows the same list, and it survives a restart or a change of device. An in-process backend reload keeps pending delivery receipts until the queue can persist them.
- **One message is sent each time a turn ends.** A check every minute catches turn endings that were missed.
- **A platform's own queue is used where it has one,** unless ocman is already holding messages for that session, so their order is kept. Messages queued by agents always use ocman's queue, because only that records who queued them. An agent can cancel only its own.
- **The interface shows what the server has.** Queued messages appear in a list under the composer and not as messages in the conversation.

## Considered and left out

- **Showing a queued message inside the conversation.** It looked as if it had already been sent.
- **Adding it to the list before the server confirms.** The list could then show something that was never queued.

## Consequences

Detecting the end of a turn has to be reliable, because the queue depends on it. A message that keeps failing is set aside with a reason so that it does not block the session silently.
