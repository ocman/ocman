---
title: GitHub Copilot
weight: 6
---

Start GitHub Copilot sessions in ocman, and browse the ones from your Copilot CLI next to your other conversations.

## Setup

1. Install [GitHub Copilot CLI](https://docs.github.com/copilot/how-tos/copilot-cli) 1.0.81 or newer and tmux on the machine that will run your sessions.
2. Run `copilot login` on that machine. The connection check verifies the version of `copilot` and that `tmux` is on your path, but it does not check your login.
3. Open **Settings → Platform connections** and add GitHub Copilot.
4. Choose GitHub Copilot in the composer and start a conversation.

Ocman uses your own Copilot settings and sign-in, so you can add one Copilot connection per machine. The one exception is automatic updates: Copilot does not update itself when ocman runs it. Run `copilot update` to update it.

If you change `COPILOT_HOME`, set it to an absolute path in ocman's environment too and restart ocman. A connection keeps the home it was added with, so remove it in **Settings → Platform connections** and add it again. Do the same if the connection doesn't start because its home is a link that now leads to another directory.

Ocman adds its [bundled skills](../features/mcp.md#bundled-skills), whose names start with `ocman-`, to the `skills` directory of your Copilot home (`COPILOT_HOME` or `~/.copilot`). Sessions in the Copilot CLI can also see these skills. Ocman updates or removes only unmodified copies that it installed.

## Continue a session from the Copilot CLI

Sessions you started in the Copilot CLI appear in ocman. To continue one, close it in the CLI and send a message in ocman. Opening the conversation in ocman changes nothing until you send. Other agents and routines cannot message the session before you do.

The session runs in the directory where you last used it. If that directory no longer exists, ocman refuses the message and says so.

You can go back to the CLI after any turn. Ocman imports what you do there once you close the session again.

## Why is my message refused?

If a session is open in the Copilot CLI, ocman does not send your message. Copilot itself would let both write to the session and mix the two conversations. Close the session in the CLI and try again. Don't open a session in the CLI while a turn is running in ocman.

A new session that never got a message is lost when ocman's Copilot process stops, or after 12 hours. If you leave many new sessions without a message, ocman gives up the oldest one earlier. Start a new one.

## Side questions

[Side questions](../features/side-questions.md) need GitHub Copilot CLI 1.0.115 or newer. With an older one ocman still offers `/btw`, but refuses the question. Ocman asks them in a separate Copilot session without tools or hooks, and has Copilot delete that session afterwards. You may briefly see it in the Copilot CLI. The MCP servers from your settings start for a moment, but the answer can't use them.

## What is not shown?

- **The answer of a turn you stop.** Copilot does not save an unfinished answer, so it disappears when the turn ends.
- **The output of Copilot's own commands.** The result of a command such as `/usage` or `/compact` is visible only while the turn runs.
- **What a subagent does.** You see the task and its result, but not the steps in between.
- **Tokens and cost.** Ocman shows how full the context is, but not what a turn used.

## How do I choose a reasoning level?

Pick a model that offers levels, then the level. A session keeps its level until you pick another one.

Ocman opens a Copilot session without a prompt to list the models, which starts the MCP servers from your settings for a moment. It sends no prompt. To see models of a new sign-in or plan, check the connection again in **Settings → Platform connections**.
