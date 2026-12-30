# Stream conversations through an ocman event model

The browser used to parse OpenCode's first event format, and every other source was translated into it. Platform quirks reached the frontend, and a reconnecting browser could not tell exactly what it had missed.

## Decision

Ocman defines its own versioned conversation events. `convstream.Hub`, on the machine that serves the browser, merges a platform's live events with stored history and serves every reader.

- **Every event has a cursor,** `epoch:seq`. A reader reconnects from its last cursor and replays what it missed from a bounded log. If the log no longer reaches that far, it reloads the conversation.
- **Events say how long they matter.** `durable` events match stored history, `live` events describe current state such as status and prompts, and `ephemeral` events are text deltas. A delta carries its character offset, so replaying it is harmless.
- **Streaming never waits for storage.** Live text goes straight to readers while ingestion commits it separately.
- **The message format is the one ocman already uses** in its API and history, not a second schema.
- **Status is settled in one place,** on the owner. The browser does not guess whether a finished turn failed.
- **A slow reader is disconnected, never waited for.** It then reconnects from its cursor.
- **A remote still sends the older format.** The owner forwards its live frames in OpenCode's first event format, and the hub converts them. The cursor and replay log of a remote conversation therefore live on the hub, not on the owner.

## Considered and left out

- **Keeping OpenCode's format as the common one.** Its quirks would stay in the frontend, and it is not ocman's to version.
- **Streaming only what is already stored.** Every token would wait for a database write.

## Consequences

Every platform needs a mapping to these events, and between machines the older format remains the contract. The browser applies the events through the reducer in [ADR 0010](0010-fold-live-session-state-through-pure-reducers.md). The full design is in [spec/conversation-events](../../spec/conversation-events/design.md).
