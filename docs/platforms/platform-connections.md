---
title: Platform connections
weight: 5
aliases: [/docs/features/platform-connections/]
---

Use named connections to keep separate coding-tool configurations, such as
"Claude Work" and "Claude Personal", on the same machine. Multiple connections
can use the same tool and project without sharing execution state.

## Add a connection

If ocman shows the welcome screen, select **Set up a platform**
and start at step 2 below. Your first enabled connection becomes the default
automatically. Once it’s ready, select
**Choose a project** to start working or **Take a quick tour** to see how to
start and revisit a session. You can end the tour at any time.

By default, the first history import keeps the 20 most recent sessions per
connection and any sessions updated in the last 24 hours. Ocman archives
older sessions unless they are protected, for example by a pin or active work.

1. Open **Settings → Platform connections** and select the owning machine.
2. Choose **Add connection**, select a platform, and enter a connection name.
3. Choose a configuration on the selected machine. Available options depend on the platform:
   - **Default configuration** uses the platform's default folder. Check the displayed path for any machine overrides.
   - **Create specific** creates a new folder for a separate sign-in.
   - **Use specific** reuses an existing folder. Enter its full path on that machine, without symbolic links.
4. Run the displayed native sign-in command on that machine if sign-in is needed.
   Ocman produces the command for the exact configuration you selected. It does
   not copy credentials or sign in to the native account for you.
5. Check the configuration again, then save it. If the connection shows
   **Starting…**, Ocman waits for active work on that machine to finish and
   updates its status automatically. Once it shows **Ready**, choose **Set default**
   if you want new conversations to use it when no connection is explicitly selected.

Setup can be resumed after a browser reload. Retrying a check or Save reuses the
same setup receipt; it does not allocate another account directory. Canceling
setup leaves possible native credentials in place.

An account check confirms the native tool's local login and configuration. It
does not guarantee that a model request will succeed or that quota remains.

<a id="select-an-account"></a>

## Select a connection

Open the model picker in a new conversation. Choose a connection on the selected
machine, such as "Claude Work" or "Claude Personal", then a model from its catalog.
Unavailable connections cannot be selected. Model references keep their normal
native tool/provider namespace.

On a phone, use the dropdown to switch connections or browse Favorites. Tap
the search field to filter the list. When a model offers reasoning effort, choose
a level and tap **Use** followed by the model name.

### Use the model picker with a keyboard

Type to filter models, use Up and Down to browse, and press Enter to select.
From search, use Alt+Up or Alt+Down (Option on Mac) to switch tabs without
clearing your search. Tab moves to Favorite and then to Reasoning effort, when
available. In Safari on macOS, use Option+Tab if Tab skips those controls, or
enable "Press Tab to highlight each item on a webpage" in Safari's Advanced
settings.

Every created conversation and fork keeps its connection. Changing the default,
renaming a connection or running out of quota does not move that session to a
different connection. An unavailable selection reports an error instead.

After the first connection, use **Set default** to switch accounts.
A disabled or removed default remains the saved
preference until you choose another one; Ocman does not silently select a sibling.

## View account usage

On desktop, the **Provider usage** popover shows each enabled connection on this
machine under its configured name, with the native tool and machine underneath.
Each reading comes from that connection's account. Connections using the same
underlying account may share a quota; the cards are not additive capacity.
Tools that do not report usage are omitted. Local API cost estimates remain
separate from subscription quotas.

The dot on a bar marks how much of the quota period has passed. When the reset
time and period length are known, a bar turns yellow if your average pace would
use up the quota before the reset, so 88% used just before a reset is not a
warning. In the first seventh of a period, or when the period is unknown, a bar
turns yellow above 80%. Red means the quota is used up. A short note under the
bar says the same in words. A card whose usage was read more than five minutes
ago shows when that was; select **Refresh** to update it.

**Analytics → Subscription** keeps history samples under stable
connection IDs. While a connection is enabled and registered, history uses its
current name without splitting samples. Disabled or removed connections retain
the names recorded with their samples.
On phones, open **More → Analytics** and select **Subscription** for history,
not live readings.
Disabling or removing a connection hides its current card but retains its history.
Older tool-level samples remain separate because their account cannot be inferred.
Subscription reporting remains local to the owning Ocman instance, not a combined
view of remote machines.

## Disable or remove

Disabling prevents new work without deleting credentials or history. Removal
also detaches execution but retains history and routing evidence. Active work
must settle before the change completes. Prompt replies and abort remain
available while draining.

Removing a connection is not a native account logout. Ocman does not delete its
credential store or configuration directory. Adding a similarly named connection
does not acquire the removed connection's conversations.

## Supported separate configurations

Isolation support is checked on the owning machine. Incompatible versions or
authentication overrides are rejected rather than borrowing another account.

| Tool | Currently verified named-account mode |
| --- | --- |
| Claude Code | 2.1.268+ within the 2.1 series, initialized configuration and subscription login |
| Codex | 0.164.0 or newer stable release that passes account inspection, native file-stored ChatGPT login |
| OpenCode | 2.x with a verifiable saved API key or OAuth credential |

Named Claude sessions use user-only native settings. Authentication helpers and
ambiguous managed/remote policies are unsupported. Named Codex rejects profiles,
custom providers, keyring storage and project `.codex/config.toml` overrides.
Named OpenCode rejects environment/external authentication and uses its own
database, configuration, native server and API authentication.

These are conservative verification gates. A rejected native version may support
isolation upstream but has not been verified by this integration.

## Existing installations and the `-platforms` flag

Existing machine integrations migrate without forcing onboarding. Their native
history/session identities, enabled intent and default preference are preserved.

The `-platforms` flag is deprecated. On the first start, before any connections
are saved, it creates and enables a connection to the existing configuration of
each listed platform and skips onboarding, which suits headless installs. A
selection already saved in Settings or the configuration file wins, and creates
the connections instead. After the first start, even one that saved no connections, ocman
ignores the flag and logs a warning; it no longer selects platforms for one
launch. The same applies to `OCMAN_PLATFORMS` and `startup.platforms`. Enable or
disable connections in Settings and remove the option.

Remote setup always targets the selected owner. A disconnected or unsupported
remote never falls back to the local machine's accounts.

See [connection architecture](/docs/other/architecture-platform-connections/)
for identity, persistence and runtime details.
