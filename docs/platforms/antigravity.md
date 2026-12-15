---
title: Antigravity
weight: 4
---

Antigravity is opt-in. It uses the current CLI sign-in for the machine user, so you can add one Antigravity connection per machine.

## Setup

1. Install the [Antigravity CLI](https://antigravity.google/cli) and tmux on the machine that will run your sessions.
2. Run `agy` on that machine and sign in. The connection check verifies that `agy` and `tmux` are on your path, but it does not check your login.
3. Open **Settings → Platform connections** and add Antigravity.
4. Choose Antigravity in the composer and start a conversation.

## Why is my conversation read-only?

Ocman can resume Antigravity sessions you start in ocman. Conversations started in the standalone CLI appear in history and update as you work, but you can only send messages to them through the CLI.

See [Antigravity configuration](/docs/configuration/#antigravity-optional) to enable it for a single launch.
