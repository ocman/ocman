# Connect chat threads to sessions

Users want to start and continue a session from a chat thread, starting with Slack. Ocman should not contain Slack code, and a reply must not be lost or posted twice because a process restarted.

## Decision

`conversation.v1` is the smallest contract a chat plugin needs. The plugin sends normalized messages. Ocman runs a session per thread and hands completed replies back. Everything specific to Slack stays in its plugin.

- **A thread maps to one session,** and the mapping survives restarts.
- **Work stays in one approved project on one machine.** The user picks the project in the plugin's settings. Conversations cannot be hub-wide, because two machines sharing one chat app would compete for its messages.
- **A message is admitted at most once.** Its event ID is reserved before any work starts. It then uses the normal session queue, so a message sent during a turn waits for it to end.
- **A reply is delivered at least once.** It goes into a durable outbox with a stable ID that the plugin uses to avoid duplicates. Replies in one thread stay in order, and one that keeps failing blocks only its own thread until the user retries or discards it.
- **Notices carry no content.** When a session needs a decision, the thread gets a fixed sentence and a link. The decision itself is made in ocman.

## Considered and left out

- **Replying directly when a turn ends.** A crash at that moment would lose the reply.
- **Receiving Slack events through a webhook or relay.** Socket Mode connects outward, so the machine needs no public address.
- **Reading channel history.** The plugin only needs messages addressed to it.

## Consequences

The plugin must recognize a repeated operation ID and must not blindly repeat a post whose result is unknown. Links in notices need a public ocman address to work from another device. Setup is in [Slack](../features/slack.md), and the contract is in [the protocol reference](../../sdk/protocol/README.md).
