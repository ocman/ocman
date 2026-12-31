---
title: Junie
weight: 6
---

Start Junie sessions in ocman, and browse the ones from your Junie CLI next to your other conversations.

## Setup

1. Install the [Junie CLI](https://junie.jetbrains.com/docs/junie-cli.html) and tmux on the machine that will run your sessions.
2. Run `junie` on that machine and sign in. The connection check verifies that `junie` and `tmux` are on your path, but it does not check your login.
3. Open **Settings → Platform connections** and add Junie.
4. Choose Junie in the composer and start a conversation.

Ocman uses your own Junie settings and sign-in, so you can add one Junie connection per machine. Junie does not check for updates when ocman starts it.

Ocman adds its [bundled skills](../features/mcp.md#bundled-skills), whose names start with `ocman-`, to the `skills` directory of your Junie home (`JUNIE_HOME` or `~/.junie`). Sessions in the Junie CLI can also see these skills. Ocman updates or removes only unmodified copies that it installed.

{{< callout type="warning" >}}
Ocman trusts every project you open with Junie and never asks first. A repository can contain its own Junie hooks and MCP servers, and these can run commands on your machine. Open only repositories you trust.
{{< /callout >}}

## Continue a session from the Junie CLI

Sessions you started in the Junie CLI appear in ocman. To continue one, close it in the CLI and send a message in ocman. Opening the conversation in ocman changes nothing until you send. Other agents and routines cannot message the session before you do.

The session runs in the directory where you started it. If that directory no longer exists, ocman refuses the message and says so.

You can go back to the CLI after any turn, and ocman imports what you do there.

## Why is my message refused because the session is open?

Two Junie programs that use the same session don't see each other's messages. Ocman therefore refuses your message while the session is open in the CLI. Close it there and try again.

Junie does not prevent this itself. Don't open a session in the CLI while a turn is running in ocman.

## Which models can I choose?

Ocman shows the models that Junie offers for your account, and the reasoning levels of each model. After you change your account or add a model, check the connection in **Settings → Platform connections** to refresh the list.

Junie remembers the model you chose last in ocman, and can use it as the default in other programs that run Junie through ACP, such as an editor.

## When does Junie ask for permission?

Your own Junie settings decide. By default, Junie runs commands that it considers safe and asks for the others.

## What is missing in imported conversations?

- **Images.** Junie does not give back the images you sent, only the text.
- **Exact times.** Only your own messages have a time. An answer gets the time of the message before it.
- **Errors.** Ocman shows why a turn failed when it happens in ocman, but not for turns that failed in the CLI.
