# Answer side questions without tools

While an agent works, the user may want to ask something about the conversation. Sending that as a message interrupts the work and stays in the agent's context.

## Decision

`/btw` answers a question from a copy of the conversation, in a separate helper run. The main agent sees neither the question nor the answer.

- **The helper has no tools, and the platform must enforce that.** An instruction in the prompt is not enforcement. Ocman discards an answer if it cannot confirm that tools were off. Codex and Antigravity cannot turn every tool off, and Grok, Junie and Kiro have no known way to. Side questions are not available on these platforms. GitHub Copilot can since version 1.0.115; ocman refuses side questions with an older one.
- **It does not touch the session.** It uses neither the send path nor the queue, and does not wait for the running turn.
- **The conversation is passed on as quoted data,** never as instructions.
- **Sharing is a deliberate act.** The user can include a side question in a normal message by its name, and can see exactly what is sent. The same text in a message from a webhook or another agent shares nothing.
- **It stays out of other copies.** Exports, shared links and the summary for a new platform leave it out, unless it was shared with the main agent.
- **It can become real work.** Continuing it as a session starts an ordinary session with the usual tools and permissions.

## Considered and left out

- **Asking the helper not to use tools.** A model can ignore that.
- **Passing `/btw` on to the platform where it is not supported.** The question would reach the main agent, which is what the user wanted to avoid.

## Consequences

An answer knows only what is in the conversation, and long ones are shortened. Side questions cost tokens and count toward usage. Limits are in [Side questions](../features/side-questions.md).
