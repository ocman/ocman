---
title: Link previews
weight: 18
---

Links in a conversation can render as preview cards. Ocman supports GitHub,
Forgejo, GitLab, Slack, Notion, Linear and Jira Cloud, plus Open Graph metadata
from public web pages. Provider previews use this machine's CLI logins, tokens
you paste in Settings, or a sign-in. Open Graph requests send no credentials.

## Hover previews

Hover over a conversation link or focus it with the keyboard for half a second to
request a preview. The card appears once its metadata loads. Tab moves from the
link to the card, its refresh button, and then the next page control. Shift+Tab
goes back. You can move onto the card and click it; leaving the link and card
dismisses it, as does Escape. Escape also cancels a preview that is still loading.

Badges next to supported links show the PR's lifecycle state or the ticket's
workflow status. The hover card spells out the state and shows separate CI
details where supported.
Ticket IDs matched by a custom rule can still be opened as compact links.

To show full provider cards below messages, turn on **Settings → Sessions →
Conversation → Show full link preview cards**. This is off by default and
saved in the current browser. Hover previews still work when cards are on.

Rich provider cards take priority. Otherwise, pages with an `og:title` can show
their title, description, site name and image. Pages without usable metadata
keep their normal link. Open Graph needs no provider setup and is fetched only
for the hovered or focused link, rather than every URL in a message.

Ocman fetches public HTTP(S) pages and proxies their preview images. Loopback,
private-network addresses and nonstandard ports are blocked, including redirects.
Pages requiring a login cannot supply Open Graph metadata through this fallback.

## Fallback link or rich card

A recognized link renders in one of two ways:

- **Clickable fallback link.** The resource ID (for example `ABC-42`) links to
  the original URL, with no title or status. You see this when the provider has
  no token yet, the token expired or was rejected, or the resource is private,
  missing or rate limited. A private resource says to add a token under
  **Settings → Link previews**.
- **Rich card.** Title, status, author or assignee, and last update. Cards are
   cached by the backend for a minute across page and session changes. Cards for
   the same resource update together when new data arrives. Use the small refresh
   button in the top-right corner to fetch fresh data for that resource only.
   Merged PR cards don't poll or revalidate on viewport reentry; a newly opened
   page still loads the preview if the backend cache has expired.

A custom link rule without a provider points at its replacement URL. It appears
as a compact link by default or a fallback-style card when full cards are on.

PR badges are green for open or draft, purple for merged, and grey for closed.
An open or draft PR's badge turns yellow while CI is running and red if checks
fail. It stays grey while its first checks load or when its status is only last
known.
Drafts keep their pencil icon in every color. GitLab merge request badges
show lifecycle state without loading CI.
A diagonal slash means the forge reports that the PR isn't mergeable, for
example because of a merge conflict. Being a draft or failing a check does not
add the slash on its own. If some checks have failed and others are still
running, an open PR's badge stays yellow and its tooltip reports both. A draft's
badge turns red instead, so a check that never reports back does not make an
idle draft look busy.
A small green checkmark in the icon's bottom-right corner marks confirmed
review approval, even when the PR isn't mergeable.

GitHub and Forgejo PR cards also show CI details for the PR's head commit.
They update the sidebar's repository-and-SHA cache, but revalidate completed
checks when shown rather than trusting an older cached result. Visible non-merged cards check every 5 seconds
until every check finishes. Rate-limited results never become final cached
results. Empty checks are confirmed over one minute before caching. Errors
back off from 5 to 60 seconds, retaining that delay when a card leaves and
reenters view. The preview resolver retains upstream rate-limit deadlines;
browser retries may reach the resolver before it can call the forge again.
Polling pauses while the browser tab is hidden.
The sidebar's refresh button clears this shared cache and refreshes
visible conversation cards too. Refresh reloads PR metadata first, so checks
follow the current head commit after a new push.

The session-details popover shows the same CI badge and check summary as the
linked PR sidebar. Each opening re-reads the PR head from the backend before
requesting checks. The backend serves its last forge read for a minute and only
then goes back to the forge; GitHub reads also stay within the automatic read
budget, which Forgejo does not use. A sidebar read answers within five seconds:
when the forge is slower, the link comes back flagged `stale` with its last-known
status and the lookup finishes in the background. The `ocman.pr.metadata` event
that follows carries no data, not even identifiers, because the event stream is not
limited to localhost: every open popover and linked PR pane re-reads through the
guarded route, which the backend serves from cache. An expired fallback from the
forge is never treated as current metadata.
Concurrent reads share one lookup per PR. If metadata or checks are
stale or unavailable, the status badge keeps the last-known PR state, adds a `?`
in its top-right corner, and hides unverified CI. Both views share check requests
for the same session and head commit.

For remote sessions, both views read saved links from the hub's background
snapshot, not from the owner on demand. They distinguish a snapshot still
syncing or unsupported by the owner from a confirmed empty list. A disconnected
owner remains unavailable. An open popover rechecks a pending snapshot on the
hub until it settles. Previously loaded sidebar links remain visible but
read-only until the owner confirms the list again.

