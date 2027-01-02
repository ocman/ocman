# Let plugins manage their own project sessions

Factory was built into ocman as an opt-in feature. We wanted it, and orchestrators like it, to run as external plugins. `session.v1` could not carry that work: a project run used the project's own checkout, took its permissions from a profile the user had already created by name, and gave the plugin nothing between the prompt and the completed turn.

Session 1.10 adds three generic things, with no knowledge of Factory:

- **Worktree runs.** A project run may name a branch, a base ref and whether the branch must be new. The host still chooses the path, reuses the branch's existing worktree and rolls back a failed creation, so a plugin still never names a directory.
- **Per-run permission rules.** A project run may pin its own ordered rules instead of a named profile. Private workspace runs keep their fixed policy and refuse both options.
- **Run control.** `status`, `abort` and `respond` address a run by the operation ID of its `run` call. The host resolves that ID through the plugin's own durable receipt, so no session ID is ever accepted as authority.

Each has its own grant: `session.worktree`, `session.rules`, `session.control` and `session.permissions`. Approving one does not imply another. The one dependency is that `session.permissions` also requires `session.control`, because prompts are read and answered through run control. Approving `session.rules` is a real decision: the plugin can then allow tools that would otherwise ask.

Prompts used to stay entirely inside ocman. With `session.permissions` a plugin can read the pending permission prompts of its own runs and answer them with `once` or `reject`. Ocman records those answers as the plugin's, not the user's. Standing approvals stay with the user, and questions are reported only as "needs the user". Without that grant, `status` says that a prompt is waiting but not what it asks.

## Follow-ups and read-only sources

Two earlier additions follow the same rule that the host, not the plugin, fixes what a session may do:

- **Follow-ups.** `send` continues a plugin's own session after its latest completed turn, with the same model, agent, directory and rules. Starting another session would lose that context. Each completed turn accepts one follow-up, and an uncertain one is never sent again.
- **Read-only sources.** With `session.source`, a plugin can prepare files in its private workspace and start a session that can only read them. The host denies everything else, and a permission profile cannot change that. This allows more material than fits in one prompt without giving access to a project.

## Finding completions ocman missed

A completed turn is normally recorded when its session goes idle. A sweep every five minutes finds the turns whose idle edge was missed, for example because they ended while ocman was down. It must find them in every session a plugin ever started, including old ones, sessions that never completed a turn, switched conversations and history that is imported later.

Checking a session reads its lifecycle and often its transcript. Installations have thousands of linked sessions, almost all finished, so the sweep does not check them one by one. Each session has a stored version: its active execution, the revision of its stored history and its recorded failures. After a check, ocman stores the version it read beforehand and whether the check proved that nothing is owed. The sweep reads all versions in a few queries and checks:

- **Always:** sessions linked or given a receipt in the last 24 hours, sessions whose version changed since their last check, and for up to three sweeps those whose last check did not finish. For a session with a version that includes a check that still found a turn running, because the provider can report a stale status. A new version restarts those three.
- **After a start and every six hours:** every other session that is not proven.
- **When the versions cannot be read:** every session, because the sweep cannot tell which ones changed.

A check proves nothing while a turn is running, while its history trails, when the newest stored activity is less than 24 hours old, or when it fails. Sessions without one local stored history, such as those on another machine, have no version and stay on the full check. The result is kept in `state.db`, so a restart does not repeat the proof.

A turn that ended while ocman was down becomes visible to the sweep through its import. When that import lands after the sweep that follows a start, it changes the version, so the next sweep checks the session and records the turn for delivery once the provider reports it ended. A session without a version has no such signal. Unless one of the other rules for every sweep applies, it waits for the six-hourly sweep.

## Considered and left out

- **Deciding from receipts alone.** A session whose last turn was stopped has no receipt, and looks the same as one that is owed a completion. Those sessions would still need their transcript read on every full sweep.

- **Forge access.** A plugin that needs to look up pull requests can use `gh`, `tea` or its own credentials, as PR review does. Brokering forge clients would add a second credential path for no new ability.
- **Inbox entries and cards inside conversations.** Plugins have their own page, a navigation badge and notices. We can add extension points later if those prove insufficient.
- **Git operations.** `status` reports the checkout directory, and a native plugin can run git there itself.

## Consequences

A plugin can now drive unattended coding sessions in registered projects. The grants are the boundary, and rules remain tool policy, not a sandbox. Ocman keeps ownership of session creation, worktree paths, queueing and completion delivery. The built-in Factory has since been removed, and Factory runs as an external plugin on this contract; see [ADR 0032](0032-run-factory-as-an-external-plugin.md).
