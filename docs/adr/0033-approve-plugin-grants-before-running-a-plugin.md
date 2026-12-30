# Approve plugin grants before running a plugin

A plugin is native code with the user's own access to the machine. Through ocman it can also start sessions, read results and act in projects. The user should decide what ocman hands to it, and that decision should not silently carry over to different code.

## Decision

A plugin starts disabled and runs only after the user approves all the grants it asks for.

- **Approval is tied to what was reviewed:** the executable's checksum and its description. Before each launch the checksum is compared again.
- **Changed code needs a new review.** A stopped plugin loses its approval. A running one keeps its current process until the user confirms the new version.
- **An unchanged plugin can be enabled again without a review,** as long as every requested grant is still approved.
- **Grants are separate.** Each ability has its own, so approving one does not imply another unless its record says so.
- **Grants are checked when used,** not only at the start. Revoking one takes effect while the plugin runs.
- **Only the user manages approval.** Agents cannot enable a plugin or change its grants.

Installing and updating from a repository builds on this and is described in [ADR 0014](0014-install-plugins-from-their-repositories.md).

## Considered and left out

- **Treating grants as a sandbox.** They limit what ocman gives a plugin, not what its process can do on the machine. The documentation and the review say this openly. Sandboxing and publisher signatures are future work.

## Consequences

Users must trust a plugin before installing it. Scanning the plugin directory already runs each file to read its description, before any approval. Checksums show that code changed, not who made it.
