---
title: OpenCode
weight: 1
---

Ocman enables OpenCode by default. You can browse saved conversations and search their history even when the server is offline.

## Setup

1. Install [OpenCode](https://opencode.ai) on the machine where you want to run sessions. Check that `opencode --version` reports v2 or later.
2. Run `opencode` once to create its database. Install tmux if you want ocman to launch its own server.
3. Start ocman and create a session with OpenCode in the composer.

If the database is absent or has no OpenCode schema, ocman still opens its
dashboard and reports the problem in Settings → Platform connections. OpenCode actions remain
unavailable until you run OpenCode once and restart ocman.

## Which sessions can I control?

Ocman uses OpenCode's registered background service when available on the default database. Otherwise, it starts a managed server. Sessions you start in ocman support live interaction.

Ocman does not take over servers you launch yourself. You can read their saved conversations, but you need to start a session in ocman to send messages through it.

See [OpenCode configuration](/docs/configuration/#opencode-enabling-interactive-features) for server authentication, database paths and restart behavior.
