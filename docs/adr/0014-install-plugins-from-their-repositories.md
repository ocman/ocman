# Install plugins from their repositories

Users had to build a plugin, copy it into the right directory on each machine and rescan. Nothing told them about new versions, and every replacement cleared the plugin's approval.

## Decision

A plugin is identified by its repository. `ocman-plugin.yaml` in the root describes it without running it: identity, grants, platforms and how to build it. The owner machine resolves the latest GitHub release and downloads its executable. When there is no usable release, it builds a checkout with the manifest's command.

- **Review comes before execution.** Discovery runs plugin code, so ocman first shows a plan built only from repository data. Confirming it returns a fingerprint of that plan, and a changed source needs a new review.
- **Only a definite absence falls back.** No release, no asset for the platform or no checksum entry selects a source build. An outage, a rate limit, an unreadable `checksums.txt` or a checksum mismatch stops instead, so nobody can push users from a verified release to a build by breaking the release.
- **The manifest is a promise.** An executable with another ID or an undisclosed grant is not installed.
- **A confirmed update carries approval.** The user has just reviewed that revision, so existing grants stay. New grants, a changed scope or missing settings disable the plugin for review. A disabled plugin runs nothing, so its update keeps no approval and enabling it asks for a review of the new version. A file replaced by hand does not start serving before a review: the next scan offers it for a running plugin, which keeps its process until the user confirms the new checksum, and revokes the approval of a stopped one. The scan itself still executes the file to describe it, so approval does not protect against an untrusted file in the plugin directory.
- **Only what the user confirmed is replaced.** If the plugin is uninstalled or replaced while the new version is prepared, nothing is installed. A file that no longer matches its registration is neither replaced nor deleted before a rescan.
- **A version that does not start is rolled back** to the previous executable, settings and approval.
- **A local checkout is built in place.** Plugin developers rebuild uncommitted work, so an absolute path is also a source. It goes through the same review, placement and rollback, but ocman never changes or removes the checkout beyond running its build. The fingerprint covers the commit, manifest and whether files are modified, not their contents: the user owns that directory.

## Considered and left out

- **A catalog.** It will be a static list served by the relay, made from the same manifests. It adds discovery on top of this and does not change installation. The manifest parser is its own package so the relay can use it.
- **Copying executables from the hub to remotes.** Platforms differ, and an owner should obtain its own code.
- **Automatic updates.** Plugins are unsandboxed native code and checksums do not identify a publisher. That needs signatures first.

## Consequences

The installer runs a repository's build command with the user's account after confirmation. Its environment is an allowlist, so ocman's own credentials are not passed along, but it is not a sandbox. Source builds need the toolchain on that machine.
