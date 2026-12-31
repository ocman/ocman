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

## Share one with the main agent

Choose **Use in main thread** on a card, or type its name with an `@`, such as
`@btw-1`, in a normal message. The composer then says **Shares btw-1 with the
main agent**. The plain word "btw" never shares anything.

When the message is sent, Ocman adds the whole side question to it as quoted
text: every answered question and reply. Long text is shortened, and when it is
still too much, the replies after the first question are left out, oldest first.
A message can
share up to ten. In the conversation the message shows `@btw-1` as a chip. Open
the chip to see exactly what the main agent received.

**Use in main thread** needs a normal message. If you are writing a command or
another side question, send or clear that first.

The card then says **Shared with the main agent**. If you continue the side
question afterwards, **Shared up to here** marks what the main agent has. Share
it again to pass on the rest.

- Only messages you write in the composer can share a side question. The same
  text in a message from a pull request, a webhook or another agent stays plain
  text, and so does a name inside a link. Right after a link, a name isn't always
  recognized: check that the composer says **Shares btw-1 with the main agent**,
  or put a space before the name.
- A queued message is filled in when it is sent. If its side question is still
  being answered, the message waits for the answer.
- If a side question doesn't exist, failed, or is still being answered, a message
  sent directly isn't sent, and you see why. A queued message stays in the
  queue with the reason.
- Side questions can't be shared in a slash command that prompts the agent.
- Sharing also works on platforms where you can't ask new side questions.

## Continue one as a session

When a side question turns into work, choose **Continue as session**. Ocman
opens a normal session in the same directory, on the same machine, platform and
model. Its first message holds the side question and a shortened copy of the main
conversation, and asks the agent to sum up where you are and wait for your next
message. It has its usual tools and permissions.

The main conversation carries on unchanged, and so does the side question. After
five replies, the card suggests this. On a phone the action is under **More**.

## Where it works

| Platform | Side questions |
| --- | --- |
| OpenCode | Yes, with OpenCode 2 or later, if it confirms that every tool is off |
| Claude Code | Yes |
| GitHub Copilot | Yes, with GitHub Copilot CLI 1.0.115 or later. Ocman refuses the question with an older one |
| Codex, Antigravity, Grok, Junie, Kiro | No. Ocman knows no way to switch off every tool there. |

`/btw` is hidden where it isn't available, and Ocman refuses it if you type it
anyway. After you switch a conversation to such a platform, you can still read,
share and continue earlier side questions.

For a session on another machine, the question is answered and stored there. The
machine must be connected and run a version of Ocman with side questions.

Side questions count toward usage and cost. They aren't included in exports,
printouts, shared conversations, or the brief that a new platform receives after a
switch, unless you shared them with the main agent.
