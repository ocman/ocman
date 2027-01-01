# Run Claude Code under a supervisor

Claude Code is a command-line program, not a server. Ocman should drive it with the user's own installation and subscription. A running turn or a waiting permission prompt should not be lost because ocman restarts.

## Decision

A small supervisor process owns the `claude` programs of one repository, including its worktrees. It runs in tmux, apart from ocman, and offers the backend protocol on a local socket.

- **Turns outlive ocman.** After a restart, ocman reconnects and receives the events it missed.
- **Events are kept in memory only.** They cover an ocman restart. If the supervisor itself dies, its Claude processes and prompts are gone too, so there would be nothing to continue from. Claude's own transcript is the lasting record.
- **Ocman speaks the CLI's streaming protocol directly,** through pipes. It follows a fixed version of Anthropic's Agent SDK and keeps Claude Code's own system prompt and the user's settings.
- **The CLI keeps the login.** Ocman never uses its bare mode, which does not read subscription credentials.
- **Ocman decides what the CLI asks.** Permission rules, automatic approval and the user answer each request. Rules in the user's own Claude settings are applied by the CLI first. Ocman writes nothing to those settings.
- **An update never interrupts a turn.** A supervisor that no longer fits, because its protocol or launch configuration changed, takes no new turns and is replaced when it is idle.
- **An ocman update reaches running supervisors.** This holds for every platform that has one. A supervisor from an earlier build is replaced the first time it is idle, so a fix cannot stay unused for days behind a surviving process. Until then it keeps taking turns, because every update would otherwise refuse work. Schedules, background tasks and finished turns ocman has not read yet count as not idle. Ocman keeps trying while it waits, and a turn that reaches a supervisor being replaced, before it is dispatched, is sent to its successor. A supervisor too old to answer that safely is left running until it is restarted.
- **The number of Claude processes is limited per machine.** Idle ones stop and resume with the next message. Helpers, such as the approval judge, have their own limit so that long work does not delay them.

## Considered and left out

- **A Node process with the Agent SDK.** Ocman implements the protocol itself and needs no second runtime.
- **Typing into Claude's terminal screen.** Echo and line limits corrupt the message stream.
- **Saving events to disk.** An earlier version did. Every event waited for the disk, and nothing ever read the file.

## Consequences

Ocman must follow changes in the CLI's protocol and supports a known range of versions. Sessions started in a terminal are read from their transcripts and give less precise status. The shared protocol is covered by [ADR 0022](0022-adapt-platforms-behind-one-interface.md), and use and limits by [Claude Code](../platforms/claude-code.md).
