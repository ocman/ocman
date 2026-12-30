# Let an AI judge approve permission requests

A session stops at every permission request until the user answers. Many of those requests are harmless, so the user is interrupted often for little benefit.

## Decision

When auto-approve is on, ocman asks an AI model whether a request is safe and approves it if so. The reason is user experience: the user sees fewer prompts and has to decide only the ones that matter.

- **Off by default.** The user can turn it on for all sessions and override that for each session.
- **The judge can approve, never reject.** Anything it does not find safe goes to the user, with its reason.
- **Doubt goes to the user.** So do an unreadable answer, a failed call and a missing judge.
- **It approves one request at a time,** never a lasting permission.
- **The user's rules go first** ([ADR 0054](0054-control-permissions-with-session-modes-and-rules.md)). The judge sees only requests that no rule has settled.
- **Dangerous requests always go to the user.** A fixed list covers requests such as `sudo`, forced deletes, force pushes, publishing a package and reading credential files. Neither the judge nor an allow rule, including YOLO mode, may approve them. The judge reads text that the agent wrote, so the agent could influence its answer. A false match costs one manual approval. Allow rules do not respect this yet; see the known bug below.
- **The judge only reads.** It gets the request, recent user messages and the user's own review instructions, and has no tools.
- **Safe answers are remembered** in memory, for the same session and exactly the same request. Subagents can use their parent's answers. A judge that weighs the conversation is asked every time.
- **The user can choose the model** or connect a separate review service.

Claude Code's own Auto mode is a separate control and stays independent of the judge.

## Consequences

The judge is a convenience, not a security boundary. It can be wrong or be misled, and the fixed list is a set of text patterns that a determined agent can avoid. Each review adds a model call, with its cost and a short wait. A remote uses its own settings unless a hub manages them ([ADR 0020](0020-let-a-hub-manage-auto-approve-settings-on-a-remote.md)).

**Known bug:** the list currently limits only the judge. Session rules are checked first, so YOLO mode or a matching allow rule approves a dangerous request without asking. OpenCode also applies allow rules itself, so ocman may never see the request there.

Usage is described in [Session permissions](../features/session-permissions.md#native-permissions-and-ocman-review) and the limits in [Security model](../configuration/_index.md#security-model--trust-boundary).
