# Continue on another model at a usage limit

When a provider's usage limit is reached, a session stops until the limit resets, even if the user has another model that could continue.

## Decision

A project can have an ordered list of models. When a provider runs out, ocman pauses the use of that provider and continues the session on the next usable model in the list.

- **The list is the instruction.** The replacement also applies when the user picked the limited model in the composer. The user can turn switching off and keep the list.
- **An agent's explicit choice is kept.** For the first message of a session started through MCP, a named model never silently becomes another one.
- **Only usage limits count.** A failed login or a conversation that is too long is ignored, because another model does not solve it.
- **The switch ends.** Each failure pauses that provider for at least a few minutes, so ocman tries each model at most once. If none is left, it says so and shows when the first one recovers.
- **Pauses are kept in memory.** After a restart, ocman may need one failed request to learn about a limit again.
- **The next model is told to inspect the files first.** The failed turn may already have changed some, and those changes stay.

## Considered and left out

- **Undoing the failed turn and sending the message again.**
- **Asking the user before each switch.**
- **A separate model list for each session.**
- **Switching in advance, based on the percentage used.**

These were rejected in the [design](../../spec/project-settings/architecture.md), which also dropped an earlier version with more stored state.

## Consequences

A conversation can contain answers from different models. Each answer records its model. A list only helps with models that run on the session's own platform.
