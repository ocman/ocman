# Share conversations through an encrypted relay

A share link used to point at localhost, so it worked only on the machine that made it. Sharing needs a public server, but that server should not be able to read the conversations.

## Decision

Ocman encrypts a conversation and uploads it to a standalone relay, `ocman-relay`. The reader's browser downloads and decrypts it.

- **The key stays in the link's fragment,** which browsers do not send to a server. The relay holds ciphertext and a hash of the token used to append and delete.
- **Chunks cannot be moved.** They are sealed with AES-256-GCM. The nonce comes from the sequence number, and the share ID and sequence number are authenticated, so chunks cannot be reordered or placed in another share.
- **A share is a snapshot followed by completed turns.** Completed turns do not change, so nothing has to be rewritten. An encrypted batch is saved before upload, so a retry sends the same bytes.
- **Forking never runs anything.** The recipient's own ocman decrypts the conversation and stores it as an unsent draft, marked as untrusted reference material.
- **Without a relay there is no link.** Creating a share fails instead of producing one that works only locally.
- **Artifacts use the same relay,** but are written once.

## Considered and left out

- **Links to the local machine.** This was the old behavior and the reason for the change.
- **A database on the relay.** An append-only store is enough. Files are used now, and the store interface leaves room for object storage.
- **Random nonces.** Deriving them from the sequence ties each chunk to its place.

## Consequences

Anyone with the link can read the conversation, and revoking deletes the relay's copy but not what someone already saved. The relay still sees sizes, times and addresses. Link previews are generic because the relay cannot read the title. Limits and formats are in [Conversation sharing](../features/sharing.md).
