# Let a hub manage auto-approve settings on a remote

A remote judges its sessions' permission prompts with its own settings. Changing them on the hub therefore had no effect on remote sessions, although the user worked with both from one dashboard.

## Decision

A remote started with `-remote-managed` uses the hub's auto-approve default, judge model, judge delay and prompt sections.

- **The remote opts in.** The hub then decides which tool calls run there without asking, so the machine that takes that risk has to allow it.
- **The hub sends an allowlisted snapshot** on connect and after each change. A setting belongs in it only if it affects running sessions. Secrets, the judge endpoint, logins, installed integrations and machine paths never sync.
- **The snapshot is a layer above the remote's own values.** It survives a disconnect, so the rules do not change when the hub is away. The remote's own values are kept.
- **Local edits to managed settings are refused,** instead of being accepted and then overridden.

Settings show which hub manages a machine and whether each remote applied the settings.

## Consequences

Use one hub per managed remote. This is advised, not enforced: the last hub to send wins and the remote logs a warning. Settings of a single session, such as its auto-approve toggle, stay with the owner and are not part of the snapshot.
