---
title: Grok
weight: 5
---

Start Grok sessions in ocman, and browse the ones from your Grok CLI next to your other conversations.

## Setup

1. Install the [Grok CLI](https://docs.grok.com/build/overview) and tmux on the machine that will run your sessions.
2. Run `grok login` on that machine. The connection check verifies that `grok` and `tmux` are on your path, but it does not check your login.
3. Open **Settings → Platform connections** and add Grok.
4. Choose Grok in the composer and start a conversation.

Ocman uses your own Grok settings and sign-in, so you can add one Grok connection per machine. The one exception is automatic updates: Grok does not update itself when ocman runs sessions, reads history or lists models.

Ocman adds its [bundled skills](../features/mcp.md#bundled-skills), whose names start with `ocman-`, to the `skills` directory of your Grok home (`GROK_HOME` or `~/.grok`). Sessions in the Grok CLI can also see these skills. Ocman updates or removes only unmodified copies that it installed.

## Continue a session from the Grok CLI

Sessions you started in the Grok CLI appear in ocman. To continue one, close it in the CLI and send a message in ocman. Opening the conversation in ocman changes nothing until you send. Other agents and routines cannot message the session before you do.

The session runs in the directory where you started it. If that directory no longer exists, ocman refuses the message and says so.

You can go back to the CLI after any turn. Ocman imports what you do there once you close the session again.

## Why does Grok not ask for permission?

Your own Grok settings decide when Grok asks. If they approve tools automatically, ocman has nothing to show. Grok also reads Claude Code's settings: `"defaultMode": "auto"` in `~/.claude/settings.json` stops Grok from asking too.

If you reject a request, Grok ends the turn.

## Why is a conversation out of date or refused?

Grok lets only one program open a session at a time. While a session is open in the Grok CLI, ocman refuses your message and updates the conversation after you close it there. After you quit Grok, it can take a few seconds before ocman can open the session. Ocman itself closes a session after every turn.

## Why did my background command stop?

A command that Grok leaves running in the background ends when ocman closes the session after the turn.

## Why did a turn fail with a usage limit?

Your Grok plan has a weekly limit. Ocman shows Grok's message, for example "Weekly usage limit reached. It resets in 7 days." You can still read your sessions, because reading does not use the limit.

## Why do my MCP servers start?

Grok starts the MCP servers from your settings whenever it opens a session, including when ocman reads one. Ocman closes the session again as soon as it has been read.
