# Keep plugin settings and secrets with the host

Plugins need configuration, often including credentials. If each one handled that itself, users would edit files by hand, and secrets could end up in command arguments, logs or the browser.

## Decision

A plugin declares typed settings. Ocman shows the form, validates the values, stores them on the machine that runs the plugin and passes them to it at launch.

- **Secrets are write-only.** Ocman shows only whether one is set. Leaving the field empty keeps the stored value, and secrets are removed from the plugin's captured error output.
- **They are passed on a private file descriptor,** never in arguments or environment variables. The plugin also receives none of ocman's own credentials.
- **Host and plugin files are separate.** Secrets are stored outside the plugin's working directory, in files only the user can read.
- **A plugin's data directory is named after its ID.** It is `plugin-data/<id>/` beside ocman's state database, so the user can see which plugin owns which data and how much space it uses. An ID that is not valid is refused before it reaches the file system.
- **A bad configuration does not replace a working one.** Saving restarts the plugin. If it does not become ready, ocman restores the previous settings and starts it again. The same happens if ocman stops halfway.
- **Undeclared settings are refused.** After an upgrade, values the plugin no longer declares are not sent again.

## Considered and left out

- **Presenting the files as a vault.** They are protected by file permissions, not encrypted, and the documentation says so.
- **Plugin data outside ocman's data directory,** such as `~/.local/share/ocman-plugin-*`. Every ocman on the machine would share it, including a development one with its own database.

## Consequences

Ocman checks types and required fields, not whether a password works. Earlier secret files remain for rollback, so removing a value in Settings does not erase every copy on disk. Other programs running as the same user can read them.
