---
title: Kiro
weight: 5
---

Start Kiro sessions in ocman, and browse the ones from your Kiro CLI next to your other conversations.

## Setup

1. Install the [Kiro CLI](https://kiro.dev/docs/cli/) 3 or later and tmux on the machine that will run your sessions.
2. Run `kiro-cli login` on that machine. The connection check verifies that `tmux` is on your path and that `kiro-cli` is version 3 or later, but it does not check your login. Ocman reports a missing login when it reads your sessions or starts one.
3. Open **Settings → Platform connections** and add Kiro.
4. Choose Kiro in the composer and start a conversation.

Ocman uses your own Kiro settings and sign-in, so you can add one Kiro connection per machine.

Ocman adds its [bundled skills](../features/mcp.md#bundled-skills), whose names start with `ocman-`, to the `skills` directory of your Kiro home (`KIRO_HOME` or `~/.kiro`). Sessions in the Kiro CLI can also see these skills. Ocman updates or removes only unmodified copies that it installed.

## Continue a session from the Kiro CLI

Sessions you started in the Kiro CLI appear in ocman. To continue one, close it in the CLI and send a message in ocman. Opening the conversation in ocman changes nothing until you send. Other agents and routines cannot message the session before you do.

The session runs in the directory where you started it. If that directory no longer exists, ocman refuses the message and says so.

You can go back to the CLI after any turn. Ocman imports what you do there.

Ocman does not show sessions from Kiro's older V2 engine or sessions that run in Kiro's cloud.

## Why did my message fail because the session is open elsewhere?

Only the program that opened a Kiro session first can send messages to it. Close the session in the other Kiro program, then send your message again. Ocman can still show the conversation while it is open there, and closes a session itself after every turn.

## Why does the connection not start after I changed `KIRO_HOME`?

The connection belongs to the Kiro home it was added for. Set `KIRO_HOME` back to that directory in ocman's environment and restart ocman, or remove the connection and add Kiro again to use the new home.

## Why does Kiro not ask for permission?

Your own Kiro settings decide when Kiro asks, including the rules in `settings/permissions.yaml` in your Kiro home (`KIRO_HOME` or `~/.kiro`). If they allow a tool, ocman has nothing to show.

## Can I choose a reasoning level or a Kiro mode?

No. Ocman lets you choose the model. Kiro uses its own settings for the reasoning effort and its default mode.

## Why did Kiro update itself?

Kiro can update itself when it starts, also when ocman starts it, and it can convert agent files from an older version. To stop the updates, turn on `app.disableAutoupdates` in your Kiro settings.
