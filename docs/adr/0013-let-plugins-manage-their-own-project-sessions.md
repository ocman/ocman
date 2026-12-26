# Let plugins manage their own project sessions

Factory is built into ocman as an opt-in feature. We want it, and orchestrators like it, to run as external plugins. `session.v1` could not carry that work: a project run used the project's own checkout, took its permissions from a profile the user had already created by name, and gave the plugin nothing between the prompt and the completed turn.

Session 1.10 adds three generic things, with no knowledge of Factory:

- **Worktree runs.** A project run may name a branch, a base ref and whether the branch must be new. The host still chooses the path, reuses the branch's existing worktree and rolls back a failed creation, so a plugin still never names a directory.
- **Per-run permission rules.** A project run may pin its own ordered rules instead of a named profile. Private workspace runs keep their fixed policy and refuse both options.
- **Run control.** `status`, `abort` and `respond` address a run by the operation ID of its `run` call. The host resolves that ID through the plugin's own durable receipt, so no session ID is ever accepted as authority.

Each has its own grant: `session.worktree`, `session.rules`, `session.control` and `session.permissions`. Approving one does not imply another. The one dependency is that `session.permissions` also requires `session.control`, because prompts are read and answered through run control. Approving `session.rules` is a real decision: the plugin can then allow tools that would otherwise ask.

Prompts used to stay entirely inside ocman. With `session.permissions` a plugin can read the pending permission prompts of its own runs and answer them with `once` or `reject`. Ocman records those answers as the plugin's, not the user's. Standing approvals stay with the user, and questions are reported only as "needs the user". Without that grant, `status` says that a prompt is waiting but not what it asks.

## Considered and left out

- **Forge access.** A plugin that needs to look up pull requests can use `gh`, `tea` or its own credentials, as PR review does. Brokering forge clients would add a second credential path for no new ability.
- **Inbox entries and cards inside conversations.** Plugins have their own page, a navigation badge and notices. We can add extension points later if those prove insufficient.
- **Git operations.** `status` reports the checkout directory, and a native plugin can run git there itself.

## Consequences

A plugin can now drive unattended coding sessions in registered projects. The grants are the boundary, and rules remain tool policy, not a sandbox. Ocman keeps ownership of session creation, worktree paths, queueing and completion delivery. Factory stays built in until an external plugin has completed real work on this contract.
