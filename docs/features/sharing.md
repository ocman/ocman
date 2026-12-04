---
title: Conversation sharing
weight: 7
---

A shared conversation is an encrypted, read-only copy of a session that
follows its completed turns. Anyone with the link can read it in a browser;
the decryption key stays in the link's URL fragment, so the share relay only
stores ciphertext. Revoking a share deletes it from the relay. Recipients can
fork it into their own ocman as an unsent draft. Sharing uses the relay set by
`-relay-url` or `OCMAN_RELAY_URL`, or the built-in default; see
[Configuration](../../configuration/). [Artifacts](artifacts.md#sharing)
use the same relay.

## How sharing works


Ocman can publish a shared conversation through the standalone `ocman-relay`
binary. The relay stores only AES-256-GCM ciphertext in a directory tree
through `share.DiskStore` (`Put`/`Get`/`List`/`DeletePrefix`). The per-share
key stays in the URL fragment, so it never reaches the relay.

```mermaid
flowchart LR
    Owner[Remote session owner] -->|turn completion and fresh history| Hub[Ocman that created the share]
    Sharer[Sharer's browser] -->|display settings at creation| Hub
    Hub -->|sealed snapshots and completed turns| Relay[ocman-relay]
    Relay --> Store[(share.DiskStore)]
    Crawler[Link preview crawler] -->|generic HTML metadata + logo| Relay
    Viewer[Browser viewer] -->|ciphertext poll| Relay
    Viewer -->|WebCrypto decrypt| Thread[Shared conversation]
    Thread -->|explicit local fork| Local[Recipient ocman]
```

- The first chunks contain the snapshot; subsequent chunks carry completed
  turns. The viewer merges messages and parts by ID.
- New links capture the sharer's conversation display settings when the link is
  created, including tool detail visibility, compact tool calls, collapsed agent
  activity, reasoning, and message metadata. These settings are encrypted in
  the first chunk and stay the same as new turns arrive. They change how the
  conversation opens, not what the link shares. Older links keep their usual view.
  The full link preview card setting is not carried over, and the relay viewer
  cannot load previews, so links that showed as cards may appear as plain links.
- A share remembers the last completed reply it published and appends every
  completed turn after it, so one notification publishes several turns that
  finished before it was read. Each batch is one complete turn; consecutive
  turns that together fit a single chunk share it on relays that report their
  current limits. For remote sessions, the owner forwards turn
  completion to the dashboard hub without relying on an open browser tab, and
  the hub reads fresh retained history from the owner. Both instances need
  remote share update support.
- Links shared before turn tracking stay at their last published state and
  receive no further updates. Share the conversation again to get a link that
  follows new turns.
- The owner allocates sequence numbers. Nonces derive from those sequence
  numbers, and the share id plus sequence is authenticated as GCM AAD. The
  publishing instance saves the encrypted batch before uploading, so retrying
  an uncertain write uses the same bytes at the same sequence.
- A share stores the chunk limit the relay reported when it was created. If
  the relay rejects a chunk as too large, the publisher retires the reserved
  sequences, halves the stored limit (down to about 20 KiB) and splits the
  same turns again. Relays that only accept smaller chunks are not supported.
  Before uploading or retrying a batch, the publisher checks it against the
  relay's current chunk-count limit, so a share that is full never shows a
  partial turn. Relays without the limits endpoint only receive turns that fit in a
  single chunk; update the relay to publish larger turns.
- Revocation deletes the relay prefix. The relay stores only a hash of its
  append/delete token and needs no database.
- Viewer HTML includes generic Open Graph and Twitter summary metadata with
  an ocman logo. Previews never contain conversation text, artifact titles or
  decryption keys. Behind a TLS-terminating proxy, enable `-trust-proxy` and
  have the proxy overwrite `X-Forwarded-For` and `X-Forwarded-Proto` so image
  and page URLs use the public HTTPS scheme. Relay `robots.txt` allows known
  preview crawlers to fetch only the viewer and logo; search engines remain
  disallowed and viewer responses carry `X-Robots-Tag: noindex, nofollow`.
- Forking fetches and decrypts in the recipient's authenticated local ocman
  UI, lets the recipient choose a local project, and parks the transcript as
  an unsent composer draft. Imported text never runs automatically.
- Artifact shares reuse the relay but are written once: chunk zero is a sealed
  manifest (title, links, file list) and later chunks are the sealed file
  bytes. Ocman checks the relay's per-share byte and chunk limits before
  uploading, and deletes a half-written share on failure. See
  [Artifacts](artifacts.md).
