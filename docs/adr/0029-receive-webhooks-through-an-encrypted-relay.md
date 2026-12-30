# Receive webhooks through an encrypted relay

A webhook should be able to start a routine, but ocman usually runs on a private machine that a provider cannot reach and that is not always on.

## Decision

A relay accepts the webhook, encrypts it for the owner and keeps it. The owner connects outward, fetches it and decrypts it.

- **The local ocman is never exposed.** Only the relay has a public address.
- **The relay stores ciphertext.** It encrypts each request with the owner's public age key. The private key stays in the owner's state database.
- **Acceptance means it is stored.** The relay answers `202` only after saving the ciphertext.
- **The owner acknowledges last,** after decrypting the delivery, saving it and claiming the matching routine runs. If the acknowledgement is lost, the next fetch finds the saved record and does not start the run again.
- **One bad delivery does not block the rest.** It is retried with growing delays while later ones continue.
- **Everything stays with the owning machine:** the inbox, its polling and the routines it starts.

## Considered and left out

- **Exposing ocman or opening a tunnel to it.** It would put an interface that runs agents on the internet.
- **Hiding the content from the relay entirely.** Providers send plain requests over TLS, so whoever receives them can read them. Encryption protects what is stored, not against a dishonest relay.
- **Checking provider signatures on the relay.** It would need the user's signing secret. An inbox can instead require a fixed secret in a request header, which the relay checks and leaves out of the delivery.

## Consequences

Use a relay you trust, since it sees each request as it arrives, and its operator can always see sizes and times. Ocman does not verify provider signatures. A routine run is scheduled once, but its effects outside ocman can still repeat. Losing the private key makes waiting deliveries unreadable. Operation is described in [Encrypted webhooks](../features/webhooks.md).
