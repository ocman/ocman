# Preview links with the machine's credentials

Conversations are full of links to pull requests, tickets and messages. A bare link does not show what it points to or its status. Most of those pages are private, so a useful preview needs credentials.

## Decision

Ocman's server resolves previews with credentials that belong to the machine. Ocman is a personal tool, so every browser with access to the app uses the same ones.

- **Three sources of access:** the machine's CLI logins, a token pasted in Settings, or a sign-in at the provider.
- **Tokens stay on the server.** They are sealed in `state.db` and the browser never receives them. Signing out of ocman keeps them.
- **Requests go only to the provider's own API addresses** and never follow redirects. The link text is not fetched as a URL.
- **Public pages have a fallback.** For other links, ocman reads the page's Open Graph data without credentials. It blocks private addresses, also after a redirect.
- **The fallback runs on request.** Ocman fetches a page only when the user hovers over or focuses its link, not for every URL in a message.
- **Compact by default.** Links get a status badge and a hover card. Full cards below messages are a setting.
- **The hub resolves all previews,** also for sessions on a remote.
- **Custom rules turn ticket IDs into links.**

A link that cannot be resolved stays an ordinary link.

## Considered and left out

- **A token for each browser.** This existed briefly and was replaced by tokens for the machine.

## Consequences

Anyone with app access to ocman sees previews of everything the machine's accounts can read. Adding a provider means writing an adapter for it. Providers, setup and privacy limits are in [Link previews](../features/link-previews.md).
