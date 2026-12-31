# Run Junie with the user's own settings

People who use the Junie CLI want to find those conversations in ocman and start new ones there. Junie supports the Agent Client Protocol (ACP), which can list, replay and run sessions.

## Decision

A machine has at most one Junie connection. It works as described in [Run Grok with the user's own settings](0099-run-grok-with-the-users-own-settings.md), with the same shared code: the user's own home, settings and sign-in, ocman's skills in that home, history and turns over ACP, and a first message from the user that claims a session from the CLI. Before removing a worktree, ocman also asks Junie for its session list. These points are different:

- **Every project is trusted.** Ocman passes `--trust-project` when it runs a turn, so Junie never asks. A repository can then run its own Junie hooks and MCP servers. Reading history and listing models does not pass it. The maintainer decided this.
- **Ocman checks whether a session is open elsewhere.** Junie lets several processes use one session, and neither sees the other's messages. Ocman reads the files in which Junie records its open sessions, and refuses a message while another live Junie has the session open. Junie does not document these files. If an update changes them, ocman no longer notices and accepts the message. The maintainer accepted that risk.
- **A session that is open in the CLI is still imported.** Only a session that ocman runs waits until its turn is over, so that no half turn is stored.
- **Ocman never opens a session that no longer exists.** Junie would create an empty one in the user's home.
- **The time of a message comes from its ID.** Junie reports no times, but the ID of a prompt contains one. An answer is placed directly after its prompt.
- **A turn that Junie stopped by itself has failed.** Junie answers it like a turn the user stopped. Ocman shows Junie's last message as the reason, because Junie does not store it. Other errors show a general message with the error code.
- **The model list comes from a new session, which ocman then deletes.** It uses no quota. Junie opens a session before it has found its models, and adds models from local servers such as Ollama a few seconds later, so ocman waits until the list stops changing. For the same reason a turn waits up to five seconds for its model, because Junie refuses to select a model or run a prompt before that. Selecting a model also selects its reasoning level.
- **Ocman never starts a sign-in.** Junie's only ACP sign-in opens a browser. A signed-out Junie tells the user to sign in with the CLI.

## Considered and left out

- **Asking once per session whether to trust the project.** Junie can do this. The maintainer chose to always trust.
- **`junie list-models`.** It also lists models that the account cannot use, with IDs that a session does not accept.

## Consequences

Someone who opens an untrusted repository with Junie in ocman gives it the chance to run commands. Opening a session in the CLI during a turn in ocman is not prevented. Images in imported conversations are missing, and so are the errors of turns that failed in the CLI. Junie saves the model selected in ocman as the last one used over ACP, which can change the default in other programs that use it. Setup is in [Junie](../platforms/junie.md).
