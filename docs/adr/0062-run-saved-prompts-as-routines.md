# Run saved prompts as routines

Some work repeats: a daily check, or a review of every new pull request. Ocman first had workflows for this, with several steps, dependencies, approvals and branches.

## Decision

A routine is one saved prompt that ocman sends to an agent session. This is simpler and more useful than workflows. An agent can carry out several steps itself when the work needs them.

- **Three ways to start:** by hand, on a schedule or from a webhook ([ADR 0029](0029-receive-webhooks-through-an-encrypted-relay.md)).
- **It runs in a normal session.** Each run gets a new session by default. It can also continue the routine's earlier session or one the user selects. A new session can have its own worktree.
- **A run ends when its session settles.** The result is success, failure or interrupted.
- **Problems go to the Inbox.** Successful runs do so only if the user asks for it.
- **A run keeps the settings it started with.** Later edits apply to later runs.
- **A restart does not start a run twice.** If ocman stopped before it saved which session belongs to a run, that run fails. A one-time delay that passed while ocman was off expires instead of running late.
- **Cleanup is optional and careful.** Ocman removes a worktree only after success, and never by force.
- **History stays** after a routine is deleted.

## Considered and left out

- **Workflows with steps, dependencies and approvals.** This was the earlier design. If it is needed again, a plugin can provide it.

## Consequences

Ocman does not enforce an order of steps or an approval between them; that depends on the prompt and the agent. Old workflows could not be converted, because a single prompt cannot express their steps and branches. Their data was removed from the database after a backup. Usage is described in [Routines](../features/routines.md).
