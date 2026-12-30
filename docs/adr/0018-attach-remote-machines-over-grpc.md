# Attach remote machines over gRPC

Sessions run on several machines, and the user wants one dashboard for all of them. The HTTP handlers, session list and capabilities already work through `platforms.Platform`, so remote support should reuse that interface instead of adding a second path.

## Decision

One ocman is the hub. It keeps a long-lived gRPC connection to each remote and registers one `Platform` adapter per remote and platform. The browser talks only to the hub.

- **The remote is a thin server** over its own platform registry. It is off until started with `-remote-listen`.
- **The local machine stays in process.** Sending local sessions through gRPC would add serialization to the most used path and make single-machine installs depend on a server they do not need.
- **Remote platform IDs are owner-qualified,** such as `r-<remoteID>:opencode`, and local IDs stay bare. Existing rows remain valid and the server treats the ID as opaque.
- **Session routes carry the platform.** Two machines can produce the same session ID, so an ID alone could reach the wrong one. Checking whether a remote owns a session reads a cache and never dials.
- **Access needs a token, and TLS by default.** Each instance has its own random token, independent of the dashboard password. Plaintext requires `-remote-trusted-overlay` on the remote.
- **Rich payloads are JSON inside small protobuf messages.** Both ends share the Go types, so new fields need no protocol change. A version handshake reports incompatible builds as a health state.
- **A slow or offline remote never blocks the list.** Reads fan out with a time limit, and an offline remote shows its last known sessions, marked stale.

## Considered and left out

- **Proxying each request to the remote's REST API.** It has no persistent channel for events and repeats the dispatching that `Platform` already does.
- **A separate remote abstraction beside `Platform`.** It would duplicate most of the server.
- **A remote ID column in every key.** It is cleaner, but needs a rebuild of the state tables and changes to every handler.
- **Rewriting session IDs on the hub.** Transport details would leak into payloads.
- **Plaintext with only a warning.** The first design allowed it. It is now an explicit choice.
- **Mutual TLS.** Deferred.

## Consequences

`Platform` is effectively the wire contract, so changing it affects remotes on older versions. Last known sessions are kept in memory and disappear when the hub restarts. Work on directories rather than sessions uses the host interface in [ADR 0019](0019-run-host-work-on-the-owning-machine.md). The full design is in [spec/multi-remote-support](../../spec/multi-remote-support/architecture.md).
