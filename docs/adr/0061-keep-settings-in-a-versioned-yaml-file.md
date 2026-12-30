# Keep settings in a versioned YAML file

Startup options were flags, and other settings were in the database. Configuration tools could not manage them together.

## Decision

Startup options and supported settings are in one YAML file with a version number. The settings pages and external tools edit the same file.

- **The file is authoritative.** Ocman creates it from the saved settings on first start and never overwrites an existing one. If it later goes missing, ocman refuses to start instead of silently using old settings.
- **Command-line flags come first,** then environment variables, the file and the defaults.
- **Unknown or invalid content is an error,** not ignored.
- **Secrets are references.** They point to an environment variable, a file or an encrypted value in ocman's database. An unavailable secret gives an error and never falls back to an old value.
- **Saving in the dashboard keeps comments** and unrelated settings. If another tool changed the file in the meantime, the save is refused.
- **A read-only file works.** The dashboard then cannot change it.
- **Ocman does not synchronize the file with Git.**

## Consequences

Startup options need a restart, and there is no general live reload. Encrypting secrets in the database protects against accidental disclosure, not against someone who can read the database and its key. Remotes, plugins, platform connections and routines are still in the database, so the file does not describe a complete installation. The format is described in [Configuration file](../configuration/file.md).
