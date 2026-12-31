# Keep conversation history on the owning machine

Each platform stores conversations in its own way, and may move, compress or delete them. Ocman needs them for browsing, search and analytics, also when the platform is not running or has been turned off.

## Decision

Each machine imports the history of its own platforms into one ocman database, `state_conv.db`. Browsing, search and analytics read only that.

- **There is no second path.** Ocman does not fall back to a platform's files when something is missing, because two sources could give two answers. It repairs the import.
- **Import follows changes.** Platform events trigger it, and a background pass finds older sessions and anything that was missed.
- **Hooks write to a journal.** They add a line to a file and do not need ocman to be running. Ocman reads what arrived while it was away.
- **History can outlive its source.** When a platform deletes a conversation, ocman keeps its copy. Only an explicit purge removes it.
- **A missing session must be confirmed.** A failed or partial read of a source never counts as a deletion.
- **Raw input is temporary.** The original data used to repeat an import is kept for 30 days and captured at most every five minutes per session. Normal reading never needs it.
- **Routine retention logs at debug level.** Successful raw history cleanup, tool detail archival and change outbox pruning log at debug level when they remove or archive data. Retention failures log at warning level.
- **The hub does not copy history.** A remote's conversations stay in the remote's database.

## Considered and left out

- **Saving the raw input on every change.** The cost of a long session grew with its whole transcript each time.

## Consequences

Conversations take disk space twice, and new messages in stored history can lag slightly behind the live stream. The stream covers that gap ([ADR 0024](0024-stream-conversations-through-an-ocman-event-model.md)). A user who deletes a conversation in the platform's own tool still has it in ocman. Details are in [Conversation history](../other/architecture-history.md).
