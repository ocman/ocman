# Protect the dashboard with a password and local checks

The dashboard can send messages, run commands and launch agents. Whoever can reach it can therefore control the machine.

## Decision

Ocman listens only on the local machine by default and needs no login there. It requires a password as soon as others could reach it.

- **It refuses to start without a password** when it listens on another address or has a public address. A flag can override this, for a network the user controls.
- **A local connection is not proof of a local user.** Behind a reverse proxy, every request comes from `127.0.0.1`. With a password set, local clients must therefore log in too, unless the user turns that off on an instance that is not exposed.
- **The most sensitive actions have an extra check.** They accept only local connections and refuse requests from other websites.
- **Only known host names are answered.** This blocks DNS rebinding, where a website points its own name at the local machine.
- **Logins survive a restart and end when the password changes.** Ocman stores only a hash of the password. Login attempts are limited per address.
- **Ocman does not trust a forwarded protocol header.** A client can set it. The public address decides whether the login cookie requires HTTPS.

Agents use a separate local listener with its own token ([ADR 0028](0028-authenticate-the-local-mcp-server.md)).

## Consequences

Without a password, every process on the machine is trusted, including agents. There is one password and no separate users or rights. A user who reaches ocman through another host name must configure it as the public address first. Setup is described in [Configuration](../configuration/_index.md#authentication).
