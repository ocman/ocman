---
title: Grok
weight: 5
---

Browse your Grok CLI sessions in ocman next to your other conversations. They are read-only: start and continue them in the Grok CLI.

## Setup

1. Install the [Grok CLI](https://docs.grok.com/build/overview) on the machine that has your sessions.
2. Run `grok login` on that machine. The connection check verifies that `grok` is on your path, but it does not check your login.
3. Open **Settings → Platform connections** and add Grok.

Ocman uses your own Grok settings and sign-in, so you can add one Grok connection per machine.

## Why is a recent conversation missing or out of date?

Grok lets only one program open a session at a time. While a session is open in the Grok CLI, ocman waits and updates it after you close it there.

## Why do my MCP servers start?

Grok starts the MCP servers from your settings whenever it opens a session, including when ocman reads one. Ocman closes the session again as soon as it has been read.
