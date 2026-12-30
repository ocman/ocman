# Keep artifacts as immutable copies on their owner

Sessions produce reports, screenshots and other files that are worth keeping after the conversation scrolls away. The original files are not a safe place for them: a path in a worktree may no longer exist when somebody opens it.

## Decision

An agent publishes an artifact with the `artifacts` MCP tool. Ocman copies the files at that moment and keeps the copies.

- **An artifact never changes.** A newer version is a new artifact.
- **Agents can publish and read, not delete.** Deleting is a user action.
- **Content is stored by its hash.** Metadata is in `state.db` and the files are next to it, named by SHA-256, so identical content is stored once. A file can be at most 50 MB.
- **Artifacts stay on the machine that published them.** A hub reads them through that machine. If it is disconnected, the page shows an error and never a local file instead. Remote artifacts are read-only on the hub.
- **Agents read files through signed URLs.** With password authentication on, a URL works without a login cookie, for one file and for five minutes. It gives no access to metadata, other files or interactive previews.
- **Deleting ends access.** It invalidates the file URLs immediately and revokes share links.
- **File URLs contain no domain,** so links stay on the address the viewer is using.

## Consequences

Correcting an artifact leaves the old one in the list until a user deletes it. A shared artifact is a separate encrypted copy ([ADR 0025](0025-share-conversations-through-an-encrypted-relay.md)), and the relay's size limit is lower than the local one. Usage is described in [Artifacts](../features/artifacts.md).
