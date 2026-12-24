---
title: Side questions
weight: 7
---

Type `/btw` and a question to ask something about the current conversation
without interrupting it. It works while the agent is busy. The answer appears as
a card in the conversation, and the main agent never sees the question or the
answer.

While you type `/btw`, the composer turns teal with a dashed border and says
**Side question. The main agent won't see this**. The send button becomes **Ask**.

## What a side question can and can't do

The answer comes from the conversation so far, including output the agent is
still producing, and from your recent side questions. It uses the same platform,
connection and model as the conversation.

It has no tools. It can't read files, run commands or change anything, even if
the conversation has standing permissions. Ocman discards an answer when it
can't confirm that tools were off.

Long conversations are shortened: the original request and the most recent
messages are kept. Tool output is shortened too.

## Follow up on an answer

Each side question gets a name, such as `btw-1`. Names are numbered per
conversation, stay the same after a reload, and survive switching platforms.

- **Reply** continues that side question in its card. Press Enter to send and
  Shift+Enter for a new line. Esc closes the box and keeps what you typed. Your
  message to the main agent is left alone.
- `/btw @btw-1 …` in the composer does the same.
- **Stop** ends an answer that is still being written. It doesn't stop the main
  agent.
- **Retry** asks again after a failure, for example when Ocman restarted before
  the answer arrived.
- **Dismiss** folds the card to one line. **Show** brings it back.

A card stays where you asked the question, not where the answer arrived.

You can have eight unanswered side questions per conversation, and 32 on one
machine. A conversation shows its 200 most recently used side questions, or fewer
when their text is very long.

## Where it works

| Platform | Side questions |
| --- | --- |
| OpenCode | Yes, with OpenCode 2 or later, if it confirms that every tool is off |
| Claude Code | Yes |
| Codex, Antigravity | No. These platforms have no way to switch off every tool. |

`/btw` is hidden where it isn't available, and Ocman refuses it if you type it
anyway. After you switch a conversation to
such a platform, earlier side questions stay readable.

For a session on another machine, the question is answered and stored there. The
machine must be connected and run a version of Ocman with side questions.

Side questions count toward usage and cost. They aren't included in exports, printouts,
shared conversations, or the brief that a new platform receives after a switch.
