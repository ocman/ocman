# Keep conversation history on the owning machine

Each platform stores conversations in its own way, and may move, compress or delete them. Ocman needs them for browsing, search and analytics, also when the platform is not running or has been turned off.

## Decision

Each machine imports the history of its own platforms into one ocman database, `state_conv.db`. Browsing, search and analytics read only that.

- **By default the file sits beside `state.db`.** Development runs from the main checkout use this default, and so the live databases. Runs from a linked worktree or a non-Git copy keep history in `state_conv.db` at that checkout's root and state in `.dev/state.db`. An explicit path overrides either location.
- **There is no second path.** Ocman does not fall back to a platform's files when something is missing, because two sources could give two answers. It repairs the import.
- **Import follows changes.** Platform events trigger it, and a background pass finds older sessions and anything that was missed.
- **A manual rename is stored at once.** An import can lag until a running turn ends, and the session list would show the old title until then. Ocman writes the title after the platform accepts the rename, and only if nothing was imported in the meantime. It then requests an import, which has the final say. Automatic titles wait for that import, because the platform may keep the user's own title.
- **Hooks write to a journal.** They add a line to a file and do not need ocman to be running. Ocman reads what arrived while it was away.
- **History can outlive its source.** When a platform deletes a conversation, ocman keeps its copy. Only an explicit purge removes it.
- **A missing session must be confirmed.** A failed or partial read of a source never counts as a deletion.
- **Unreadable Codex usage fails the import.** Codex keeps token usage only in its rollout file, which it compresses after a week. When neither the file nor its compressed copy exists, ocman imports the conversation without usage. When the file exists but cannot be read, ocman keeps what it stored earlier and retries, because importing would replace known usage with zeros. New messages in that conversation wait until the file is readable. Session status does not need usage, so it is read without it.
- **Raw input is temporary.** The original data used to repeat an import is kept for 30 days and captured at most every five minutes per session. Normal reading never needs it.
- **Routine retention logs at debug level.** Successful raw history cleanup, tool detail archival and change outbox pruning log at debug level when they remove or archive data. Retention failures log at warning level.
- **Only repeated drift is a warning.** Drift is content that changed while the source kept the same version. A verification pass has already repaired it, so a single case needs no action. Each drifted session logs at debug level, and a pass that found any logs one summary at info level with counts and a few example session IDs, because info is the default level. A session that drifts again in the next pass with the same version points to a real bug, so the pass then logs one warning for all such sessions. Ocman remembers only the last completed pass, also across restarts. An interrupted pass, or one with failed or deferred sessions, keeps that memory and what it found so far, and reports at most once, after its completion is stored. A crash between storing and logging loses that one report, but not the memory, so drift that repeats in the next pass still warns. A session whose version hint was lost to a failed or deferred read can no longer be judged, and does not count as drifted if its content changed.
- **The hub does not copy history.** A remote's conversations stay in the remote's database.

## Considered and left out

- **A warning for every drifted session.** A harmless rename of the plugin data folders produced 447 warnings in one pass, for content that was already repaired.
- **Storing the drift report and replaying it at startup.** It would close that gap, but a crash just after logging would then repeat the same summary. A duplicate is worse than a rare missing line, and it needs extra stored state and startup logic.
- **Saving the raw input on every change.** The cost of a long session grew with its whole transcript each time.

## Consequences

Conversations take disk space twice, and new messages in stored history can lag slightly behind the live stream. The stream covers that gap ([ADR 0024](0024-stream-conversations-through-an-ocman-event-model.md)). A user who deletes a conversation in the platform's own tool still has it in ocman. Details are in [Conversation history](../other/architecture-history.md).