```mermaid
flowchart LR
    Popover[Session-details popover] --> Saved[Saved PR links from hub]
    Sidebar[Linked PR sidebar] --> Saved
    Saved -->|Popover: links available| Metadata[Read PR metadata through hub]
    Saved -->|Sidebar: saved head SHA| Query[Shared linked PR check query]
    Saved -->|Pending or unsupported| Notice[Show snapshot status]
    Saved -->|Owner disconnected: HTTP 503| Unavailable[Show pull requests unavailable]
    Metadata -->|Head verified| Query
    Metadata -->|Snapshot no longer ready| Saved
    Metadata -->|Unverified| Unknown[Question mark badge]
    Query --> Hub[Hub PR checks endpoint]
    Query <--> Cache[Repository and commit cache]
```

PR cards also show mergeability and review approval. Drafts show as not
mergeable; closed and merged PRs make no mergeability claim. Approval uses the
sidebar's rules: at least one current approval and no outstanding change request.
Both views share owner-scoped status results and in-flight requests. Opening
a conversation card revalidates settled review status; the sidebar can reuse
that result. Status is fetched only while visible, with polling paused in hidden tabs. Refresh
rechecks mergeability and approval even when the head commit has not changed.

Simultaneous conversation lookups are bundled by owner, and identical requests
share one lookup. This bundles browser-to-ocman requests, not the forge's REST
calls. Forgejo can fetch immediately; GitHub still applies its shared request
budget and cached-data fallback. Both retain provider backoff and fetch limits.

GitHub tokens and Apps need read-only Checks access to fetch check runs.
Cards distinguish unavailable checks from a commit with no CI status.

## Supported links

| Provider | Links | Ticket IDs via a link rule |
| --- | --- | --- |
| GitHub | `https://github.com/<owner>/<repo>/pull/<n>`, `/issues/<n>`, `/commit/<sha>` | — |
| Forgejo | `https://<host>/<owner>/<repo>/pulls/<n>`, `/issues/<n>`, `/commit/<sha>` on an allowlisted host | — |
| GitLab | `https://<host>/<group>/<project>/-/merge_requests/<n>`, `/-/issues/<n>`, `/-/commit/<sha>`. Nested groups are supported. | — |
| Slack | `https://<workspace>.slack.com/archives/<channel>/p<ts>`, and thread replies with `?thread_ts=` | — |
| Notion | Pages on `notion.so`, `notion.com`, `app.notion.com` and `*.notion.site`, including `?p=<page>` peeks | Page title, then native database ID |
| Linear | `https://linear.app/<workspace>/issue/<KEY-n>[/slug]` | Issue identifier |
| Jira Cloud | `https://<site>.atlassian.net/browse/<KEY-n>` | Issue key, searched on every connected site |

Automatic provider cards recognize only `https` links on the hosts listed here
or in your configuration. Other HTTP(S) markdown links can use the Open Graph
hover fallback. One message automatically previews at most 20 provider resources.

### Ticket IDs

A custom link rule under **Settings → Link previews → Custom link rules** turns
text such as `ABC-42` into a link. Give the rule a `provider` (`notion`,
`linear` or `jira`) and ocman resolves each match with that provider's token
instead. The rule's own URL remains the fallback link. The settings form edits
the pattern and link. Set `provider` through the same API it uses:

```sh
curl -X POST http://127.0.0.1:8228/api/settings/link-preview-rules \
  -H 'Content-Type: application/json' \
  -d '{"rules":[{"pattern":"ABC-\\d+","replacement":"https://tracker.example.com/browse/$&","provider":"jira"}]}'
```

When several resources match (two Jira sites, several Notion pages), the card
lists them so you can choose. When nothing matches, only the fallback link
shows.

Notion first checks for the identifier as a whole token in page titles. If no
title matches, ocman checks the native **ID** property in shared databases. It
discovers the prefix from Notion, so you only configure the rule that matches
the text. Share the database itself with the Notion connection for ID lookup.

## Setup

Most providers need one personal token, pasted once under **Settings → Link
previews → Providers**. Ocman checks the token with the provider, then seals it
in `state.db`; it is never shown again. Any browser you use with ocman gets the
same previews.

| Provider | Without setup | Token |
| --- | --- | --- |
| GitHub | Public repositories, or everything your `gh` login / `GITHUB_TOKEN` / `GH_TOKEN` can see | A fine-grained personal access token with read-only Contents, Issues and Pull requests |
| Forgejo | Everything your `tea` login (https hosts) or `FORGEJO_TOKEN` / `GITEA_TOKEN` can see | An access token with read access to repositories and issues. Add other hosts under **Add a host** |
| GitLab | Public projects on `gitlab.com` | A personal access token with `read_api`. Add self-managed hosts under **Add a host** |
| Linear | Nothing | A personal API key, one per workspace |
| Notion | Nothing | An internal integration secret. Share the pages to preview with the integration |
| Slack, Jira Cloud | Nothing | No personal token: register a sign-in app (below) and click **Sign in** |

With several tokens for one provider (two Linear workspaces), ocman tries each
and shows the first that can see the resource.

### Sign-in apps

Slack and Jira have no usable personal token, so they need an OAuth app. The
other providers accept one too, but a token is simpler. Add an app under
**Sign-in apps**, which shows the redirect URI to register:

```text
<public base URL>/api/previews/oauth/callback
```

Set the public base URL with `-public-base-url` or `OCMAN_PUBLIC_BASE_URL`, for
example `https://ocman.example.ts.net`. Without it the redirect URI falls back
to the listen address, which only works when the browser runs on the same
machine. Apps can also come from environment variables; a saved app overrides
the environment's for the same provider and host. Client secrets are sealed and
write-only.

| Provider | Register | Scopes or permissions | Environment |
| --- | --- | --- | --- |
| Slack | A dedicated Slack app, not the conversation plugin's app | User token scopes `channels:history`, `channels:read`, `users:read` | `OCMAN_SLACK_PREVIEW_CLIENT_ID`, `OCMAN_SLACK_PREVIEW_CLIENT_SECRET` |
| Jira Cloud | An Atlassian OAuth 2.0 (3LO) app | `read:jira-work`, `read:me`; ocman adds `offline_access` | `OCMAN_JIRA_PREVIEW_CLIENT_ID`, `OCMAN_JIRA_PREVIEW_CLIENT_SECRET` |
| GitHub | A GitHub App with expiring user tokens | Read-only Metadata, Pull requests, Issues, Contents | `OCMAN_GITHUB_PREVIEW_CLIENT_ID`, `OCMAN_GITHUB_PREVIEW_CLIENT_SECRET` |
| Forgejo | One OAuth2 application per host | None: Forgejo has no granular scopes | `OCMAN_FORGEJO_PREVIEW_APPS=host=client_id:client_secret[,…]` |
| GitLab | One OAuth application per host | `read_api` | `OCMAN_GITLAB_PREVIEW_APPS=host=client_id[:client_secret][,…]` |
| Notion | A public connection | Read content only | `OCMAN_NOTION_PREVIEW_CLIENT_ID`, `OCMAN_NOTION_PREVIEW_CLIENT_SECRET` |
| Linear | An OAuth2 application | `read`, with PKCE (the secret is optional) | `OCMAN_LINEAR_PREVIEW_CLIENT_ID`, `OCMAN_LINEAR_PREVIEW_CLIENT_SECRET` |

### Host configuration

- **Forgejo and GitLab hosts are exact.** A host is previewed once it has a
  token, a `tea` login or an app. Only https is supported.
- **GitLab refuses loopback and link-local addresses**, and private addresses
  for `gitlab.com`. A self-managed GitLab on `localhost` cannot be previewed.
- **Jira always goes through `api.atlassian.com`.** Site links preview only for
  sites picked at sign-in.

## Tokens and sign-ins

Sign-in tokens that expire are refreshed on the server before use. When the
provider rejects a token (401), ocman forgets it and the provider shows as not
set up again. **Remove** deletes a token or sign-in; sign-ins are also revoked
at the provider when it has a revocation endpoint (Slack, Notion, Linear,
GitLab). Revoke personal tokens at the provider yourself.

## Privacy boundaries

- **The machine, not the browser.** Ocman is a personal tool: tokens and
  sign-ins belong to the machine, and every request with app access uses them.
  Signing out ends the browser session and keeps them.
- **Tokens stay on the server.** They are sealed at rest in `state.db`. The
  browser receives provider names, link hosts, account names and preview
  fields, never tokens or client secrets.
- **App access is required.** With authentication on, a valid login cookie is
  needed. With it off, only direct loopback requests count. A request without
  app access gets public forge cards at most and cannot manage tokens.
- **One hub.** In a multi-remote setup the hub resolves every preview with its
  own credentials, including for a remote's sessions. A disconnected remote
  fails closed.
- **Private stays private at the provider.** Slack private channels and DMs
  always show as denied. Notion previews only pages shared with the integration
  or chosen at sign-in.
- **Fixed provider hosts.** Provider API requests go only to each provider's
  API hosts. They
  never follow redirects, and link text is never fetched as a URL.
- **Public-page fallback.** Explicit Open Graph requests fetch the selected URL
  without credentials. Public-address checks apply to every page, image and
  redirect; private-network addresses are rejected before dialing.

## Testing

`internal/linkpreview/lifecycle_test.go` runs every provider through sign-in,
callback, preview, token refresh, restart, expiry, provider-side revocation
and removal against mock provider APIs. `internal/previews/catalog_test.go`
covers the provider catalog and token saving, including adding a Forgejo host.
`frontend/e2e/link-previews.spec.ts` covers the browser flow: a private link,
adding a token in Settings, the rich card, reload and removal.

Mocks do not prove a live provider accepts a token. Before relying on a
provider, check it against the real service:

1. Paste a token under **Settings → Link previews** and confirm the account
   name appears.
2. Post a link to a private resource the token can see and hover to confirm the
   rich card. Reload and restart ocman; it must still render.
3. Open the conversation from another browser with your password. The card
   must render there too.
4. Revoke the token at the provider and wait a minute. The card must fall back
   to the link, and the provider must show as not set up.
5. For Slack or Jira, register the app, **Sign in**, and repeat steps 2–4.
